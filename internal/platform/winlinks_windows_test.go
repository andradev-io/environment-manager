//go:build windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// On the real file system a junction to a local folder is read (Readlink)
// and judged, then accepted; a symbolic link to a share is refused when the
// symlink privilege allows making one.
func TestWindowsLinkCheckOnTheRealFileSystem(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "tool.exe"), []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := OSProbe()
	dr := newDrives(probe)
	check := WindowsLinkCheck(probe.(LinkProbe), dr.check)

	junction := filepath.Join(dir, "junction")
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", junction, real)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Logf("junction not tested: %v %s", err, out)
	} else {
		target, err := os.Readlink(junction)
		t.Logf("junction reads as %q (%v)", target, err)
		p := filepath.Join(junction, "tool.exe")
		if got, err := check(p); err != nil || got != p {
			t.Errorf("junction to a local folder: %q, %v", got, err)
		}
	}

	share := filepath.Join(dir, "share")
	if err := os.Symlink(`\\server.invalid\share`, share); err != nil {
		t.Logf("symbolic link to a share not tested: %v", err)
	} else if _, err := check(filepath.Join(share, "tool.exe")); err == nil {
		t.Error("link to a share accepted")
	}
}
