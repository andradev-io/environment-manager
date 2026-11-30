package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// Regression tests for profile files that envmgr must leave alone: a damaged
// envmgr block (plan phase 3, section 3.4 item 1) and UTF-16 files (item 6).

const keep = "export KEEP=1" // a user line that must survive every plan

func bashBlock(t *testing.T) string {
	t.Helper()
	b, err := Block(shell.Bash, "/opt/envmgr", "linux")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// utf16File encodes s the way Windows PowerShell 5.1 redirection (`>`) writes
// a file: UTF-16 with a byte order mark (little endian unless be).
func utf16File(s string, be bool) string {
	var b []byte
	if be {
		b = append(b, 0xfe, 0xff)
	} else {
		b = append(b, 0xff, 0xfe)
	}
	for _, u := range utf16.Encode([]rune(s)) {
		if be {
			b = append(b, byte(u>>8), byte(u))
		} else {
			b = append(b, byte(u), byte(u>>8))
		}
	}
	return string(b)
}

// The user deleted the end marker: the first install used to append a second
// block, and the next install matched the old begin marker with the new end
// marker, deleting the user's lines in between.
func TestPlanInstallMissingEndMarkerKeepsUserLines(t *testing.T) {
	block := bashBlock(t)
	damaged := "alias ll='ls -l'\n" + BeginMarker + "\nold body\n" + keep + "\n"
	first := PlanInstall("/h/.bashrc", damaged, true, block)
	if first.Changed || first.After != damaged {
		t.Errorf("install changed a file with a damaged block:\n%q", first.After)
	}
	second := PlanInstall("/h/.bashrc", first.After, true, block)
	if !strings.Contains(second.After, keep) {
		t.Errorf("second install deleted a user line:\n%q", second.After)
	}
}

// A damaged block followed by a good one: install and uninstall used to remove
// everything from the damaged begin marker to the good block's end marker.
func TestPlanBeginWithoutEndBeforeNextBlockKeepsUserLines(t *testing.T) {
	block := bashBlock(t)
	content := "a\n" + BeginMarker + "\n" + keep + "\n" + block + "b\n"
	if u := PlanUninstall("/h/.bashrc", content, true); u.Changed || !strings.Contains(u.After, keep) {
		t.Errorf("uninstall touched a damaged file:\n%q", u.After)
	}
	if c := PlanInstall("/h/.bashrc", content, true, block); c.Changed || !strings.Contains(c.After, keep) {
		t.Errorf("install touched a damaged file:\n%q", c.After)
	}
}

// Uninstall after an install on a damaged file used to delete the user's lines.
func TestPlanUninstallAfterInstallOnDamagedFileKeepsUserLines(t *testing.T) {
	block := bashBlock(t)
	damaged := BeginMarker + "\n" + keep + "\n"
	c := PlanInstall("/h/.bashrc", damaged, true, block)
	u := PlanUninstall("/h/.bashrc", c.After, true)
	if !strings.Contains(u.After, keep) {
		t.Errorf("uninstall deleted a user line:\n%q", u.After)
	}
}

// Appending ASCII to a UTF-16 file corrupts it: the file must stay as it is.
func TestPlanInstallUTF16ProfileUnchanged(t *testing.T) {
	block := bashBlock(t)
	for name, content := range map[string]string{
		"utf-16le bom":         utf16File("Set-Alias g git\r\n", false),
		"utf-16be bom":         utf16File("Set-Alias g git\r\n", true),
		"utf-16le without bom": utf16File("Set-Alias g git\r\n", false)[2:],
	} {
		if c := PlanInstall("/h/p.ps1", content, true, block); c.Changed || c.After != content {
			t.Errorf("%s: install changed the file:\n%q", name, c.After)
		}
	}
}

func TestDamagedMarkersAreRefusedWithTheLine(t *testing.T) {
	block := bashBlock(t)
	for _, c := range []struct {
		name    string
		content string
		line    int
	}{
		{"begin without end", "a\n" + BeginMarker + "\n" + keep + "\n", 2},
		{"begin without end before next begin", "a\nb\n" + BeginMarker + "\n" + keep + "\n" + block, 3},
		{"two begins then one end", BeginMarker + "\n" + BeginMarker + "\nx\n" + EndMarker + "\n", 1},
		{"end without begin", "a\n" + EndMarker + "\n" + keep + "\n" + block, 2},
		{"end after a complete block", block + keep + "\n" + EndMarker + "\n", 6},
		{"crlf begin without end", "a\r\n" + BeginMarker + "\r\n" + keep + "\r\n", 2},
	} {
		for op, ch := range map[string]Change{
			"install":   PlanInstall("/h/.bashrc", c.content, true, block),
			"uninstall": PlanUninstall("/h/.bashrc", c.content, true),
		} {
			var d *DamagedError
			if !errors.As(ch.Refused, &d) || !errors.Is(ch.Refused, ErrDamaged) {
				t.Errorf("%s %s: Refused = %v", c.name, op, ch.Refused)
				continue
			}
			if d.Line != c.line || ch.Changed || ch.After != c.content || ch.Before != c.content || !ch.Exists {
				t.Errorf("%s %s: line %d (want %d), %+v", c.name, op, d.Line, c.line, ch)
			}
			if !strings.Contains(ch.Refused.Error(), fmt.Sprintf("line %d", c.line)) {
				t.Errorf("%s %s: message %q", c.name, op, ch.Refused)
			}
		}
	}
}

func TestEncodingRefused(t *testing.T) {
	block := bashBlock(t)
	for _, content := range []string{
		utf16File("x\r\n", false),
		utf16File("x\r\n", true),
		utf16File("x\r\n", false)[2:],
		utf16File(BeginMarker+"\r\n"+EndMarker+"\r\n", false), // a block, but not as UTF-8
	} {
		for op, ch := range map[string]Change{
			"install":   PlanInstall("/h/p.ps1", content, true, block),
			"uninstall": PlanUninstall("/h/p.ps1", content, true),
		} {
			var e *EncodingError
			if !errors.As(ch.Refused, &e) || !errors.Is(ch.Refused, ErrUnsupportedEncoding) || ch.Changed || ch.After != content {
				t.Errorf("%s %q: %+v", op, content, ch)
			}
		}
	}
}

// Files that were fine before stay fine: the checks refuse only damaged blocks
// and UTF-16 content.
func TestChecksKeepGoodFilesWorking(t *testing.T) {
	block := bashBlock(t)
	old, _ := Block(shell.Bash, "/old/envmgr", "linux")
	// Two complete blocks: install keeps the first in place and drops the second.
	c := PlanInstall("/h/.bashrc", "a\n"+old+keep+"\n\n"+old+"b\n", true, block)
	if c.Refused != nil || c.After != "a\n"+block+keep+"\nb\n" {
		t.Errorf("two blocks install: %v %q", c.Refused, c.After)
	}
	if u := PlanUninstall("/h/.bashrc", "a\n"+old+keep+"\n\n"+old+"b\n", true); u.Refused != nil || u.After != "a\n"+keep+"\nb\n" {
		t.Errorf("two blocks uninstall: %v %q", u.Refused, u.After)
	}
	// A UTF-8 byte order mark is text: the block is appended after it.
	bom := "\xef\xbb\xbfSet-Alias g git\n"
	if c := PlanInstall("/h/p.ps1", bom, true, block); c.Refused != nil || c.After != bom+"\n"+block {
		t.Errorf("utf-8 bom: %v %q", c.Refused, c.After)
	}
	// Non-ASCII UTF-8 text is fine.
	if c := PlanInstall("/h/.bashrc", "# José\n", true, block); c.Refused != nil || !c.Changed {
		t.Errorf("utf-8 text: %+v", c)
	}
	if c := PlanInstall("/h/.bashrc", "", false, block); c.Refused != nil || c.After != block {
		t.Errorf("new file: %+v", c)
	}
}

func TestApplyRefusesAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	content := "a\n" + BeginMarker + "\n" + keep + "\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	c := PlanInstall(p, content, true, bashBlock(t))
	// Even a Change edited by a caller is not written while Refused is set.
	c.After, c.Changed = "overwritten\n", true
	if err := Apply(c); !errors.Is(err, ErrDamaged) {
		t.Fatalf("Apply: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != content {
		t.Fatalf("file written: %q", b)
	}
	if _, err := os.Stat(p + ".envmgr-tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp file left: %v", err)
	}
}

