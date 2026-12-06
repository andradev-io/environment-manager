package admin

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderTerminalNonTerminal(t *testing.T) {
	var buf bytes.Buffer
	err := RenderTerminal(&buf, "otpauth://totp/envmgr:test?secret=ABC")
	if err != nil {
		t.Fatalf("RenderTerminal: %v", err)
	}
	output := buf.String()
	if !strings.Contains(output, "otpauth://totp/envmgr:test?secret=ABC") {
		t.Fatalf("expected URI in fallback output, got: %s", output)
	}
}

func TestEncodeQR(t *testing.T) {
	matrix, err := encodeQR("otpauth://totp/envmgr:test?secret=JBSWY3DPEHPK3PXP&issuer=envmgr")
	if err != nil {
		t.Fatalf("encodeQR: %v", err)
	}
	if len(matrix) == 0 {
		t.Fatal("empty matrix")
	}
	size := len(matrix)
	for _, row := range matrix {
		if len(row) != size {
			t.Fatalf("non-square matrix: %d x %d", size, len(row))
		}
	}
}

func TestEncodeQREmpty(t *testing.T) {
	_, err := encodeQR("")
	if err == nil {
		t.Fatal("expected error for empty data")
	}
}

func TestFindVersion(t *testing.T) {
	tests := []struct {
		dataLen int
		want    int
	}{
		{14, 1},
		{15, 2},
		{26, 2},
		{27, 3},
		{213, 10},
		{214, 0}, // too long
	}
	for _, tt := range tests {
		got := findVersion(tt.dataLen)
		if got != tt.want {
			t.Errorf("findVersion(%d) = %d, want %d", tt.dataLen, got, tt.want)
		}
	}
}
