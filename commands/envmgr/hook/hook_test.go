package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ihook "github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func setup(t *testing.T, goos string) string {
	t.Helper()
	home := t.TempDir()
	oldP, oldE := currentParams, currentEnv
	t.Cleanup(func() { currentParams, currentEnv = oldP, oldE })
	currentParams = func() (ihook.Params, error) {
		return ihook.Params{Exe: "/opt/envmgr", DefaultSelection: "/s/selected.json", GOOS: goos}, nil
	}
	currentEnv = func() (ihook.Env, error) {
		return ihook.Env{GOOS: goos, Home: home, Getenv: func(string) string { return "" }}, nil
	}
	return home
}

func execute(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func TestHookPrintsScript(t *testing.T) {
	setup(t, "linux")
	out, _, err := execute("hook", "bash")
	if err != nil || !strings.Contains(out, "__envmgr_hook()") || !strings.Contains(out, "__envmgr_exe='/opt/envmgr'") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _, err = execute("hook", "cmd")
	if err == nil || out != "" || !strings.Contains(err.Error(), "cmd has no prompt hook") {
		t.Fatalf("cmd: out=%q err=%v", out, err)
	}
	if _, _, err := execute("hook", "bash", "--dry-run"); err == nil {
		t.Fatal("--dry-run alone accepted")
	}
}

func TestHookInstallUninstall(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("alias ll='ls -l'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("hook", "--install", "bash", "--dry-run")
	if err != nil || !strings.Contains(out, "installed (dry run): "+rc) || !strings.Contains(out, ihook.BeginMarker) {
		t.Fatalf("dry run: %q %v", out, err)
	}
	if b, _ := os.ReadFile(rc); strings.Contains(string(b), ihook.BeginMarker) {
		t.Fatal("dry run wrote the file")
	}
	if out, _, err = execute("hook", "--install", "bash"); err != nil || out != "installed: "+rc+"\n" {
		t.Fatalf("install: %q %v", out, err)
	}
	if out, _, err = execute("hook", "--install", "bash"); err != nil || out != "already installed: "+rc+"\n" {
		t.Fatalf("second install: %q %v", out, err)
	}
	b, _ := os.ReadFile(rc)
	if strings.Count(string(b), ihook.BeginMarker) != 1 || !strings.HasPrefix(string(b), "alias ll='ls -l'\n") {
		t.Fatalf("content: %q", b)
	}
	if out, _, err = execute("hook", "--uninstall", "bash"); err != nil || out != "removed: "+rc+"\n" {
		t.Fatalf("uninstall: %q %v", out, err)
	}
	if b, _ := os.ReadFile(rc); string(b) != "alias ll='ls -l'\n" {
		t.Fatalf("after uninstall: %q", b)
	}
	if out, _, err = execute("hook", "--uninstall", "bash"); err != nil || out != "not installed: "+rc+"\n" {
		t.Fatalf("second uninstall: %q %v", out, err)
	}
}

// A begin marker without its end marker (plan phase 3, 3.4 item 1): install,
// dry run and uninstall write nothing, name the line and fail.
func TestHookDamagedBlockWritesNothing(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	content := "alias ll='ls -l'\n" + ihook.BeginMarker + "\nexport KEEP=1\n"
	if err := os.WriteFile(rc, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"hook", "--install", "bash"},
		{"hook", "--install", "bash"},
		{"hook", "--install", "bash", "--dry-run"},
		{"hook", "--uninstall", "bash"},
	} {
		out, errOut, err := execute(args...)
		if b, _ := os.ReadFile(rc); string(b) != content {
			t.Fatalf("%v changed the file:\n%q", args, b)
		}
		if err == nil {
			t.Errorf("%v: no error for a damaged block", args)
		}
		if !strings.Contains(out, "damaged") || !strings.Contains(out, rc) {
			t.Errorf("%v: stdout %q", args, out)
		}
		if !strings.Contains(errOut, "line 2") {
			t.Errorf("%v: stderr does not name the line: %q", args, errOut)
		}
		if strings.Contains(out, ihook.EndMarker) {
			t.Errorf("%v: printed a block for a damaged file: %q", args, out)
		}
	}
}

// A UTF-16 Windows PowerShell profile (3.4 item 6) is left alone and the manual
// line is shown; the PowerShell 7 profile is still installed.
func TestHookInstallUTF16ProfileWritesNothing(t *testing.T) {
	home := setup(t, "windows")
	ps5 := filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
	ps7 := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
	if err := os.MkdirAll(filepath.Dir(ps5), 0o755); err != nil {
		t.Fatal(err)
	}
	// What `'Set-Alias g git' > $PROFILE` writes in Windows PowerShell 5.1.
	utf16 := []byte{0xff, 0xfe}
	for _, r := range "Set-Alias g git\r\n" {
		utf16 = append(utf16, byte(r), 0)
	}
	if err := os.WriteFile(ps5, utf16, 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute("hook", "--install", "powershell")
	if b, _ := os.ReadFile(ps5); string(b) != string(utf16) {
		t.Fatalf("UTF-16 profile changed:\n%q", b)
	}
	if err == nil {
		t.Error("no error for a UTF-16 profile")
	}
	if !strings.Contains(out, "unsupported encoding: "+ps5+"\n") || !strings.Contains(out, "created: "+ps7+"\n") {
		t.Errorf("stdout: %q", out)
	}
	if !strings.Contains(errOut, "envmgr hook powershell | Out-String | Invoke-Expression") {
		t.Errorf("stderr does not show the manual line: %q", errOut)
	}
	if b, err := os.ReadFile(ps7); err != nil || !strings.Contains(string(b), ihook.BeginMarker) {
		t.Errorf("PowerShell 7 profile: %q %v", b, err)
	}
	if _, _, err := execute("hook", "--uninstall", "powershell"); err == nil {
		t.Error("uninstall: no error for a UTF-16 profile")
	}
	if b, _ := os.ReadFile(ps5); string(b) != string(utf16) {
		t.Fatalf("uninstall changed the UTF-16 profile:\n%q", b)
	}
}

// Comments quoting both markers are the user's text (fix round 1, F5): the
// uninstall used to delete the lines between them and exit 0.
func TestHookQuotedMarkersAreUserText(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	content := "# the block starts with \"" + ihook.BeginMarker + "\"\nmy_alias=1\n# and ends with \"" + ihook.EndMarker + "\"\n"
	if err := os.WriteFile(rc, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("hook", "--uninstall", "bash")
	if b, _ := os.ReadFile(rc); string(b) != content {
		t.Fatalf("uninstall changed the file:\n%q", b)
	}
	if err != nil || out != "not installed: "+rc+"\n" {
		t.Errorf("uninstall: %q %v", out, err)
	}
	if _, _, err := execute("hook", "--install", "bash"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute("hook", "--uninstall", "bash"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(rc); string(b) != content {
		t.Fatalf("install + uninstall changed the user's lines:\n%q", b)
	}
}

// A read-only profile is reported and left unchanged (F8); the other states
// still work and the command fails at the end.
func TestHookReadOnlyProfileWritesNothing(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rc, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(rc, 0o644) })
	for _, args := range [][]string{{"hook", "--install", "bash", "--dry-run"}, {"hook", "--install", "bash"}} {
		out, errOut, err := execute(args...)
		if b, _ := os.ReadFile(rc); string(b) != "a\n" {
			t.Fatalf("%v rewrote a read-only profile: %q", args, b)
		}
		if err == nil || !strings.Contains(out, "not writable") || !strings.Contains(out, rc) {
			t.Errorf("%v: %q %v", args, out, err)
		}
		if !strings.Contains(errOut, "read-only") || !strings.Contains(errOut, `eval "$(envmgr hook bash)"`) {
			t.Errorf("%v: stderr %q", args, errOut)
		}
	}
	// Nothing to write: a read-only profile without a block is fine to uninstall.
	if out, _, err := execute("hook", "--uninstall", "bash"); err != nil || out != "not installed: "+rc+"\n" {
		t.Errorf("uninstall: %q %v", out, err)
	}
}

// A profile that is a dangling symlink stays a link (F8).
func TestHookDanglingSymlinkProfileWritesNothing(t *testing.T) {
	home := setup(t, "linux")
	rc := filepath.Join(home, ".bashrc")
	missing := filepath.Join(home, "dotfiles", "bashrc")
	if err := os.Symlink(missing, rc); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	out, errOut, err := execute("hook", "--install", "bash")
	if fi, lerr := os.Lstat(rc); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v %v", fi, lerr)
	}
	if _, serr := os.Stat(missing); serr == nil {
		t.Error("link target created")
	}
	if err == nil || out != "not writable: "+rc+"\n" || !strings.Contains(errOut, missing) {
		t.Errorf("install: %q %q %v", out, errOut, err)
	}
}

func TestHookInstallPowerShellBothProfiles(t *testing.T) {
	home := setup(t, "windows")
	out, _, err := execute("hook", "--install", "powershell")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"),
		filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1"),
	} {
		if !strings.Contains(out, "created: "+p+"\n") {
			t.Errorf("missing %s in %q", p, out)
		}
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), "hook powershell | Out-String | Invoke-Expression") {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
}
