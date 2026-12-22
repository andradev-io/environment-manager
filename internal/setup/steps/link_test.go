package steps

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// Section 5, link: not applicable without a repository; blocked when --link
// asks for it and nothing will register one.
func TestLinkWithoutRepository(t *testing.T) {
	f := newFixture(t)
	wantState(t, f.detect(setup.IDLink, f.newEnv(nil)), setup.StateNotApplicable)
	y := yesEnv(f, map[string]string{AnswerLinkMode: LinkModeCopy})
	wantState(t, f.detect(setup.IDLink, y), setup.StateBlocked)
	y2 := yesEnv(f, map[string]string{AnswerLinkMode: LinkModeCopy, AnswerDotfilesSource: "https://example.invalid/x.git"})
	wantState(t, f.detect(setup.IDLink, y2), setup.StateNotApplicable)
}

func TestLinkMissingThenDone(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo)
	mode := f.linkModeHere()
	y := yesEnv(f, map[string]string{AnswerLinkMode: mode})
	st := f.detect(setup.IDLink, y)
	wantState(t, st, setup.StatePartial)
	op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	q := op.Confirmation()
	if !q.Unattended {
		t.Error("missing entries with --link are not answerable by --yes")
	}
	if a := op.Preview(); len(a) != 1 || len(a[0].Backups) != 0 || !strings.Contains(strings.Join(a[0].Command, " "), "envmgr dotfiles link") {
		t.Errorf("preview %+v", a)
	}
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Done || len(res.Changed) != 2 {
		t.Fatalf("%v %v %v\n%s", res.Outcome, res.Err, res.Changed, out)
	}
	st = f.detect(setup.IDLink, y)
	wantState(t, st, setup.StateDone)
	if mode == LinkModeCopy && !strings.Contains(st.Summary, "copies are not updated") {
		t.Errorf("summary %q", st.Summary)
	}
	if op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y)); op != nil || err != nil {
		t.Errorf("done: %v %v", op, err)
	}
}

// --yes without --link links nothing.
func TestLinkYesWithoutFlagLinksNothing(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	y := yesEnv(f, nil)
	st := f.detect(setup.IDLink, y)
	if _, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y)); !errors.Is(err, setup.ErrSkip) {
		t.Errorf("%v", err)
	}
}

// Attended: a conflict is backed up only after the confirmation that names
// the backup; a "no" changes nothing.
func TestLinkConflictNeedsExplicitConfirmation(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	mine := f.write(".vimrc", "mine\n")
	env := f.newEnv(map[string]string{AnswerLinkMode: f.linkModeHere()})
	st := f.detect(setup.IDLink, env)
	op, err := prepare(t, f.step(setup.IDLink), env, st, &scripted{t: t})
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	q := op.Confirmation()
	if q.Unattended || !strings.Contains(q.Text, "backup") {
		t.Errorf("confirmation %+v", q)
	}
	if b := op.Preview()[0].Backups; len(b) != 1 || !strings.Contains(b[0], ".vimrc.envmgr-bak-") {
		t.Errorf("backups %v", b)
	}
	// Through the runner: the person says no.
	r := f.run(attendedRun, map[string]string{AnswerLinkMode: f.linkModeHere()}, "n\n")
	r.outcome(t, setup.IDLink, setup.Skipped)
	if readFile(t, mine) != "mine\n" {
		t.Error("changed after a no")
	}
	// Yes: the original is in the backup.
	res, _ := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*"))
	if len(baks) != 1 || readFile(t, baks[0]) != "mine\n" {
		t.Errorf("backups %v", baks)
	}
}

// What the preview relied on changed before Run: that entry is left alone.
func TestLinkChangedAfterPreviewIsLeftAlone(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	y := yesEnv(f, map[string]string{AnswerLinkMode: f.linkModeHere()})
	st := f.detect(setup.IDLink, y)
	op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	late := f.write(".vimrc", "appeared after the preview\n")
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v", res.Outcome)
	}
	if readFile(t, late) != "appeared after the preview\n" {
		t.Error("the new file was replaced")
	}
	if baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*")); len(baks) != 0 {
		t.Errorf("backup made: %v", baks)
	}
}

// Hostile manifests: a destination at home, outside home, a missing source and
// escape sequences in names are never written and are listed for a person.
func TestLinkHostileManifest(t *testing.T) {
	f := newFixture(t)
	// "~" itself: the guard refuses the whole manifest (it would hold every
	// other destination); nothing is written.
	f.register(f.localRepo("repo-home", link{Src: "gitconfig", Dest: "~"}, link{Src: "vimrc", Dest: "~/.vimrc"}), "")
	r := f.run(yesRun, map[string]string{AnswerLinkMode: f.linkModeHere()}, "")
	if r.code != 3 {
		t.Errorf("exit %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".vimrc")); err == nil {
		t.Error("linked from a refused manifest")
	}

	f = newFixture(t)
	outside := filepath.Join(f.root, "outside", "x")
	repo := f.localRepo("repo",
		link{Src: "vimrc", Dest: filepath.ToSlash(outside)},
		link{Src: "nope\x1b[2J", Dest: "~/.nope"},
	)
	f.register(repo, "")
	r = f.run(yesRun, map[string]string{AnswerLinkMode: f.linkModeHere()}, "")
	if r.code != 3 {
		t.Errorf("exit %d\n%s", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, "\x1b") || strings.Contains(r.stdout, "\x1b") {
		t.Error("an escape sequence from the manifest reached the terminal")
	}
	if _, err := os.Lstat(outside); err == nil {
		t.Error("wrote outside home")
	}
	if fi, err := os.Lstat(f.home); err != nil || !fi.IsDir() {
		t.Error("home was replaced")
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".nope")); err == nil {
		t.Error("a missing source was linked")
	}
}

// Without symlink rights: --yes --link needs a person; --copy copies.
func TestLinkNoSymlinkRights(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo)
	f.d.sys.symlinks = func() (bool, error) { return false, nil }
	y := yesEnv(f, map[string]string{AnswerLinkMode: LinkModeSymlink})
	st := f.detect(setup.IDLink, y)
	if _, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y)); !isPersonNeeded(err) {
		t.Errorf("%v", err)
	}
	// Attended: the mode is asked; "check again" re-tests, then copy.
	env := f.newEnv(nil)
	calls := 0
	f.d.sys.symlinks = func() (bool, error) { calls++; return false, nil }
	ask := &scripted{t: t, choose: map[string]string{AnswerLinkMode: "1"}}
	op, err := prepare(t, f.step(setup.IDLink), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if !strings.Contains(strings.Join(op.Preview()[0].Command, " "), "--copy") {
		t.Errorf("not copy mode: %v", op.Preview()[0].Command)
	}
	// --copy under --yes copies.
	yc := yesEnv(f, map[string]string{AnswerLinkMode: LinkModeCopy})
	op, err = prepare(t, f.step(setup.IDLink), yc, st, flagAsker(yc))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	if fi, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("not a copy: %v", err)
	}
}

