package packages

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// fakeInfo is a file in a fake machine.
type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 1 }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return nil }

// fakeFS is a fake machine's files: executables by path. It records every
// path looked at.
type fakeFS struct {
	mu     sync.Mutex
	execs  map[string]bool
	looked []string
}

func newFakeFS(execs ...string) *fakeFS {
	f := &fakeFS{execs: map[string]bool{}}
	for _, e := range execs {
		f.execs[e] = true
	}
	return f
}

func (f *fakeFS) Stat(p string) (fs.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looked = append(f.looked, p)
	if f.execs[p] {
		return fakeInfo{name: p, mode: 0o755}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}

func (f *fakeFS) ReadDir(p string) ([]fs.DirEntry, error) {
	f.mu.Lock()
	f.looked = append(f.looked, p)
	f.mu.Unlock()
	return nil, &fs.PathError{Op: "readdir", Path: p, Err: fs.ErrNotExist}
}

func (f *fakeFS) ReadFile(p string) ([]byte, error) {
	f.mu.Lock()
	f.looked = append(f.looked, p)
	f.mu.Unlock()
	return nil, &fs.PathError{Op: "read", Path: p, Err: fs.ErrNotExist}
}

func (f *fakeFS) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.looked...)
}

var ubuntu = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}

// testService is a Service for a fake Ubuntu machine with apt, and git on
// PATH at /usr/bin/git, with a temporary envmgr home.
func testService(t *testing.T) (*Service, *fakeFS) {
	t.Helper()
	ffs := newFakeFS("/usr/bin/apt-get", "/usr/bin/git")
	s := &Service{
		HomeDir: t.TempDir(),
		Environ: []string{"PATH=/usr/bin:/bin", "HOME=/home/u"},
		Detect:  func(context.Context) platform.Machine { return ubuntu },
		Probe:   ffs,
		Stat:    ffs.Stat,
	}
	return s, ffs
}

func writeFile(t *testing.T, p, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// register writes the dotfiles registration of repo into home.
func register(t *testing.T, home, repo string) {
	t.Helper()
	if err := (dotfiles.Store{Dir: home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
}

func writeApplied(t *testing.T, home string, links ...dotfiles.AppliedLink) {
	t.Helper()
	b, err := json.Marshal(dotfiles.Applied{Links: links})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "dotfiles-applied.json"), string(b))
}

const privateFile = `version: 1
groups:
  base: [git, ripgrep]
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
`

const originFile = `version: 1
origin: {ref: "hub:ana/work", ownerId: 123}
groups:
  base: [git, ripgrep]
`
