package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	ihook "github.com/andradev-io/environment-manager/internal/hook"
)

func backupsOf(t *testing.T, p string) []string {
	t.Helper()
	baks, err := ihook.Backups(p)
	if err != nil {
		t.Fatal(err)
	}
	return baks
}

// --install keeps one copy of an existing profile before its first change and
// says where (stderr); stdout keeps its state lines. The dry run makes none.
func TestHookInstallKeepsOneBackup(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("alias ll='ls -l'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute("hook", "--install", "bash", "--dry-run")
	if err != nil || !strings.Contains(errOut, "a copy of "+rc+" would be kept as "+rc+ihook.BackupInfix) {
		t.Fatalf("dry run: %q %q %v", out, errOut, err)
	}
	if baks := backupsOf(t, rc); len(baks) != 0 {
		t.Fatalf("dry run made a backup: %v", baks)
	}
	out, errOut, err = execute("hook", "--install", "bash")
	baks := backupsOf(t, rc)
	if err != nil || out != "installed: "+rc+"\n" || len(baks) != 1 || !strings.Contains(errOut, "kept a copy of the previous "+rc+" as "+baks[0]) {
		t.Fatalf("install: %q %q %v %v", out, errOut, err, baks)
	}
	if b, _ := os.ReadFile(baks[0]); string(b) != "alias ll='ls -l'\n" {
		t.Errorf("backup content %q", b)
	}
	if out, errOut, err = execute("hook", "--uninstall", "bash"); err != nil || out != "removed: "+rc+"\n" || strings.Contains(errOut, "kept a copy") {
		t.Fatalf("uninstall: %q %q %v", out, errOut, err)
	}
	if baks := backupsOf(t, rc); len(baks) != 1 {
		t.Errorf("second backup: %v", baks)
	}
	// A new file gets none.
	zrc := filepath.Join(home, ".zshrc")
	if out, errOut, err := execute("hook", "--install", "zsh"); err != nil || out != "created: "+zrc+"\n" || strings.Contains(errOut, "copy") {
		t.Errorf("new file: %q %q %v", out, errOut, err)
	}
	if baks := backupsOf(t, zrc); len(baks) != 0 {
		t.Errorf("backup of a new file: %v", baks)
	}
}

// A profile path that cannot be read (a folder) is reported as unreadable and
// left alone; the command fails at the end instead of stopping at it.
func TestHookUnreadableProfile(t *testing.T) {
	home := setup(t, "windows")
	ps5 := filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
	ps7 := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
	if err := os.MkdirAll(ps5, 0o755); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute("hook", "--install", "powershell")
	if err == nil || out != "unreadable: "+ps5+"\ncreated: "+ps7+"\n" {
		t.Fatalf("install: %q %v", out, err)
	}
	if !strings.Contains(errOut, "cannot be read") || !strings.Contains(errOut, "envmgr hook powershell | Out-String | Invoke-Expression") {
		t.Errorf("stderr: %q", errOut)
	}
	if fi, err := os.Stat(ps5); err != nil || !fi.IsDir() {
		t.Errorf("folder changed: %v %v", fi, err)
	}
	if out, _, err := execute("hook", "--uninstall", "powershell"); err == nil || out != "unreadable: "+ps5+"\nremoved: "+ps7+"\n" {
		t.Errorf("uninstall: %q %v", out, err)
	}
}

// The two PowerShell profiles linked to one file: the second sees the first
// one's change, as before the extraction.
func TestHookLinkedPowerShellProfiles(t *testing.T) {
	home := setup(t, "windows")
	ps5 := filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
	ps7 := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
	for _, d := range []string{filepath.Dir(ps5), filepath.Dir(ps7)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(ps5, []byte("Set-Alias g git\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ps5, ps7); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	out, _, err := execute("hook", "--install", "powershell")
	if err != nil || out != "installed: "+ps5+"\nalready installed: "+ps7+"\n" {
		t.Fatalf("install: %q %v", out, err)
	}
	if b, _ := os.ReadFile(ps5); strings.Count(string(b), ihook.BeginMarker) != 1 {
		t.Errorf("content %q", b)
	}
	if out, _, err := execute("hook", "--uninstall", "powershell"); err != nil || out != "removed: "+ps5+"\nnot installed: "+ps7+"\n" {
		t.Errorf("uninstall: %q %v", out, err)
	}
}