func TestManualLine(t *testing.T) {
	for k, want := range map[shell.Kind]string{
		shell.PowerShell: "envmgr hook powershell | Out-String | Invoke-Expression",
		shell.Bash:       `eval "$(envmgr hook bash)"`,
		shell.Zsh:        `eval "$(envmgr hook zsh)"`,
		shell.Fish:       "envmgr hook fish | source",
		shell.Cmd:        "",
	} {
		if got := ManualLine(k); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
}

// Markers count only as whole lines: text that quotes them is the user's
// (fix round 1, F5). The uninstall used to delete my_alias=1 and the quoting lines.
func TestQuotedMarkersAreUserText(t *testing.T) {
	block := bashBlock(t)
	quoted := "# the block starts with \"" + BeginMarker + "\"\nmy_alias=1\n# and ends with \"" + EndMarker + "\"\n"
	if u := PlanUninstall("/h/.bashrc", quoted, true); u.Changed || u.After != quoted || u.Had {
		t.Errorf("uninstall changed quoted markers: %+v", u)
	}
	if c := PlanInstall("/h/.bashrc", quoted, true, block); c.Refused != nil || c.After != quoted+"\n"+block || c.Had {
		t.Errorf("install with quoted markers: %v %q", c.Refused, c.After)
	}
	// With a real block after them, only the real block goes.
	if u := PlanUninstall("/h/.bashrc", quoted+"\n"+block, true); u.Refused != nil || u.After != quoted || !u.Had {
		t.Errorf("uninstall next to quoted markers: %v %q", u.Refused, u.After)
	}
	old, _ := Block(shell.Bash, "/old/envmgr", "linux")
	if c := PlanInstall("/h/.bashrc", quoted+old+"tail\n", true, block); c.Refused != nil || c.After != quoted+block+"tail\n" {
		t.Errorf("install replacing next to quoted markers: %v %q", c.Refused, c.After)
	}
}

// A marker with extra characters is not a marker: never treated as a block.
func TestNearMarkersAreNotMarkers(t *testing.T) {
	block := bashBlock(t)
	for _, content := range []string{
		BeginMarker + ">\n" + keep + "\n" + EndMarker + "\n",
		"echo " + BeginMarker + "\n" + keep + "\n" + EndMarker + "\n",
		BeginMarker + " x\n" + keep + "\n" + EndMarker + " x\n",
	} {
		if u := PlanUninstall("/h/.bashrc", content, true); u.Changed || !strings.Contains(u.After, keep) {
			t.Errorf("uninstall removed lines of %q: %q", content, u.After)
		}
		if c := PlanInstall("/h/.bashrc", content, true, block); !strings.HasPrefix(c.After, content) {
			t.Errorf("install changed lines of %q: %q", content, c.After)
		}
	}
}

// Whole-line markers may carry surrounding whitespace, a trailing CR and, on
// the first line, a UTF-8 byte order mark (kept).
func TestWholeLineMarkersTolerateWhitespaceAndBOM(t *testing.T) {
	block := bashBlock(t)
	indented := "a\n  " + BeginMarker + "  \nbody\n\t" + EndMarker + "\t\nb\n"
	if u := PlanUninstall("/h/.bashrc", indented, true); u.Refused != nil || u.After != "a\nb\n" {
		t.Errorf("indented: %v %q", u.Refused, u.After)
	}
	if c := PlanInstall("/h/.bashrc", indented, true, block); c.Refused != nil || c.After != "a\n"+block+"b\n" {
		t.Errorf("indented install: %v %q", c.Refused, c.After)
	}
	bom := "\xef\xbb\xbf"
	if u := PlanUninstall("/h/p.ps1", bom+block+"x\n", true); u.Refused != nil || u.After != bom+"x\n" {
		t.Errorf("bom uninstall: %v %q", u.Refused, u.After)
	}
	if c := PlanInstall("/h/p.ps1", bom+block, true, block); c.Refused != nil || c.Changed {
		t.Errorf("bom install: %v %q", c.Refused, c.After)
	}
	crlf := strings.ReplaceAll(block, "\n", "\r\n")
	if u := PlanUninstall("/h/p.ps1", "x\r\n\r\n"+crlf, true); u.Refused != nil || u.After != "x\r\n" {
		t.Errorf("crlf uninstall: %v %q", u.Refused, u.After)
	}
	// Block at end of file without a final line break.
	if u := PlanUninstall("/h/.bashrc", "x\n\n"+strings.TrimSuffix(block, "\n"), true); u.Refused != nil || u.After != "x\n" {
		t.Errorf("no final newline: %v %q", u.Refused, u.After)
	}
	// Damaged line numbers count the BOM line as line 1.
	var d *DamagedError
	if u := PlanUninstall("/h/.bashrc", bom+BeginMarker+"\n"+keep+"\n", true); !errors.As(u.Refused, &d) || d.Line != 1 {
		t.Errorf("bom damaged: %v", u.Refused)
	}
}
