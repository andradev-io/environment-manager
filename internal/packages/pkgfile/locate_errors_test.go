package pkgfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode"
)

// fakeInfo is a FileInfo for faked links.
type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

// errHostile is an underlying error whose own text is hostile.
var errHostile = errors.New("evil \x1b[2J\u202e text")

// assertSafe fails when err is nil or its text has a character that does not
// show as itself.
func assertSafe(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error", what)
	}
	for _, r := range err.Error() {
		if r != ' ' && (!unicode.IsPrint(r) || unicode.Is(unicode.Cf, r)) {
			t.Fatalf("%s: raw %U in %q", what, r, err.Error())
		}
	}
}

// hostileName is a folder name with characters that must never reach a
// terminal raw. Windows refuses control characters in names, so there it
// has bidi controls only.
func hostileName() string {
	if runtime.GOOS == "windows" {
		return "x\u202eevil\u2066y"
	}
	return "x\x1b[31m\u202eevil\ny"
}

func restoreFS(t *testing.T) {
	lstat0, stat0, readlink0, open0 := osLstat, osStat, osReadlink, osOpen
	t.Cleanup(func() { osLstat, osStat, osReadlink, osOpen = lstat0, stat0, readlink0, open0 })
}

func TestLocateErrorsAreSafe(t *testing.T) {
	root := filepath.Join(t.TempDir(), hostileName())
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(root, "empty"+hostileName())
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	aFile := filepath.Join(root, "file")
	if err := os.WriteFile(aFile, []byte(pub), 0o600); err != nil {
		t.Fatal(err)
	}
	dirFile := filepath.Join(root, "dirfile")
	if err := os.MkdirAll(filepath.Join(dirFile, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(root, "good")
	if err := os.Mkdir(good, 0o700); err != nil {
		t.Fatal(err)
	}
	goodFile := writeFile(t, good, pub)

	// Real file system.
	real := map[string]func() error{
		"explicit missing":       func() error { _, err := Locate(filepath.Join(root, "missing.yaml"), "", ""); return err },
		"explicit directory":     func() error { _, err := Locate(root, "", ""); return err },
		"explicit NUL":           func() error { _, err := Locate(root+"\x00", "", ""); return err },
		"dotfiles missing":       func() error { _, err := Locate("", filepath.Join(root, "gone"), ""); return err },
		"dotfiles not a folder":  func() error { _, err := Locate("", aFile, ""); return err },
		"home not a folder":      func() error { _, err := Locate("", "", aFile); return err },
		"default is a directory": func() error { _, err := Locate("", dirFile, ""); return err },
		"none":                   func() error { _, err := Locate("", empty, empty+"2"); return err },
		"dotfiles NUL":           func() error { _, err := Locate("", root+"\x00", ""); return err },
		"read relative":          func() error { _, err := Read(Location{Path: hostileName()}); return err },
		"read directory":         func() error { _, err := Read(Location{Path: root}); return err },
		"read missing":           func() error { _, err := Read(Location{Path: filepath.Join(root, "missing")}); return err },
	}
	for name, f := range real {
		assertSafe(t, name, f())
	}

	// Injected failures: the cause's text is hostile and errors.Is still
	// finds it.
	fail := func(p string) error { return &fs.PathError{Op: "x", Path: p, Err: errHostile} }
	injected := []struct {
		name  string
		setup func()
		run   func() error
	}{
		{"explicit lstat", func() { osLstat = func(p string) (os.FileInfo, error) { return nil, fail(p) } },
			func() error { _, err := Locate(goodFile, "", ""); return err }},
		{"default dir stat", func() { osStat = func(p string) (os.FileInfo, error) { return nil, fail(p) } },
			func() error { _, err := Locate("", good, ""); return err }},
		{"default lstat", func() {
			osLstat = func(p string) (os.FileInfo, error) {
				if strings.HasSuffix(p, FileName) {
					return nil, fail(p)
				}
				return os.Lstat(p)
			}
		}, func() error { _, err := Locate("", good, ""); return err }},
		{"link stat", func() {
			osLstat = func(p string) (os.FileInfo, error) {
				if strings.HasSuffix(p, FileName) {
					return fakeInfo{FileName, fs.ModeSymlink}, nil
				}
				return os.Lstat(p)
			}
			osReadlink = func(p string) (string, error) { return "", fail(p) }
			osStat = func(p string) (os.FileInfo, error) {
				if strings.HasSuffix(p, FileName) {
					return nil, fail(p)
				}
				return os.Stat(p)
			}
		}, func() error { _, err := Locate("", good, ""); return err }},
		{"read lstat", func() { osLstat = func(p string) (os.FileInfo, error) { return nil, fail(p) } },
			func() error { _, err := Read(Location{Path: goodFile}); return err }},
		{"read stat", func() { osStat = func(p string) (os.FileInfo, error) { return nil, fail(p) } },
			func() error { _, err := Read(Location{Path: goodFile}); return err }},
		{"read open", func() { osOpen = func(p string) (*os.File, error) { return nil, fail(p) } },
			func() error { _, err := Read(Location{Path: goodFile}); return err }},
	}
	for _, tc := range injected {
		t.Run(tc.name, func(t *testing.T) {
			restoreFS(t)
			tc.setup()
			err := tc.run()
			assertSafe(t, tc.name, err)
			if !errors.Is(err, errHostile) {
				t.Fatalf("errors.Is lost the cause: %v", err)
			}
			if strings.Contains(err.Error(), "evil \x1b") || !strings.Contains(err.Error(), `evil \x1b[2J\u202e text`) {
				t.Fatalf("cause not escaped: %q", err)
			}
		})
	}
}

func TestSafeText(t *testing.T) {
	if got := safeText("a\x1b[1m\u202e\u00a0b\nc"); got != `a\x1b[1m\u202e\u00a0b\nc` {
		t.Fatalf("safeText: %q", got)
	}
	if got := causeText(&os.LinkError{Op: "l", Old: "\x1b", New: "\x1b", Err: errHostile}); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("link error: %q", got)
	}
	if got := causeText(&fs.PathError{Op: "l", Path: "p"}); got != "unknown error" {
		t.Fatalf("nil cause: %q", got)
	}
}
