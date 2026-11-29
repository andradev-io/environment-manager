package pkgfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// fakeFS replaces the file-system calls: links maps a path to a link
// target; any path under a network or device prefix fails the test unless
// allowed, and is answered "does not exist".
func fakeFS(t *testing.T, links map[string]string, allowNetwork bool) *[]string {
	t.Helper()
	var calls []string
	lstat0, stat0, readlink0 := osLstat, osStat, osReadlink
	t.Cleanup(func() { osLstat, osStat, osReadlink = lstat0, stat0, readlink0 })
	guard := func(p string) error {
		calls = append(calls, p)
		if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) {
			if !allowNetwork {
				t.Errorf("looked up %s", p)
			}
			return &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
		}
		return nil
	}
	osLstat = func(p string) (os.FileInfo, error) {
		if err := guard(p); err != nil {
			return nil, err
		}
		if _, ok := links[p]; ok {
			return fakeInfo{filepath.Base(p), fs.ModeSymlink}, nil
		}
		return lstat0(p)
	}
	osStat = func(p string) (os.FileInfo, error) {
		if err := guard(p); err != nil {
			return nil, err
		}
		for l := range links {
			if p == l || strings.HasPrefix(p, l+`\`) {
				t.Errorf("followed the link %s", l)
			}
		}
		return stat0(p)
	}
	osReadlink = func(p string) (string, error) {
		if err := guard(p); err != nil {
			return "", err
		}
		if t, ok := links[p]; ok {
			return t, nil
		}
		return readlink0(p)
	}
	return &calls
}

func TestLocateWindowsNetworkDefaults(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, pub)
	for _, dots := range []string{`\\host\share\dots`, `//host/share/dots`, `\\host\share`} {
		calls := fakeFS(t, nil, false)
		_, err := Locate("", dots, home)
		if err == nil || !strings.Contains(err.Error(), "network (UNC) path") || !strings.Contains(err.Error(), "pass --file") {
			t.Fatalf("%s: %v", dots, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%s: looked up %q", dots, *calls)
		}
	}
	calls := fakeFS(t, nil, false)
	if _, err := Locate("", "", `\\host\share\envmgr`); err == nil || !strings.Contains(err.Error(), "network") {
		t.Fatalf("network home: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("looked up %q", *calls)
	}
}

func TestLocateWindowsExplicitNetwork(t *testing.T) {
	calls := fakeFS(t, nil, true)
	_, err := Locate(`\\host\share\setup.yaml`, "", "")
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("explicit UNC: %v", err)
	}
	if len(*calls) == 0 {
		t.Fatal("an explicit network path given by the person is looked up")
	}
}

func TestLocateWindowsDevicePaths(t *testing.T) {
	for _, p := range []string{
		`\\.\pipe\x`, `\\?\Volume{0}\x.yaml`, `\??\C:\x.yaml`, `//./pipe/x`, `\\.\COM1`,
		`NUL`, `C:\x\nul.yaml`, `C:\x\CON`, `C:\x\com1.txt\f.yaml`, `c:\x\Lpt9 . yaml`, `C:\x\COM` + "\u00b9",
	} {
		calls := fakeFS(t, nil, false)
		if _, err := Locate(p, "", ""); err == nil || !strings.Contains(err.Error(), "device") {
			t.Fatalf("%s: %v", p, err)
		}
		if _, err := Read(Location{Path: p, Origin: Origin{Kind: OriginPath}}); err == nil {
			t.Fatalf("%s read", p)
		}
		if len(*calls) != 0 {
			t.Fatalf("%s: looked up %q", p, *calls)
		}
	}
	// \\?\C:\ is a local path.
	dir := t.TempDir()
	f := writeFile(t, dir, pub)
	fakeFS(t, nil, false)
	if got, err := Locate(`\\?\`+f, "", ""); err != nil || got.Origin.Kind != OriginPath {
		t.Fatalf("local device form: %+v %v", got, err)
	}
}

func TestLocateWindowsLinksToNetwork(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home, pub)
	base := t.TempDir()
	cases := []struct {
		target   string
		explicit bool // allowed when given explicitly
	}{
		{`\\host\share\dots`, true},
		{`\??\UNC\host\share\dots`, true},
		{`//host/share/dots`, true},
		{`\\.\pipe\dots`, false},
		{`\\?\Volume{1234}\dots`, false},
		{`\??\Volume{1234}\dots`, false},
		{`\Windows`, false},
		{`D:dots`, false},
	}
	for _, tc := range cases {
		// The repository folder itself is the link.
		repo := filepath.Join(base, "repo")
		fakeFS(t, map[string]string{repo: tc.target}, false)
		if _, err := Locate("", repo, home); err == nil || !strings.Contains(err.Error(), "pass --file") {
			t.Fatalf("default through link to %s: %v", tc.target, err)
		}
		// A link to a link to the target.
		hop := filepath.Join(base, "hop")
		fakeFS(t, map[string]string{repo: hop, hop: tc.target}, false)
		if _, err := Locate("", repo, home); err == nil {
			t.Fatalf("two hops to %s accepted", tc.target)
		}
		// Given explicitly: a network target is the person's choice.
		calls := fakeFS(t, map[string]string{repo: tc.target}, tc.explicit)
		_, err := Locate(filepath.Join(repo, FileName), "", "")
		if tc.explicit {
			if err == nil || !strings.Contains(err.Error(), "does not exist") {
				t.Fatalf("explicit through link to %s: %v", tc.target, err)
			}
		} else if err == nil {
			t.Fatalf("explicit through link to %s accepted (calls %q)", tc.target, *calls)
		}
	}
	// A link to a local folder is walked on.
	realRepo := t.TempDir()
	want := writeFile(t, realRepo, pub)
	repo := filepath.Join(base, "local")
	fakeFS(t, map[string]string{repo: realRepo}, false)
	// osStat must follow the fake link here, so leave Stat real for the
	// final check by asking checkPath alone.
	if err := checkPath(filepath.Join(repo, FileName), false); err != nil {
		t.Fatalf("local link: %v", err)
	}
	_ = want
	// A relative link target is resolved against the link's folder.
	fakeFS(t, map[string]string{repo: `..\elsewhere`}, false)
	if err := checkPath(filepath.Join(repo, FileName), false); err != nil {
		t.Fatalf("relative link: %v", err)
	}
	// Loops end.
	a, b := filepath.Join(base, "a"), filepath.Join(base, "b")
	fakeFS(t, map[string]string{a: b, b: a}, false)
	if err := checkPath(filepath.Join(a, FileName), false); err == nil || !strings.Contains(err.Error(), "too many links") {
		t.Fatalf("loop: %v", err)
	}
}

func TestReadWindowsRechecks(t *testing.T) {
	fakeFS(t, nil, false)
	_, err := Read(Location{Path: `\\host\share\f.yaml`, Origin: Origin{Kind: OriginDotfiles}})
	if err == nil || !strings.Contains(err.Error(), "network") {
		t.Fatalf("read of a default on a share: %v", err)
	}
	if errors.Is(err, ErrNoFile) {
		t.Fatal("not a missing file")
	}
}
