package dotfiles

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"dotfiles"}, args...))
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := run(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
	}
	return out
}

func repo(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "nvim"), 0o755)
	os.WriteFile(filepath.Join(d, "nvim", "init.lua"), []byte("-- nvim"), 0o644)
	os.WriteFile(filepath.Join(d, ".zshrc"), []byte("# zsh"), 0o644)
	os.WriteFile(filepath.Join(d, ".dotfiles.config.json"), []byte(`{
  // other tools' keys are ignored
  "packages": {},
  "links": [
    {"src": "nvim", "dest": "~/.config/nvim"},
    {"src": ".zshrc", "dest": "~/.zshrc"}
  ]
}`), 0o644)
	return d
}

// sandbox points ENVMGR_HOME and LOCALAPPDATA (the Windows tools folder) at temp folders.
func sandbox(t *testing.T) {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
}

func TestRegisterStatusLinkUnlink(t *testing.T) {
	sandbox(t)
	r, home := repo(t), t.TempDir()
	os.WriteFile(filepath.Join(home, ".zshrc"), []byte("# mine"), 0o644)

	must(t, "register", r)
	out := must(t, "status", "--home", home)
	if !strings.Contains(out, "missing") || !strings.Contains(out, "conflict") {
		t.Fatalf("status:\n%s", out)
	}
	if _, _, err := run(t, "status", "--home", home, "--check"); err == nil {
		t.Fatal("--check passed with entries out of place")
	}

	dry := must(t, "link", "--home", home, "--dry-run", "--copy")
	if !strings.Contains(dry, "would-copied") {
		t.Fatalf("dry-run:\n%s", dry)
	}
	if _, err := os.Stat(filepath.Join(home, ".config")); err == nil {
		t.Fatal("dry run wrote files")
	}

	must(t, "link", "--home", home, "--copy")
	if b, _ := os.ReadFile(filepath.Join(home, ".config", "nvim", "init.lua")); string(b) != "-- nvim" {
		t.Fatalf("nvim copy: %q", b)
	}
	if _, _, err := run(t, "status", "--home", home, "--check"); err != nil {
		t.Fatalf("status after link: %v", err)
	}
	baks, _ := filepath.Glob(filepath.Join(home, ".zshrc.envmgr-bak-*"))
	if len(baks) != 1 {
		t.Fatalf("backups: %v", baks)
	}

	// copies survive a plain unlink, go with --force, and the backup returns
	must(t, "unlink", "--home", home)
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal("copy removed without --force")
	}
	must(t, "unlink", "--force", "--home", home)
	if b, _ := os.ReadFile(filepath.Join(home, ".zshrc")); string(b) != "# mine" {
		t.Fatalf("not restored: %q", b)
	}
}

func TestNoRepositoryRegistered(t *testing.T) {
	sandbox(t)
	if _, _, err := run(t, "status"); err == nil || !strings.Contains(err.Error(), "no dotfiles repository registered") {
		t.Fatalf("err = %v", err)
	}
}

func TestRegisterRejectsRepoWithoutLinks(t *testing.T) {
	sandbox(t)
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, ".dotfiles.config.json"), []byte(`{"packages":{}}`), 0o644)
	if _, _, err := run(t, "register", d); err == nil {
		t.Fatal("repository without links accepted")
	}
}

func TestCloneLocalRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	sandbox(t)
	src := repo(t)
	for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-C", src}, a...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v %s", a, err, out)
		}
	}
	home := t.TempDir()
	dest := filepath.Join(t.TempDir(), "cloned")
	must(t, "clone", src, dest, "--home", home)
	if _, err := os.Stat(filepath.Join(dest, "nvim", "init.lua")); err != nil {
		t.Fatal("clone missing files")
	}
	if !strings.Contains(must(t, "status", "--home", home), dest) {
		t.Fatal("clone did not register the repository")
	}
	if _, _, err := run(t, "clone", src, dest, "--home", home); err == nil {
		t.Fatal("clone into a non-empty directory accepted")
	}
}

func manifestRepo(t *testing.T, links string) string {
	t.Helper()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, ".zshrc"), []byte("# zsh"), 0o644)
	os.MkdirAll(filepath.Join(d, "d"), 0o755)
	os.WriteFile(filepath.Join(d, ".dotfiles.config.json"), []byte(`{"links": [`+links+`]}`), 0o644)
	return d
}

func TestLinkRefusesHomeAsDestination(t *testing.T) {
	sandbox(t)
	r, home := manifestRepo(t, `{"src": ".zshrc", "dest": "~"}`), t.TempDir()
	must(t, "register", r)
	out := must(t, "status", "--home", home)
	if !strings.Contains(out, "refused") || !strings.Contains(out, "home folder") {
		t.Fatalf("status:\n%s", out)
	}
	out, _, err := run(t, "link", "--home", home, "--copy")
	if err == nil || !strings.Contains(out, "refused") {
		t.Fatalf("link accepted ~: %v\n%s", err, out)
	}
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		t.Fatal("home was moved or replaced")
	}
}