// --plan --link without symlink rights reports that a person is needed; the
// flag's "symlink" is not an answer to the copy menu.
func TestPlanLinkNoSymlinkRights(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	f.d.sys.symlinks = func() (bool, error) { return false, nil }
	for _, mode := range []runMode{planRun, planYesRun} {
		r := f.run(mode, map[string]string{AnswerLinkMode: LinkModeSymlink}, "")
		if strings.Contains(r.stdout+r.stderr, "not one of the choices") || !strings.Contains(r.stdout, "envmgr dotfiles link --copy") {
			t.Errorf("mode %v:\nstdout: %s\nstderr: %s", mode, r.stdout, r.stderr)
		}
	}
}

// A deleted link is reported and repaired by the next run.
func TestLinkDeletedLinkIsRepaired(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo)
	ans := map[string]string{AnswerLinkMode: f.linkModeHere()}
	if r := f.run(yesRun, ans, ""); r.entry(t, setup.IDLink).Outcome != setup.Done {
		t.Fatalf("first run: %s", r.stderr)
	}
	if f.linkModeHere() == LinkModeCopy {
		t.Skip("copies: deleting one is a user's choice the record keeps; covered by the dotfiles package")
	}
	if err := os.Remove(filepath.Join(f.home, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	plan := f.run(planYesRun, ans, "")
	if !strings.Contains(plan.stdout, "missing") {
		t.Errorf("plan does not report it:\n%s", plan.stdout)
	}
	r := f.run(yesRun, ans, "")
	r.outcome(t, setup.IDLink, setup.Done)
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err != nil {
		t.Error("not repaired")
	}
}

// approveLinks records links of repo as approved (dotfiles-approved.json), as
// an earlier `envmgr dotfiles link` or an attended setup run would have;
// none given: the default links.
func (f *fixture) approveLinks(repo string, links ...link) {
	f.t.Helper()
	if len(links) == 0 {
		links = defaultLinks
	}
	var ls []dotfiles.ApprovedLink
	for _, l := range links {
		ls = append(ls, dotfiles.ApprovedLink{Dest: l.Dest, Src: l.Src, OS: l.OS})
	}
	if err := (dotfiles.Store{Dir: f.em}).SaveApproval(dotfiles.Approval{Repo: repo, Links: ls}); err != nil {
		f.t.Fatal(err)
	}
}

// --yes --link does not link a sensitive destination (~/.gitconfig) that was
// never approved; it links the others and leaves that one to a person. Once
// approved (here: by an attended run), --yes links it.
func TestLinkYesSkipsUnapprovedSensitive(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	y := yesEnv(f, map[string]string{AnswerLinkMode: f.linkModeHere()})
	st := f.detect(setup.IDLink, y)
	op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	res, out := runOp(t, op, true)
	if res.Outcome != setup.NeedsPerson || len(res.Changed) != 1 || !strings.HasSuffix(res.Changed[0], ".vimrc") {
		t.Fatalf("%v %v %v\n%s", res.Outcome, res.Err, res.Changed, out)
	}
	var left string
	for _, l := range res.Leftovers {
		left += l.Text + "\n"
	}
	if !strings.Contains(left, ".gitconfig") || !strings.Contains(left, "sensitive") {
		t.Errorf("leftovers:\n%s", left)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err == nil {
		t.Fatal("an unapproved sensitive destination was linked under --yes")
	}
	// what --yes linked is approved now; ~/.gitconfig is not
	svc := dotfiles.Service{Store: dotfiles.Store{Dir: f.em}, Home: f.home}
	if rev, err := svc.Review(repo); err != nil || len(rev.Changes) != 1 || rev.Changes[0].Link.Dest != "~/.gitconfig" {
		t.Fatalf("review after --yes: %+v %v", rev.Changes, err)
	}

	// attended: the person confirms the preview, which approves it
	env := f.newEnv(map[string]string{AnswerLinkMode: f.linkModeHere()})
	st = f.detect(setup.IDLink, env)
	op, err = prepare(t, f.step(setup.IDLink), env, st, &scripted{t: t})
	if err != nil || op == nil {
		t.Fatalf("attended: %v %v", op, err)
	}
	if res, out := runOp(t, op, false); res.Outcome != setup.Done {
		t.Fatalf("attended: %v %v\n%s", res.Outcome, res.Err, out)
	}
	if rev, err := svc.Review(repo); err != nil || len(rev.Changes) != 0 {
		t.Fatalf("review after the attended run: %+v %v", rev.Changes, err)
	}
}
