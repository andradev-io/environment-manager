//go:build unix

package steps

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO or a device as .git/config or HEAD is not read: detection does not
// hang (a FIFO open blocks until a writer comes).
func TestReadCheckoutSkipsFIFOAndDevices(t *testing.T) {
	dir := t.TempDir()
	g := filepath.Join(dir, ".git")
	if err := os.MkdirAll(filepath.Join(g, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	fifos := []string{filepath.Join(g, "config"), filepath.Join(g, "HEAD")}
	for _, p := range fifos {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
	}
	// A blocked reader is released by opening the FIFO for writing.
	t.Cleanup(func() {
		for _, p := range fifos {
			if f, err := os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				f.Close()
			}
		}
	})
	done := make(chan checkout, 1)
	go func() { done <- readCheckout(dir) }()
	select {
	case c := <-done:
		if !c.IsRepo || c.Origin != "" || c.HasHEAD {
			t.Errorf("%+v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readCheckout hangs on a FIFO")
	}

	// A device behind a link: not a regular file, not read.
	dir2 := t.TempDir()
	g2 := filepath.Join(dir2, ".git")
	if err := os.MkdirAll(g2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(g2, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if _, err := readSmall(filepath.Join(g2, "HEAD")); err == nil {
		t.Error("a device was read")
	}
}
