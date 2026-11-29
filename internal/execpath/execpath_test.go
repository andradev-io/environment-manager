package execpath

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeFS answers Stat for a simulated machine: path -> file info.
type fakeFS map[string]fakeInfo

type fakeInfo struct {
	mode fs.FileMode
	size int64
}

func (i fakeInfo) Name() string       { return "" }
func (i fakeInfo) Size() int64        { return i.size }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return nil }

func (f fakeFS) stat(p string) (fs.FileInfo, error) {
	if info, ok := f[p]; ok {
		return info, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}

var (
	regular   = fakeInfo{mode: 0o644, size: 10}
	exec755   = fakeInfo{mode: 0o755, size: 10}
	directory = fakeInfo{mode: fs.ModeDir | 0o755}
	alias     = fakeInfo{mode: fs.ModeIrregular | 0o666, size: 0}
)

func TestSimulatedWindowsFind(t *testing.T) {
	files := fakeFS{
		`C:\shims\tool.cmd`:              regular,
		`C:\shims\tool.bat`:              regular,
		`C:\a dir\tool.exe`:              regular,
		`C:\dirs\tool.exe`:               directory,
		`C:\irregular\tool.exe`:          alias,
		`C:\com\tool.com`:                regular,
		`C:\com\tool.exe`:                regular,
		`\\server\share\bin\remote.exe`:  regular,
		`C:\Users\ana\WindowsApps\x.exe`: regular,
	}
	s := System{GOOS: "windows", Stat: files.stat}
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"batch files are never returned", []string{`Path=C:\shims;C:\a dir`, "PATHEXT=.CMD;.BAT;.EXE"}, `C:\a dir\tool.exe`},
		{"only batch files", []string{`PATH=C:\shims`, "PATHEXT=.CMD;.BAT"}, ""},
		{"quoted entry", []string{`PATH="C:\a dir";C:\shims`}, `C:\a dir\tool.exe`},
		{"relative and empty entries skipped", []string{`PATH=;.;shims;a dir;C:\a dir`}, `C:\a dir\tool.exe`},
		{"directory and alias do not count", []string{`PATH=C:\dirs;C:\irregular`}, ""},
		{"PATHEXT order", []string{`PATH=C:\com`, "PATHEXT=.EXE;.COM"}, `C:\com\tool.exe`},
		{"default .com first", []string{`PATH=C:\com`}, `C:\com\tool.com`},
		{"names ignore case, last wins", []string{`PATH=C:\shims`, `path=C:\com`}, `C:\com\tool.com`},
		{"no PATH", nil, ""},
	}
	for _, c := range cases {
		got, ok := s.Find(c.env, "tool")
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: Find = %q, %v; want %q", c.name, got, ok, c.want)
		}
	}
	if got, ok := s.Find([]string{`PATH=\\server\share\bin`}, "remote"); !ok || got != `\\server\share\bin\remote.exe` {
		t.Errorf("UNC entry: %q, %v", got, ok)
	}
}

func TestSimulatedUnixFind(t *testing.T) {
	files := fakeFS{
		"/noexec/tool":  regular,
		"/dir/tool":     directory,
		"/mnt/c/x/tool": exec755,
		"/usr/bin/tool": exec755,
		"/opt/tool.exe": exec755,
	}
	s := System{GOOS: "linux", Stat: files.stat}
	if got, ok := s.Find([]string{"PATH=/noexec:/dir:relative::/usr/bin"}, "tool"); !ok || got != "/usr/bin/tool" {
		t.Errorf("Find = %q, %v", got, ok)
	}
	// Unix variable names are case-sensitive: "Path" is not PATH.
	if got, ok := s.Find([]string{"Path=/usr/bin"}, "tool"); ok {
		t.Errorf("Path used on unix: %q", got)
	}
	s.SkipDir = func(d string) bool { return strings.HasPrefix(d, "/mnt/c") }
	if got, ok := s.Find([]string{"PATH=/mnt/c/x:/usr/bin"}, "tool"); !ok || got != "/usr/bin/tool" {
		t.Errorf("SkipDir ignored: %q, %v", got, ok)
	}
	// On unix no extension is added, so tool never finds tool.exe.
	if got, ok := s.Find([]string{"PATH=/opt"}, "tool"); ok {
		t.Errorf("found %q", got)
	}
}