func TestLinkRefusesNestedDestinations(t *testing.T) {
	sandbox(t)
	r := manifestRepo(t, `{"src": "d", "dest": "~/a"}, {"src": ".zshrc", "dest": "~/a/rc"}`)
	home := t.TempDir()
	must(t, "register", r)
	if _, _, err := run(t, "link", "--home", home, "--copy"); err == nil || !strings.Contains(err.Error(), "inside") {
		t.Fatalf("nested destinations accepted: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, "a")); err == nil {
		t.Fatal("something was written")
	}
}

// The user deletes a copy and links again: unlink still restores the original.
func TestRelinkKeepsBackupThroughCommands(t *testing.T) {
	sandbox(t)
	r, home := manifestRepo(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`), t.TempDir()
	dest := filepath.Join(home, ".zshrc")
	os.WriteFile(dest, []byte("# mine"), 0o644)
	must(t, "register", r)
	must(t, "link", "--home", home, "--copy")
	os.Remove(dest)
	must(t, "link", "--home", home, "--copy")
	must(t, "unlink", "--force", "--home", home)
	if b, _ := os.ReadFile(dest); string(b) != "# mine" {
		t.Fatalf("not restored: %q", b)
	}
}

// Security round 2: a destination using another variable than the path ones
// is refused by name in status and link, and its value is never printed or
// used as a name; a remote-helper clone source and a register into
// ENVMGR_HOME are refused.
func TestUntrustedManifestAndSources(t *testing.T) {
	sandbox(t)
	const value = "CmdVarSecret11"
	t.Setenv("MYTOKEN", value)
	home := t.TempDir()
	r := manifestRepo(t, `{"src": ".zshrc", "dest": "~/x-$MYTOKEN"}, {"src": "d", "dest": "~/ok"}`)
	must(t, "register", r)
	out, _, _ := run(t, "status", "--home", home)
	if strings.Contains(out, value) || !strings.Contains(out, "refused") || !strings.Contains(out, "$MYTOKEN") {
		t.Errorf("status:\n%s", out)
	}
	out, errOut, err := run(t, "link", "--home", home, "--copy")
	if err == nil || strings.Contains(out+errOut, value) {
		t.Errorf("link: %v\n%s%s", err, out, errOut)
	}
	if ents, _ := os.ReadDir(home); len(ents) != 1 || ents[0].Name() != "ok" {
		t.Errorf("home after link: %v", ents)
	}

	if _, _, err := run(t, "clone", "fd::17", filepath.Join(t.TempDir(), "c")); err == nil || !strings.Contains(err.Error(), "remote helper") {
		t.Errorf("clone fd::17: %v", err)
	}
	em := os.Getenv("ENVMGR_HOME")
	os.WriteFile(filepath.Join(em, ".dotfiles.config.json"), []byte(`{"links": [{"src": "a", "dest": "~/a"}]}`), 0o644)
	if _, _, err := run(t, "register", em); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("register ENVMGR_HOME: %v", err)
	}
}

// F4: with --home different from $HOME, "$HOME" means --home, and the home
// $HOME names (here a fake one) is protected as well.
func TestHomeFlagGovernsHomeVariables(t *testing.T) {
	sandbox(t)
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	t.Setenv("USERPROFILE", realHome)
	precious := filepath.Join(realHome, "precious")
	os.WriteFile(precious, []byte("mine"), 0o644)
	r := manifestRepo(t, `{"src": ".zshrc", "dest": "$HOME/.zshrc-test"}`)
	home := t.TempDir()
	must(t, "register", r)
	out, _, _ := run(t, "status", "--home", home)
	if strings.Contains(out, realHome) {
		t.Errorf("$HOME expanded to the real home:\n%s", out)
	}
	run(t, "link", "--home", home, "--copy")
	if b, _ := os.ReadFile(precious); string(b) != "mine" {
		t.Fatal("the real home was changed")
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc-test")); err != nil {
		t.Errorf("$HOME/.zshrc-test not linked under --home: %v", err)
	}

	for _, dest := range []string{"$HOME", filepath.ToSlash(realHome)} {
		r2 := manifestRepo(t, `{"src": "d", "dest": "`+dest+`"}`)
		must(t, "register", r2)
		out, _, _ = run(t, "status", "--home", home)
		if !strings.Contains(out, "refused") {
			t.Errorf("%s as a destination was not refused:\n%s", dest, out)
		}
		run(t, "link", "--home", home, "--copy")
		if b, _ := os.ReadFile(precious); string(b) != "mine" {
			t.Fatal("the real home was changed")
		}
		if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
			t.Fatal("--home was moved")
		}
	}
}
