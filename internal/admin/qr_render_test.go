package admin

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var renderToken = regexp.MustCompile("\x1b\\[(38|48);5;(\\d+)m|\x1b\\[0m|▀|\n")

// parseRendered turns renderHalfBlock output back into modules, tracking
// the foreground (top module) and background (bottom module) colours, and
// returns the grid and the text after the code.
func parseRendered(t *testing.T, out string, lines int) ([][]bool, string) {
	t.Helper()
	parts := strings.SplitAfterN(out, "\n", lines+1)
	if len(parts) != lines+1 {
		t.Fatalf("got %d lines, want %d plus the hint", len(parts)-1, lines)
	}
	var grid [][]bool
	for i, line := range parts[:lines] {
		if !strings.HasSuffix(line, "\x1b[0m\n") {
			t.Fatalf("line %d does not end with a colour reset: %q", i, line)
		}
		if rest := renderToken.ReplaceAllString(line, ""); rest != "" {
			t.Fatalf("line %d has unexpected text %q", i, rest)
		}
		var top, bottom []bool
		fg, bg := -1, -1
		for _, tok := range renderToken.FindAllStringSubmatch(line, -1) {
			switch {
			case tok[1] == "38":
				fmt.Sscan(tok[2], &fg)
			case tok[1] == "48":
				fmt.Sscan(tok[2], &bg)
			case tok[0] == "▀":
				for _, c := range []int{fg, bg} {
					if c != qrDarkColour && c != qrLightColour {
						t.Fatalf("line %d: cell drawn with colour %d", i, c)
					}
				}
				top = append(top, fg == qrDarkColour)
				bottom = append(bottom, bg == qrDarkColour)
			}
		}
		grid = append(grid, top, bottom)
	}
	return grid, parts[lines]
}

func TestRenderHalfBlockQuietZoneAndColours(t *testing.T) {
	for _, data := range []string{
		"a",
		GenerateQRURI("envmgr", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"),
		GenerateQRURI(strings.Repeat("h", 100), "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"),
	} {
		m, err := encodeQR(data)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		renderQR(&buf, data)
		out := buf.String()
		for _, code := range []string{"\x1b[38;5;16m", "\x1b[48;5;16m", "\x1b[38;5;231m", "\x1b[48;5;231m"} {
			if !strings.Contains(out, code) {
				t.Errorf("output lacks %q", code)
			}
		}
		size := len(m)
		full := size + 2*qrQuietZone
		grid, rest := parseRendered(t, out, (full+1)/2)
		if rest != qrScanHint+"\n" {
			t.Errorf("text after the code = %q, want the scan hint", rest)
		}
		inner := make([][]bool, size)
		for row := 0; row < len(grid); row++ {
			if len(grid[row]) != full {
				t.Fatalf("row %d has %d modules, want %d", row, len(grid[row]), full)
			}
			for col := 0; col < full; col++ {
				r, c := row-qrQuietZone, col-qrQuietZone
				if r >= 0 && r < size && c >= 0 && c < size {
					continue
				}
				if grid[row][col] {
					t.Fatalf("quiet zone module (%d,%d) is dark", row, col)
				}
			}
			if r := row - qrQuietZone; r >= 0 && r < size {
				inner[r] = grid[row][qrQuietZone : qrQuietZone+size]
			}
		}
		if !equalMatrix(inner, m) {
			t.Fatal("rendered modules differ from the matrix")
		}
		res, err := readQR(inner)
		if err != nil || string(res.text) != data {
			t.Fatalf("reading the rendered code: %v, text ok=%v", err, string(res.text) == data)
		}
	}
}

func TestRenderTerminalFileNotTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	uri := "otpauth://totp/envmgr:test?secret=ABC"
	if err := RenderTerminal(f, uri); err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), uri) || strings.Contains(string(b), "\x1b") || strings.Contains(string(b), "▀") {
		t.Fatalf("non-terminal output = %q, want the URI and no QR", b)
	}
}
