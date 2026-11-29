//go:build unix

package platform

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// withDeadline runs f and fails if it does not return in time; unblock is
// then called so the goroutine can end.
func withDeadline(t *testing.T, what string, unblock func(), f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("%s: still blocked after 5s", what)
		unblock()
		<-done
	}
}

// unblockFIFO opens the FIFO for writing (non-blocking once a reader waits),
// which lets a blocked reader go on.
func unblockFIFO(p string) func() {
	return func() {
		if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
	}
}

// A FIFO or a device where a config file or a folder is expected must not
// make detection hang (the real OSProbe).
func TestOSProbeNeverBlocksOnSpecialFiles(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "flatpak"), []byte("#!/bin/false\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"fifo", "devzero"} {
		dir := filepath.Join(tmp, kind)
		cfg := filepath.Join(dir, "repo", "config")
		if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
			t.Fatal(err)
		}
		if kind == "fifo" {
			if err := syscall.Mkfifo(cfg, 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Symlink("/dev/zero", cfg); err != nil {
			t.Fatal(err)
		}
		env := []string{"PATH=" + bin, "FLATPAK_USER_DIR=" + dir, "FLATPAK_SYSTEM_DIR=" + filepath.Join(tmp, "none")}
		var got []ManagerInfo
		withDeadline(t, kind+" as flatpak config", unblockFIFO(cfg), func() {
			got = DetectManagers(ubuntuMachine(), env, OSProbe())
		})
		if i := find(got, pkgid.Flatpak); i.Usable {
			t.Errorf("%s: flatpak usable: %+v", kind, i)
		}
	}

	fifo := filepath.Join(tmp, "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	probe := OSProbe()
	withDeadline(t, "ReadFile(fifo)", unblockFIFO(fifo), func() {
		if _, err := probe.ReadFile(fifo); err == nil {
			t.Error("ReadFile of a FIFO succeeded")
		}
	})
	withDeadline(t, "ReadDir(fifo)", unblockFIFO(fifo), func() {
		if _, err := probe.ReadDir(fifo); err == nil {
			t.Error("ReadDir of a FIFO succeeded")
		}
	})
}
