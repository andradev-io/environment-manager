package mcpview

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// hdpInfo is a file of the fake machine.
type hdpInfo struct{ name string }

func (i hdpInfo) Name() string       { return i.name }
func (i hdpInfo) Size() int64        { return 1 }
func (i hdpInfo) Mode() fs.FileMode  { return 0o755 }
func (i hdpInfo) ModTime() time.Time { return time.Time{} }
func (i hdpInfo) IsDir() bool        { return false }
func (i hdpInfo) Sys() any           { return nil }

// hdpFS is a fake machine's executables (the packages tests' fake): it is
// the service's Probe and Stat, so nothing on this machine is looked at.
type hdpFS struct {
	mu    sync.Mutex
	execs map[string]bool
}

func (f *hdpFS) Stat(p string) (fs.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execs[p] {
		return hdpInfo{p}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}

func (f *hdpFS) ReadDir(p string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: p, Err: fs.ErrNotExist}
}

func (f *hdpFS) ReadFile(p string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: p, Err: fs.ErrNotExist}
}

var hdpUbuntu = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}

// hdpPackages points the packages service at a fake Ubuntu machine with apt
// and git, and a temporary envmgr home holding content as its package file
// ("" = none).
func hdpPackages(t *testing.T, content string) Env {
	t.Helper()
	env := Env{Home: t.TempDir()}
	ffs := &hdpFS{execs: map[string]bool{"/usr/bin/apt-get": true, "/usr/bin/git": true}}
	old := packagesService
	packagesService = func(env Env) *packages.Service {
		return &packages.Service{
			HomeDir: env.Home,
			Environ: []string{"PATH=/usr/bin:/bin", "HOME=/home/u"},
			Detect:  func(context.Context) platform.Machine { return hdpUbuntu },
			Probe:   ffs,
			Stat:    ffs.Stat,
		}
	}
	t.Cleanup(func() { packagesService = old })
	if content != "" {
		if err := os.WriteFile(filepath.Join(env.Home, pkgfile.FileName), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return env
}

const hdpPackageFile = `version: 1
description: "` + hdpCanaryText + ` ` + hdpInjection + `"
groups:
  base: [git, ripgrep]
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
    - zz-canary-unknown
`

const hdpKnownFile = `version: 1
groups:
  base: [git, ripgrep]
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
`

func TestPackagesPlan(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	out, e := PackagesPlan(context.Background(), env, PackagesPlanIn{})
	if e != nil {
		t.Fatal(e)
	}
	if strings.Join(out.Managers, ",") != "apt" {
		t.Fatalf("managers = %v", out.Managers)
	}
	if strings.Join(out.Present, ",") != "git" || strings.Join(out.Missing, ",") != "my-tool,ripgrep" || strings.Join(out.Unknown, ",") != "zz-canary-unknown" {
		t.Fatalf("present %v missing %v unknown %v", out.Present, out.Missing, out.Unknown)
	}
	if out.NextCursor != "" || out.Untrusted.Notes == nil {
		t.Fatalf("out = %+v", out)
	}

	out, e = PackagesPlan(context.Background(), env, PackagesPlanIn{Groups: []string{"base"}})
	if e != nil {
		t.Fatal(e)
	}
	if strings.Join(out.Present, ",") != "git" || strings.Join(out.Missing, ",") != "ripgrep" || len(out.Unknown) != 0 {
		t.Fatalf("base: present %v missing %v unknown %v", out.Present, out.Missing, out.Unknown)
	}
}

// TestPackagesPlanNoCommandLine: no install command, manager id or path and
// none of the file's own text reaches the result.
func TestPackagesPlanNoCommandLine(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	out, e := PackagesPlan(context.Background(), env, PackagesPlanIn{})
	if e != nil {
		t.Fatal(e)
	}
	s := hdpJSON(t, out)
	hdpAbsent(t, "packages plan", s, "apt-get", "sudo", "install", "my-tool-pkg", "/usr/bin", "-y", hdpCanaryText, hdpInjectionKey, env.Home, filepath.ToSlash(env.Home))
	hdpCheckUntrusted(t, "packages plan", out, hdpCanaryText, hdpInjectionKey)
}

func TestPackagesPlanPagination(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	var all []string
	cursor := ""
	for i := 0; ; i++ {
		out, e := PackagesPlan(context.Background(), env, PackagesPlanIn{Limit: 1, Cursor: cursor})
		if e != nil {
			t.Fatal(e)
		}
		n := len(out.Present) + len(out.Missing) + len(out.Unknown)
		if n != 1 {
			t.Fatalf("page %d holds %d names", i, n)
		}
		all = append(all, out.Present...)
		all = append(all, out.Missing...)
		all = append(all, out.Unknown...)
		if out.NextCursor == "" {
			break
		}
		if i > 10 {
			t.Fatal("cursor does not end")
		}
		cursor = out.NextCursor
	}
	if strings.Join(all, ",") != "git,my-tool,ripgrep,zz-canary-unknown" {
		t.Fatalf("names = %v", all)
	}
	_, e := PackagesPlan(context.Background(), env, PackagesPlanIn{Cursor: "%%%"})
	hdpWantCode(t, "bad cursor", e, CodeInvalidArgument)
	_, e = PackagesPlan(context.Background(), env, PackagesPlanIn{Limit: -1})
	hdpWantCode(t, "bad limit", e, CodeInvalidArgument)
}

func TestPackagesPlanBadGroups(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	for _, g := range []string{"", "Base", "a b", "../x", "\x1b[31m", "bad\u202egroup", strings.Repeat("a", 65)} {
		_, e := PackagesPlan(context.Background(), env, PackagesPlanIn{Groups: []string{g}})
		hdpWantCode(t, "group "+g, e, CodeInvalidArgument)
		if strings.Contains(e.Message, g) && g != "" {
			t.Fatalf("group %q echoed in %q", g, e.Message)
		}
	}
	many := make([]string, maxPackageGroups+1)
	for i := range many {
		many[i] = "base"
	}
	_, e := PackagesPlan(context.Background(), env, PackagesPlanIn{Groups: many})
	hdpWantCode(t, "too many groups", e, CodeInvalidArgument)

	_, e = PackagesPlan(context.Background(), env, PackagesPlanIn{Groups: []string{"nope"}})
	hdpWantCode(t, "unknown group", e, CodeInvalidArgument)
	hdpAbsent(t, "unknown group", hdpJSON(t, e), "base", "work", env.Home)
}

func TestPackagesPlanNoFile(t *testing.T) {
	env := hdpPackages(t, "")
	_, e := PackagesPlan(context.Background(), env, PackagesPlanIn{})
	hdpWantCode(t, "no file", e, CodeNotFound)
	hdpAbsent(t, "no file", hdpJSON(t, e), env.Home)
}

func TestPackagesPlanInvalidFileDoesNotEcho(t *testing.T) {
	env := hdpPackages(t, "version: 1\ngroups:\n  base: [\""+hdpInjection+"\"]\n  "+hdpCanaryText+": [x]\n")
	_, e := PackagesPlan(context.Background(), env, PackagesPlanIn{})
	hdpWantCode(t, "invalid file", e, CodeUnavailable)
	hdpAbsent(t, "invalid file", hdpJSON(t, e), hdpInjectionKey, hdpCanaryText, env.Home)
}

func TestPackagesCheck(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	out, e := PackagesCheck(context.Background(), env, PackagesCheckIn{})
	if e != nil {
		t.Fatal(e)
	}
	if out.Valid || out.Problems != 1 || out.Truncated {
		t.Fatalf("out = %+v", out)
	}
	want := []PackagesGroupCheck{
		{Name: "base", Present: 1, Missing: 1},
		{Name: "work", Missing: 1, Unknown: 1},
	}
	if len(out.Groups) != len(want) || out.Groups[0] != want[0] || out.Groups[1] != want[1] {
		t.Fatalf("groups = %+v", out.Groups)
	}
	hdpAbsent(t, "packages check", hdpJSON(t, out), "zz-canary-unknown", hdpCanaryText, hdpInjectionKey, "apt-get", env.Home)

	env = hdpPackages(t, hdpKnownFile)
	out, e = PackagesCheck(context.Background(), env, PackagesCheckIn{})
	if e != nil {
		t.Fatal(e)
	}
	if !out.Valid || out.Problems != 0 || len(out.Groups) != 2 || out.Groups[1] != (PackagesGroupCheck{Name: "work", Missing: 1}) {
		t.Fatalf("known file: %+v", out)
	}
}

func TestPackagesCheckInvalidAndMissing(t *testing.T) {
	env := hdpPackages(t, "version: 1\ngroups:\n  base: [\""+hdpInjection+"\"]\n")
	out, e := PackagesCheck(context.Background(), env, PackagesCheckIn{})
	if e != nil {
		t.Fatal(e)
	}
	if out.Valid || out.Problems == 0 || len(out.Groups) != 0 {
		t.Fatalf("invalid file: %+v", out)
	}
	hdpAbsent(t, "invalid check", hdpJSON(t, out), hdpInjectionKey)

	env = hdpPackages(t, "")
	_, e = PackagesCheck(context.Background(), env, PackagesCheckIn{})
	hdpWantCode(t, "no file", e, CodeNotFound)
}

func TestPackagesCancelledAndNoHome(t *testing.T) {
	env := hdpPackages(t, hdpPackageFile)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := PackagesPlan(ctx, env, PackagesPlanIn{})
	hdpWantCode(t, "plan cancelled", e, CodeTimeout)
	_, e = PackagesCheck(ctx, env, PackagesCheckIn{})
	hdpWantCode(t, "check cancelled", e, CodeTimeout)
	_, e = PackagesPlan(context.Background(), Env{}, PackagesPlanIn{})
	hdpWantCode(t, "plan no home", e, CodeUnavailable)
	_, e = PackagesCheck(context.Background(), Env{}, PackagesCheckIn{})
	hdpWantCode(t, "check no home", e, CodeUnavailable)
}
