package dotfiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	idot "github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/spf13/cobra"
)

// gitRepo commits the files of repo(t) (nvim -> ~/.config/nvim and the
// sensitive .zshrc -> ~/.zshrc) into a new local git repository.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src := repo(t)
	for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-C", src}, a...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v %s", a, err, out)
		}
	}
	return src
}

// asPerson makes the commands believe a terminal is there and answers every
// question with answer; it counts the questions.
func asPerson(t *testing.T, answer bool) *int {
	t.Helper()
	n := 0
	oldI, oldC := interactive, confirm
	interactive = func() bool { return true }
	confirm = func(*cobra.Command, idot.Review) (bool, error) { n++; return answer, nil }
	t.Cleanup(func() { interactive, confirm = oldI, oldC })
	return &n
}

func noPerson(t *testing.T) {
	t.Helper()
	old := interactive
	interactive = func() bool { return false }
	t.Cleanup(func() { interactive = old })
}

func symlinksWork(t *testing.T) bool {
	t.Helper()
	d := t.TempDir()
	return os.Symlink(filepath.Join(d, "x"), filepath.Join(d, "l")) == nil
}

func TestCloneLinkAndPullAskFirst(t *testing.T) {
	sandbox(t)
	noPerson(t)
	src, home := gitRepo(t), t.TempDir()
	dest := filepath.Join(t.TempDir(), "cloned")

	// no terminal, no --yes: cloned and registered, nothing linked, exit 2
	_, errOut, err := run(t, "clone", src, dest, "--link", "--home", home)
	if exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("clone --link: code %d, %v", exitcode.Code(err), err)
	}
	if !strings.Contains(errOut, "+ ~/.zshrc") || !strings.Contains(errOut, "[sensitive]") || !strings.Contains(errOut, "+ ~/.config/nvim") {
		t.Errorf("review:\n%s", errOut)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config")); err == nil {
		t.Fatal("linked without approval")
	}
	if _, err := os.Stat(filepath.Join(dest, "nvim")); err != nil {
		t.Fatal("not cloned")
	}

	// pull: the same; --yes without --allow-sensitive: refused too
	for _, args := range [][]string{{"pull"}, {"pull", "--yes"}} {
		_, _, err := run(t, append(args, "--home", home)...)
		if exitcode.Code(err) != exitcode.Refused {
			t.Fatalf("%v: code %d, %v", args, exitcode.Code(err), err)
		}
		if _, err := os.Lstat(filepath.Join(home, ".zshrc")); err == nil {
			t.Fatalf("%v linked", args)
		}
	}
	if !strings.Contains(func() string { _, _, err := run(t, "pull", "--yes", "--home", home); return err.Error() }(), "--allow-sensitive") {
		t.Error("the refusal does not name --allow-sensitive")
	}

	// a person who says no: nothing linked, exit 0
	n := asPerson(t, false)
	_, errOut, err = run(t, "pull", "--allow-sensitive", "--home", home)
	if err != nil || *n != 1 || !strings.Contains(errOut, "nothing was linked") {
		t.Fatalf("declined: %v, asked %d\n%s", err, *n, errOut)
	}
	if _, err := os.Lstat(filepath.Join(home, ".zshrc")); err == nil {
		t.Fatal("linked after a no")
	}
	if !symlinksWork(t) {
		t.Skip("symbolic links are not allowed here; the linking part needs them (pull links, it does not copy)")
	}
	// yes: linked, approved; the next pull asks nothing
	n = asPerson(t, true)
	if _, errOut, err := run(t, "pull", "--allow-sensitive", "--home", home); err != nil || *n != 1 {
		t.Fatalf("approved: %v asked %d\n%s", err, *n, errOut)
	}
	if fi, err := os.Lstat(filepath.Join(home, ".zshrc")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not linked: %v", err)
	}
	if _, errOut, err := run(t, "pull", "--home", home); err != nil || *n != 1 || strings.Contains(errOut, "approved") {
		t.Fatalf("unchanged pull: %v asked %d\n%s", err, *n, errOut)
	}
}

// An explicit link approves what it linked: pull does not ask about it.
func TestLinkApproves(t *testing.T) {
	sandbox(t)
	noPerson(t)
	r, home := manifestRepo(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`), t.TempDir()
	must(t, "register", r)
	must(t, "link", "--home", home, "--copy")
	svc := idot.Service{Store: idot.Store{Dir: os.Getenv("ENVMGR_HOME")}, Home: home}
	rev, err := svc.Review("")
	if err != nil || len(rev.Changes) != 0 {
		t.Fatalf("after link: %+v %v", rev.Changes, err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("ENVMGR_HOME"), "dotfiles-approved.json")); err != nil {
		t.Fatalf("no approval record: %v", err)
	}
	// a dry run approves nothing new
	os.WriteFile(filepath.Join(r, ".dotfiles.config.json"), []byte(`{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "d", "dest": "~/.config/d"}]}`), 0o644)
	must(t, "link", "--home", home, "--copy", "--dry-run")
	if rev, _ := svc.Review(""); len(rev.Changes) != 1 {
		t.Fatalf("dry run approved: %+v", rev.Changes)
	}
}
