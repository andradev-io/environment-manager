//go:build unix

package platform

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// platform.Detect reads os-release with readLimited: a FIFO there must not
// make it wait, and only regular files are read.
func TestReadLimitedNeverBlocks(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "os-release")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	withDeadline(t, "readLimited(fifo)", unblockFIFO(fifo), func() {
		if _, err := readLimited(fifo); err == nil {
			t.Error("a FIFO was read")
		}
	})
	if _, err := readLimited(dir); err == nil {
		t.Error("a directory was read")
	}
	link := filepath.Join(dir, "zero")
	if err := os.Symlink("/dev/zero", link); err != nil {
		t.Fatal(err)
	}
	withDeadline(t, "readLimited(/dev/zero)", func() {}, func() {
		if _, err := readLimited(link); err == nil {
			t.Error("a device was read")
		}
	})
	if runtime.GOOS == "linux" {
		// procfs files are regular files of size 0: still read.
		if data, err := readLimited(kernelOSRelease); err != nil || len(data) == 0 {
			t.Errorf("%s: %q, %v", kernelOSRelease, data, err)
		}
	}
}

// recordingProbe records every path given to a real probe.
type recordingProbe struct {
	inner Probe
	calls []string
}

func (r *recordingProbe) Stat(p string) (fs.FileInfo, error) {
	r.calls = append(r.calls, p)
	return r.inner.Stat(p)
}
func (r *recordingProbe) ReadDir(p string) ([]fs.DirEntry, error) {
	r.calls = append(r.calls, p)
	return r.inner.ReadDir(p)
}
func (r *recordingProbe) ReadFile(p string) ([]byte, error) {
	r.calls = append(r.calls, p)
	return r.inner.ReadFile(p)
}
func (r *recordingProbe) Lstat(p string) (fs.FileInfo, error) {
	r.calls = append(r.calls, p)
	return r.inner.(LinkProbe).Lstat(p)
}
func (r *recordingProbe) Readlink(p string) (string, error) {
	r.calls = append(r.calls, p)
	return r.inner.(LinkProbe).Readlink(p)
}

// The WSL resolution on the real file system: links are read, never
// followed into a drive mount or /proc (the link targets need not exist).
func TestWSLResolverOnTheRealFileSystem(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("WSL is Linux; the link targets walk through /mnt")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "brew"), []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"to-mount":  "/mnt/c/Windows/System32/brew",
		"rel-mount": "../../../../../../../../../../mnt/c/brew",
		"to-proc":   "/proc/self/root" + real + "/brew",
		"ok":        "real/brew",
		"dir-link":  "real",
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	rec := &recordingProbe{inner: OSProbe()}
	r := newWSLResolver(rec)
	for _, name := range []string{"to-mount", "rel-mount", "to-proc"} {
		if got, err := r.resolve(filepath.Join(dir, name)); !errors.Is(err, errRefused) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"ok", "dir-link/brew"} {
		if got, err := r.resolve(filepath.Join(dir, name)); err != nil || got != filepath.Join(real, "brew") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	for _, c := range rec.calls {
		if wslForbidden(c) {
			t.Errorf("touched %s", c)
		}
	}
}
