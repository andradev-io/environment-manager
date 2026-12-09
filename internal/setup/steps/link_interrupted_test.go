package steps

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// interruptedVimrc records an unfinished link of ~/.vimrc (its intent was
// saved; nothing was moved aside or written) and returns its destination.
func interruptedVimrc(t *testing.T, f *fixture, repo, mode string) string {
	t.Helper()
	imode := "copy"
	if mode == LinkModeSymlink {
		imode = "symlink"
	}
	dest := filepath.Join(f.home, ".vimrc")
	intent := &dotfiles.Intent{Src: filepath.Join(repo, "vimrc"), Mode: imode, Backup: dest + ".envmgr-bak-20261129-095959"}
	if err := (dotfiles.Store{Dir: f.em}).SaveApplied(dotfiles.Applied{Links: []dotfiles.AppliedLink{{Dest: dest, Intent: intent}}}); err != nil {
		t.Fatal(err)
	}
	return dest
}

// An interrupted entry whose completion moves the user's file aside: the
// preview lists that backup, and the apply completes the entry with it.
func TestLinkInterruptedNeedsBackup(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	mode := f.linkModeHere()
	interruptedVimrc(t, f, repo, mode)
	mine := f.write(".vimrc", "mine\n")
	env := f.newEnv(map[string]string{AnswerLinkMode: mode})
	st := f.detect(setup.IDLink, env)
	op, err := prepare(t, f.step(setup.IDLink), env, st, &scripted{t: t})
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	backups := op.Preview()[0].Backups
	if len(backups) != 1 || !strings.Contains(backups[0], ".vimrc.envmgr-bak-") {
		t.Fatalf("preview backups %v", backups)
	}
	if q := op.Confirmation(); q.Unattended || !strings.Contains(q.Text, "backup") {
		t.Errorf("confirmation %+v", q)
	}
	res, out := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*"))
	if len(baks) != 1 || readFile(t, baks[0]) != "mine\n" || !strings.HasSuffix(backups[0], filepath.Base(baks[0])) {
		t.Errorf("backups on disk %v, previewed %v", baks, backups)
	}
	if readFile(t, mine) == "mine\n" {
		t.Error("the entry was not completed")
	}
}

// An interrupted entry that needs no backup at the preview, where a file
// appears after the preview: it is left alone, the file is not moved aside.
func TestLinkInterruptedDestAppearsAfterPreview(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	mode := f.linkModeHere()
	interruptedVimrc(t, f, repo, mode)
	env := f.newEnv(map[string]string{AnswerLinkMode: mode})
	st := f.detect(setup.IDLink, env)
	op, err := prepare(t, f.step(setup.IDLink), env, st, &scripted{t: t})
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if b := op.Preview()[0].Backups; len(b) != 0 {
		t.Fatalf("preview backups %v", b)
	}
	late := f.write(".vimrc", "appeared after the preview\n")
	res, out := runOp(t, op, false)
	if res.Outcome != setup.Failed || !strings.Contains(out, "what would be moved aside changed") {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if readFile(t, late) != "appeared after the preview\n" {
		t.Error("the new file was replaced")
	}
	if baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*")); len(baks) != 0 {
		t.Errorf("backup made: %v", baks)
	}
}

// An interrupted entry that needs no backup completes, as before.
func TestLinkInterruptedNoBackupCompletes(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	mode := f.linkModeHere()
	dest := interruptedVimrc(t, f, repo, mode)
	env := f.newEnv(map[string]string{AnswerLinkMode: mode})
	st := f.detect(setup.IDLink, env)
	op, err := prepare(t, f.step(setup.IDLink), env, st, &scripted{t: t})
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if b := op.Preview()[0].Backups; len(b) != 0 {
		t.Fatalf("preview backups %v", b)
	}
	res, out := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	found := false
	for _, c := range res.Changed {
		found = found || c == dest
	}
	if !found {
		t.Errorf("changed %v, want %s", res.Changed, dest)
	}
	if baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*")); len(baks) != 0 {
		t.Errorf("backup made: %v", baks)
	}
}