func TestZeroSystemIsHost(t *testing.T) {
	var zero System
	if zero.goos() != runtime.GOOS {
		t.Fatalf("zero GOOS = %q", zero.goos())
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	a, okA := zero.Find(env, "go")
	b, okB := Find(env, "go")
	if a != b || okA != okB {
		t.Fatalf("zero %q,%v host %q,%v", a, okA, b, okB)
	}
}

func TestWingetAlias(t *testing.T) {
	const local = `C:\Users\ana\AppData\Local`
	const aliasPath = local + `\Microsoft\WindowsApps\winget.exe`
	const python = local + `\Microsoft\WindowsApps\python.exe`
	env := []string{"LOCALAPPDATA=" + local, `Path=C:\Windows;` + local + `\Microsoft\WindowsApps`}
	cases := []struct {
		name  string
		files fakeFS
		env   []string
		want  string
	}{
		{"alias at the fixed path", fakeFS{aliasPath: alias}, env, aliasPath},
		{"name of LOCALAPPDATA ignores case", fakeFS{aliasPath: alias}, []string{"localappdata=" + local}, aliasPath},
		{"regular file at the fixed path", fakeFS{aliasPath: regular}, env, aliasPath},
		{"irregular with a size", fakeFS{aliasPath: {mode: fs.ModeIrregular, size: 5}}, env, ""},
		{"a directory", fakeFS{aliasPath: directory}, env, ""},
		{"a device", fakeFS{aliasPath: {mode: fs.ModeDevice}}, env, ""},
		{"missing", fakeFS{}, env, ""},
		{"no LOCALAPPDATA", fakeFS{aliasPath: alias}, []string{`Path=C:\x`}, ""},
		{"relative LOCALAPPDATA", fakeFS{`Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`: alias}, []string{`LOCALAPPDATA=Users\ana\AppData\Local`}, ""},
	}
	s := System{GOOS: "windows"}
	for _, c := range cases {
		s.Stat = c.files.stat
		got, ok := s.WingetAlias(c.env)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: WingetAlias = %q, %v; want %q", c.name, got, ok, c.want)
		}
	}

	// The general lookup keeps refusing aliases: neither winget nor the
	// python Store stub is found on PATH.
	s.Stat = fakeFS{aliasPath: alias, python: alias}.stat
	for _, name := range []string{"winget", "python"} {
		if got, ok := s.Find(env, name); ok {
			t.Errorf("Find(%s) = %q: an alias counted", name, got)
		}
	}
	// The alias case is winget's path only.
	s.Stat = fakeFS{python: alias}.stat
	if got, ok := s.WingetAlias(env); ok {
		t.Errorf("WingetAlias found %q", got)
	}
	// Other systems have no winget alias.
	s = System{GOOS: "linux", Stat: fakeFS{aliasPath: alias}.stat}
	if got, ok := s.WingetAlias(env); ok || s.WingetAliasPath(env) != "" {
		t.Errorf("linux WingetAlias = %q", got)
	}
}

// TestWingetAliasOnThisMachine checks the real alias where there is one
// (only os.Lstat and os.Stat; winget is never started).
func TestWingetAliasOnThisMachine(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	p := Host().WingetAliasPath(os.Environ())
	if p == "" {
		t.Skip("no LOCALAPPDATA")
	}
	info, err := os.Lstat(p)
	if err != nil {
		t.Skipf("no winget alias here: %v", err)
	}
	t.Logf("%s: mode %v size %d", p, info.Mode(), info.Size())
	got, ok := Host().WingetAlias(os.Environ())
	if !ok || got != p {
		t.Fatalf("WingetAlias = %q, %v; want %q", got, ok, p)
	}
}

func TestFindOnWindowsSkipsBatchFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	shims, bin := t.TempDir(), t.TempDir()
	for _, f := range []string{filepath.Join(shims, "tool.cmd"), filepath.Join(shims, "tool.bat"), filepath.Join(bin, "tool.exe")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"Path=" + shims + ";" + bin, "PATHEXT=.CMD;.BAT;.EXE"}
	if got, ok := Find(env, "tool"); !ok || got != filepath.Join(bin, "tool.exe") {
		t.Fatalf("Find = %q, %v", got, ok)
	}
	if got, ok := Find([]string{"Path=" + shims, "PATHEXT=.CMD;.BAT"}, "tool"); ok {
		t.Fatalf("a batch file was returned: %q", got)
	}
}

func TestFindOnUnixNeedsTheExecuteBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix only")
	}
	noexec, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(noexec, "tool"), []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tool"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, ok := Find([]string{"PATH=" + noexec + ":" + bin}, "tool"); !ok || got != filepath.Join(bin, "tool") {
		t.Fatalf("Find = %q, %v", got, ok)
	}
}

func TestWindowsSplitListMatchesFilepath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("compares with filepath.SplitList on Windows")
	}
	for _, in := range []string{"", ";", "a;b", `"a;b";c`, `"unterminated;x`, `C:\x;;"C:\y z";`, `""`} {
		got, want := windowsSplitList(in), filepath.SplitList(in)
		if strconv.Quote(strings.Join(got, "|")) != strconv.Quote(strings.Join(want, "|")) || len(got) != len(want) {
			t.Errorf("windowsSplitList(%q) = %q, filepath %q", in, got, want)
		}
	}
	for _, in := range []string{`C:\x`, `C:x`, `\x`, `\\srv\share`, `x`, `C:/x`, `\\`, `\\x`, `//srv/share`, `\\?\C:\x`, `/x`, ""} {
		if windowsIsAbs(in) != filepath.IsAbs(in) {
			t.Errorf("windowsIsAbs(%q) = %v, filepath %v", in, windowsIsAbs(in), filepath.IsAbs(in))
		}
	}
}

// TestStartsNoProcess: nothing in this package may import os/exec.
func TestStartsNoProcess(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p == "os/exec" || p == "syscall" {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}
