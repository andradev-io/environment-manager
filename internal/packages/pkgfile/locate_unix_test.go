//go:build unix

package pkgfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestLocateFIFO: a named pipe is found but unusable (no fall-through), and
// Read never blocks on one.
func TestLocateFIFO(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, home, pub)
	fifo := filepath.Join(dir, FileName)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if _, err := Locate("", dir, home); err == nil || !strings.Contains(err.Error(), "named pipe") {
		t.Fatalf("fifo default: %v", err)
	}
	if _, err := Locate(fifo, "", ""); err == nil || !strings.Contains(err.Error(), "named pipe") {
		t.Fatalf("fifo explicit: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Read(Location{Path: fifo, Origin: Origin{Kind: OriginPath}})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("fifo read")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Read blocked on a named pipe")
	}
	// opening it directly without blocking, as Read would after a swap
	f, err := openNoBlock(fifo)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := f.Stat()
	f.Close()
	if err != nil || fi.Mode().IsRegular() {
		t.Fatalf("fifo stat: %v %v", fi, err)
	}
}

func TestLocateDevice(t *testing.T) {
	if _, err := os.Stat("/dev/null"); err != nil {
		t.Skip("no /dev/null")
	}
	if _, err := Locate("/dev/null", "", ""); err == nil || !strings.Contains(err.Error(), "device") {
		t.Fatalf("device: %v", err)
	}
	dir := t.TempDir()
	if err := os.Symlink("/dev/zero", filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Locate("", dir, ""); err == nil || !strings.Contains(err.Error(), "device") {
		t.Fatalf("link to device: %v", err)
	}
	if _, err := Read(Location{Path: filepath.Join(dir, FileName), Origin: Origin{Kind: OriginDotfiles}}); err == nil {
		t.Fatal("read of /dev/zero")
	}
}

func TestLocateUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, home, pub)
	sub := filepath.Join(dir, "repo")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, sub, pub)
	if err := os.Chmod(sub, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(sub, 0o700)
	if _, err := Locate("", sub, home); err == nil || !strings.Contains(err.Error(), "cannot be looked up") {
		t.Fatalf("unreadable repository must not fall through: %v", err)
	}
	if err := os.Chmod(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sub, FileName)
	if err := os.Chmod(p, 0o000); err != nil {
		t.Fatal(err)
	}
	loc, err := Locate("", sub, home)
	if err != nil || loc.Path != p {
		t.Fatalf("unreadable file is found (and chosen): %+v %v", loc, err)
	}
	if _, err := Read(loc); err == nil {
		t.Fatal("unreadable file read")
	}
}
