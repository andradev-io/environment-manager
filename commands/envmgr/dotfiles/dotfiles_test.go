package dotfiles

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// sandbox points ENVMGR_HOME, LOCALAPPDATA (the Windows tools folder), the
// home and XDG folders and git's configuration at temp folders: status and
// link --dry-run run git, which then reads no file of the user's or the
// system's (the temp configuration trusts the throwaway repositories and
// names a committer for the tests' own git commands).
func sandbox(t *testing.T) {
	t.Helper()
	t.Setenv("ENVMGR_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	h := t.TempDir()
	cfg := filepath.Join(h, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[safe]\n\tdirectory = *\n[user]\n\tname = t\n\temail = t@t\n[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": h, "USERPROFILE": h, "APPDATA": filepath.Join(h, "AppData"),
		"XDG_CONFIG_HOME": filepath.Join(h, ".config"), "XDG_DATA_HOME": filepath.Join(h, ".local", "share"),
		"XDG_STATE_HOME":      filepath.Join(h, ".local", "state"),
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": cfg,
	} {
		t.Setenv(k, v)
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

// gitT runs the test's own git command (in dir unless it is "").
func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// planIDOf is the id on the "plan id: " line of out ("" when there is none).
func planIDOf(out string) string {
	id := ""
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "plan id: "); ok {
			id = v
		}
	}
	return id
}

// tree lists a folder without following links: path -> kind and content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		switch {
		case err != nil:
			out[rel] = "error"
		case d.Type()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			out[rel] = "link " + l
		case d.IsDir():
			out[rel] = "dir"
		default:
			b, _ := os.ReadFile(p)
			out[rel] = "file " + string(b)
		}
		return nil
	})
	return out
}

func sameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Errorf("%s changed: %v -> %v", what, before, after)
		return
	}
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed at %s: %q -> %q", what, k, v, after[k])
		}
	}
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

// Phase E decision 23: status shows the repository's git state; it never
// fails because of git.
func TestStatusShowsRepositoryState(t *testing.T) {
	sandbox(t)
	home := t.TempDir()

	// not a work tree
	must(t, "register", repo(t))
	if out := must(t, "status", "--home", home); !strings.Contains(out, "\ngit:        not a git work tree\n") {
		t.Fatalf("plain folder:\n%s", out)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitT(t, "", "init", "-q", "--bare", origin)
	seed := repo(t)
	gitT(t, seed, "init", "-q")
	gitT(t, seed, "add", "-A")
	gitT(t, seed, "commit", "-qm", "one")
	gitT(t, seed, "push", "-q", origin, "HEAD:refs/heads/main")
	clone := filepath.Join(t.TempDir(), "dots")
	gitT(t, "", "clone", "-q", "-b", "main", origin, clone)
	must(t, "register", clone)

	head := gitT(t, clone, "rev-parse", "HEAD")[:12]
	out := must(t, "status", "--home", home)
	for _, want := range []string{
		"\nbranch:     main at " + head + "\n",
		"\nupstream:   origin/main, up to date as of the last fetch\n",
		"\nchanges:    none to tracked files\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("clean clone: no %q in\n%s", want, out)
		}
	}

	// one commit ahead, one behind once fetched, one tracked file changed;
	// an untracked file does not count
	os.WriteFile(filepath.Join(clone, "local"), []byte("x"), 0o644)
	gitT(t, clone, "add", "local")
	gitT(t, clone, "commit", "-qm", "local")
	os.WriteFile(filepath.Join(seed, "remote"), []byte("x"), 0o644)
	gitT(t, seed, "add", "remote")
	gitT(t, seed, "commit", "-qm", "remote")
	gitT(t, seed, "push", "-q", origin, "HEAD:refs/heads/main")
	gitT(t, clone, "fetch", "-q")
	os.WriteFile(filepath.Join(clone, ".zshrc"), []byte("# edited"), 0o644)
	os.WriteFile(filepath.Join(clone, "untracked"), []byte("x"), 0o644)
	out = must(t, "status", "--home", home)
	for _, want := range []string{
		"\nupstream:   origin/main, 1 ahead and 1 behind since the last fetch\n",
		"\nchanges:    1 tracked file changed\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("changed clone: no %q in\n%s", want, out)
		}
	}
	if _, err := os.Lstat(filepath.Join(clone, ".git", "index.lock")); err == nil {
		t.Fatal("status left an index.lock")
	}

	// no upstream
	gitT(t, clone, "checkout", "-q", "-b", "topic")
	if out = must(t, "status", "--home", home); !strings.Contains(out, "\nbranch:     topic at ") || !strings.Contains(out, "\nupstream:   none\n") {
		t.Fatalf("topic branch:\n%s", out)
	}

	// git missing: status still lists the entries
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	out, errOut, err := run(t, "status", "--home", home)
	os.Setenv("PATH", path)
	if err != nil || !strings.Contains(out, "\ngit:        not installed or not in PATH") || !strings.Contains(out, ".zshrc") {
		t.Fatalf("git missing: %v\n%s%s", err, out, errOut)
	}

	// a hooks folder that is not empty: status says why and goes on
	hook := filepath.Join(os.Getenv("ENVMGR_HOME"), "dotfiles", "no-hooks", "post-checkout")
	os.WriteFile(hook, []byte("#!/bin/sh\n"), 0o755)
	if out, _, err = run(t, "status", "--home", home); err != nil || !strings.Contains(out, "\ngit:        could not read the repository state: ") || !strings.Contains(out, ".zshrc") {
		t.Fatalf("hooks folder not empty: %v\n%s", err, out)
	}
}

// Phase E decision 23: link --dry-run prints the plan id; link --expect-plan
// applies only that plan; a stale id prints the new plan and its id and
// fails, nothing written; --expect-plan is refused with --dry-run and when
// it is not an id.
func TestLinkPlanIDFlags(t *testing.T) {
	sandbox(t)
	r, home := repo(t), t.TempDir()
	em := os.Getenv("ENVMGR_HOME")
	os.WriteFile(filepath.Join(home, ".zshrc"), []byte("# mine"), 0o644)
	must(t, "register", r)

	dry := must(t, "link", "--home", home, "--dry-run", "--copy")
	id := planIDOf(dry)
	if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" || !strings.HasSuffix(dry, "plan id: "+id+"\n") {
		t.Fatalf("dry run:\n%s", dry)
	}
	if again := planIDOf(must(t, "link", "--home", home, "--dry-run", "--copy")); again != id {
		t.Fatalf("a second dry run: %s, want %s", again, id)
	}
	if other := planIDOf(must(t, "link", "--home", home, "--dry-run")); other == id || other == "" {
		t.Fatalf("link mode gave id %q (copy mode %s)", other, id)
	}

	homeBefore, emBefore := tree(t, home), tree(t, em)
	for _, args := range [][]string{
		{"--dry-run", "--expect-plan", id},
		{"--expect-plan", ""},
		{"--expect-plan", "abc"},
		{"--expect-plan", strings.ToUpper(id)},
		{"--expect-plan", id + "0"},
		{"--expect-plan", " " + id},
	} {
		out, _, err := run(t, append([]string{"link", "--home", home, "--copy"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "--expect-plan") || out != "" {
			t.Fatalf("%q: %v\n%s", args, err, out)
		}
	}
	sameTree(t, "home after the refused flags", homeBefore, tree(t, home))
	sameTree(t, "ENVMGR_HOME after the refused flags", emBefore, tree(t, em))

	// the file in the way changes: the id is stale
	when := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(home, ".zshrc"), when, when)
	homeBefore = tree(t, home)
	record := filepath.Join(em, "dotfiles-applied.json")
	_, recErr := os.Stat(record)
	out, _, err := run(t, "link", "--home", home, "--copy", "--expect-plan", id)
	if err == nil || err.Error() != "the plan changed; review the new plan" {
		t.Fatalf("stale id: %v\n%s", err, out)
	}
	fresh := planIDOf(out)
	if fresh == "" || fresh == id || !strings.Contains(out, "would-copied") || !strings.HasSuffix(out, "plan id: "+fresh+"\n") {
		t.Fatalf("stale id output:\n%s", out)
	}
	sameTree(t, "home after a stale id", homeBefore, tree(t, home))
	if _, err := os.Stat(record); (err == nil) != (recErr == nil) {
		t.Fatalf("the record appeared or went: %v", err)
	}

	// the copy-mode id does not apply in link mode
	if _, _, err := run(t, "link", "--home", home, "--expect-plan", fresh); err == nil || err.Error() != "the plan changed; review the new plan" {
		t.Fatalf("copy-mode id in link mode: %v", err)
	}

	// the id shown applies, once
	out = must(t, "link", "--home", home, "--copy", "--expect-plan", fresh)
	if planIDOf(out) != "" || !strings.Contains(out, "copied") {
		t.Fatalf("apply:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".config", "nvim", "init.lua")); string(b) != "-- nvim" {
		t.Fatalf("not applied: %q", b)
	}
	if _, _, err := run(t, "link", "--home", home, "--copy", "--expect-plan", fresh); err == nil || err.Error() != "the plan changed; review the new plan" {
		t.Fatalf("replay: %v", err)
	}

	// a plain link prints no id
	if out := must(t, "link", "--home", home, "--copy"); planIDOf(out) != "" {
		t.Fatalf("plain link printed an id:\n%s", out)
	}
}
