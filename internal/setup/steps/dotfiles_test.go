package steps

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/setup"
)

func prepare(t *testing.T, s setup.Step, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	t.Helper()
	return s.Prepare(context.Background(), env, st, ask)
}

func yesEnv(f *fixture, answers map[string]string) *setup.Env {
	env := f.newEnv(answers)
	env.Unattended = true
	return env
}

func flagAsker(env *setup.Env) setup.Asker {
	return setup.NewFlagAsker(env.Inputs.Answers, env.PlanOnly)
}

func previewText(op setup.Operation) string {
	var b strings.Builder
	for _, a := range op.Preview() {
		b.WriteString(a.Summary + "\n" + strings.Join(a.Command, " ") + "\n" + strings.Join(a.Runs, " ") + "\n" + strings.Join(a.Backups, "\n") + "\n")
	}
	return b.String()
}

// Section 5, dotfiles table: one test per row.
func TestDotfilesNothingRegisteredIsTodo(t *testing.T) {
	f := newFixture(t)
	env := f.newEnv(nil)
	wantState(t, f.detect(setup.IDDotfiles, env), setup.StateTodo)
	// --yes without --dotfiles: skipped, nothing asked.
	y := yesEnv(f, nil)
	st := f.detect(setup.IDDotfiles, y)
	if _, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y)); !errors.Is(err, setup.ErrSkip) {
		t.Errorf("--yes without --dotfiles: %v, want skip", err)
	}
}

func TestDotfilesRegisteredIsDone(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "https://user:TOKEN123@example.invalid/x.git")
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	wantState(t, st, setup.StateDone)
	for _, fd := range st.Findings {
		if strings.Contains(fd.Detail, "TOKEN123") {
			t.Errorf("credential shown: %q", fd.Detail)
		}
	}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, &scripted{t: t})
	if op != nil || err != nil {
		t.Errorf("done: %v %v", op, err)
	}
}

func TestDotfilesRegisteredFolderGoneIsPartial(t *testing.T) {
	f := newFixture(t)
	gone := filepath.Join(f.root, "gone")
	f.register(gone, "https://user:TOKEN123@example.invalid/x.git")
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	wantState(t, st, setup.StatePartial)
	if strings.Contains(st.Findings[0].Fix, "TOKEN123") || !strings.Contains(st.Findings[0].Fix, "clone it again") {
		t.Errorf("fix %q", st.Findings[0].Fix)
	}
	// --yes: needs a person (nothing requested).
	y := yesEnv(f, nil)
	if _, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y)); !isPersonNeeded(err) {
		t.Errorf("--yes: %v", err)
	}
	// Attended: register another folder instead.
	repo := f.localRepo("repo")
	ask := &scripted{t: t, choose: map[string]string{qDotfilesRepair: "label:use a folder"}, input: map[string]string{AnswerDotfilesSource: repo}}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	res, _ := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	wantState(t, f.detect(setup.IDDotfiles, env), setup.StateDone)
}

func TestDotfilesManifestMissingIsPartial(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.root, "nomanifest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.register(dir, "")
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	wantState(t, st, setup.StatePartial)
	if !strings.Contains(st.Findings[0].Fix, `"links"`) {
		t.Errorf("no manifest example: %q", st.Findings[0].Fix)
	}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, &scripted{t: t})
	if op != nil || err != nil {
		t.Errorf("%v %v: a person fixes the repository", op, err)
	}
}

// A clone that was made but not registered (a stop between clone and save)
// is registered by the next --yes run.
func TestDotfilesCloneNotRegisteredIsPartialAndRegistered(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	dest := filepath.Join(f.home, "dotfiles")
	f.git(f.root, "clone", "-q", src, dest)
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: src})
	st := f.detect(setup.IDDotfiles, y)
	wantState(t, st, setup.StatePartial)
	op, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if q := op.Confirmation(); !q.Unattended {
		t.Error("registering the requested clone is not answerable by --yes")
	}
	if a := op.Preview()[0]; a.Runs != nil || a.Command[2] != "register" {
		t.Errorf("preview %+v", a)
	}
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	wantState(t, f.detect(setup.IDDotfiles, y), setup.StateDone)
}

func TestDotfilesDestinationNotEmptyIsBlocked(t *testing.T) {
	f := newFixture(t)
	f.write("dotfiles/notes.txt", "mine\n")
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: "https://example.invalid/x.git"})
	wantState(t, f.detect(setup.IDDotfiles, y), setup.StateBlocked)
	// A half-finished clone (a .git folder without a commit) is blocked too.
	f2 := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f2.home, "dotfiles", ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	f2.write("dotfiles/.git/HEAD", "ref: refs/heads/main\n")
	f2.write("dotfiles/.git/config", "[remote \"origin\"]\n\turl = https://example.invalid/x.git\n")
	y2 := yesEnv(f2, map[string]string{AnswerDotfilesSource: "https://example.invalid/x.git"})
	st := f2.detect(setup.IDDotfiles, y2)
	wantState(t, st, setup.StateBlocked)
	if !strings.Contains(st.Findings[0].Detail, "did not finish") {
		t.Errorf("detail %q", st.Findings[0].Detail)
	}
}

func TestDotfilesUnreadableConfigIsUnknownAndKept(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.em, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.em, "dotfiles.json")
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := f.localRepo("repo")
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: repo})
	st := f.detect(setup.IDDotfiles, y)
	wantState(t, st, setup.StateUnknown)
	if _, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y)); !isPersonNeeded(err) {
		t.Errorf("%v", err)
	}
	if readFile(t, p) != "{not json" {
		t.Error("dotfiles.json was overwritten")
	}
}

// --dotfiles X while another repository is registered: needs a person.
func TestDotfilesOtherRepositoryRegisteredNeedsPerson(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	other := f.localRepo("other")
	r := f.run(yesRun, map[string]string{AnswerDotfilesSource: other}, "")
	r.outcome(t, setup.IDDotfiles, setup.NeedsPerson)
	if r.code != 3 {
		t.Errorf("exit %d", r.code)
	}
	cfg := readFile(t, filepath.Join(f.em, "dotfiles.json"))
	if strings.Contains(cfg, "other") {
		t.Error("registration changed")
	}
}

func TestDotfilesRegisterFolderFromFlag(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	r := f.run(yesRun, map[string]string{AnswerDotfilesSource: repo}, "")
	r.outcome(t, setup.IDDotfiles, setup.Done)
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: repo})
	wantState(t, f.detect(setup.IDDotfiles, y), setup.StateDone)
	// The same flag again: already done, exit 0.
	r2 := f.run(yesRun, map[string]string{AnswerDotfilesSource: repo}, "")
	r2.outcome(t, setup.IDDotfiles, setup.AlreadyDone)
	if r2.code != 0 {
		t.Errorf("exit %d", r2.code)
	}
}

// A folder without a manifest cannot be registered: blocked, exit 3.
func TestDotfilesFolderWithoutManifestIsBlocked(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.root, "plain")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: dir})
	wantState(t, f.detect(setup.IDDotfiles, y), setup.StateBlocked)
	r := f.run(yesRun, map[string]string{AnswerDotfilesSource: dir}, "")
	if r.code != 3 {
		t.Errorf("exit %d", r.code)
	}
}

// A clone source with credentials is never printed, in the preview, the plan
// report or the summary.
func TestDotfilesCredentialsNeverPrinted(t *testing.T) {
	f := newFixture(t)
	for _, src := range []string{
		"https://user:TOKEN123@example.invalid/x.git",
		"https://example.invalid/x.git?access_token=TOKEN123",
		"user:TOKEN123@example.invalid:x.git",
	} {
		y := yesEnv(f, map[string]string{AnswerDotfilesSource: src})
		st := f.detect(setup.IDDotfiles, y)
		op, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y))
		if err != nil || op == nil {
			t.Fatalf("%s: %v %v", src, op, err)
		}
		if p := previewText(op); strings.Contains(p, "TOKEN123") {
			t.Errorf("preview shows the credential:\n%s", p)
		}
		r := f.run(planYesRun, map[string]string{AnswerDotfilesSource: src}, "")
		if strings.Contains(r.stdout+r.stderr, "TOKEN123") {
			t.Errorf("plan shows the credential:\n%s\n%s", r.stdout, r.stderr)
		}
	}
}

// An ext:: source runs nothing: since the last fix round the step refuses a
// remote-helper source before the preview (git's default rules would refuse
// the transport too).
func TestDotfilesExtSourceRunsNothing(t *testing.T) {
	f := newFixture(t)
	needGit(t)
	marker := filepath.Join(f.root, "pwned")
	src := "ext::sh -c touch% " + filepath.ToSlash(marker)
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: src})
	st := f.detect(setup.IDDotfiles, y)
	wantState(t, st, setup.StateBlocked)
	op, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y))
	if op != nil || !isPersonNeeded(err) || !strings.Contains(err.Error(), "remote helper") {
		t.Errorf("prepared %v %v", op, err)
	}
	f.run(yesRun, map[string]string{AnswerDotfilesSource: src}, "").outcome(t, setup.IDDotfiles, setup.NeedsPerson)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the ext:: command ran")
	}
	if _, err := os.Stat(filepath.Join(f.em, "dotfiles.json")); err == nil {
		t.Error("registered after a failed clone")
	}
}

// A typo in the URL: the step fails, a rerun with the right URL works.
func TestDotfilesWrongURLFailsThenRerunWorks(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	bad := src + "-typo"
	r := f.run(yesRun, map[string]string{AnswerDotfilesSource: bad}, "")
	r.outcome(t, setup.IDDotfiles, setup.Failed)
	if r.code != 1 {
		t.Errorf("exit %d", r.code)
	}
	if !strings.Contains(r.stderr, "retry: envmgr setup --step dotfiles") {
		t.Errorf("no retry command:\n%s", r.stderr)
	}
	r2 := f.run(yesRun, map[string]string{AnswerDotfilesSource: src}, "")
	r2.outcome(t, setup.IDDotfiles, setup.Done)
}

// No git: a clone is blocked, registering a folder works.
func TestDotfilesWithoutGit(t *testing.T) {
	f := newFixture(t)
	f.d.sys.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	y := yesEnv(f, map[string]string{AnswerDotfilesSource: "https://example.invalid/x.git"})
	st := f.detect(setup.IDDotfiles, y)
	wantState(t, st, setup.StateBlocked)
	if !strings.Contains(st.Findings[0].Fix, "git-scm.com") {
		t.Errorf("no install hint: %q", st.Findings[0].Fix)
	}
	repo := f.localRepo("repo")
	y2 := yesEnv(f, map[string]string{AnswerDotfilesSource: repo})
	wantState(t, f.detect(setup.IDDotfiles, y2), setup.StateTodo)
	// Attended without git: the menu offers no clone.
	env := f.newEnv(nil)
	st = f.detect(setup.IDDotfiles, env)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesAction: "s"}}
	if _, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); !errors.Is(err, setup.ErrSkip) {
		t.Errorf("%v", err)
	}
}

// Attended: a clone destination that is not empty is asked again; three bad
// answers skip the step. Clone destination equal to home is refused.
func TestDotfilesAttendedRefusesBadDestination(t *testing.T) {
	f := newFixture(t)
	f.write("notes.txt", "x")
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesAction: "label:clone a repository"},
		input: map[string]string{AnswerDotfilesSource: "https://example.invalid/x.git", AnswerDotfilesDir: f.home}}
	// refused by the repository-folder rule (Service.CheckRepoDir) before the
	// folder is looked at
	if _, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); err == nil || !strings.Contains(err.Error(), "is your home folder") {
		t.Errorf("home as destination: %v", err)
	}
	ask.input[AnswerDotfilesDir] = filepath.Join(f.home, "notes.txt")
	if _, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); err == nil {
		t.Error("a file as destination was accepted")
	}
}

// The scripted asker's Input fails on an invalid answer; the real prompt
// re-asks. Here: a folder typed at the URL question is refused.
func TestDotfilesFolderTypedAsURL(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesAction: "label:clone a repository"}, input: map[string]string{AnswerDotfilesSource: repo}}
	if _, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("%v", err)
	}
}

// An unregistered checkout at ~/dotfiles is offered for registration.
func TestDotfilesFoundCheckoutOffered(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	f.git(f.root, "clone", "-q", src, filepath.Join(f.home, "dotfiles"))
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	wantState(t, st, setup.StatePartial)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesAction: "label:register the checkout"}}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if op.Confirmation().Unattended {
		t.Error("an offer nobody requested by flag is answerable by --yes")
	}
	// --yes without --dotfiles does not register it.
	y := yesEnv(f, nil)
	if _, err := prepare(t, f.step(setup.IDDotfiles), y, st, flagAsker(y)); !errors.Is(err, setup.ErrSkip) {
		t.Errorf("%v", err)
	}
}

func TestReadCheckout(t *testing.T) {
	dir := t.TempDir()
	g := filepath.Join(dir, ".git")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(g, "refs", "heads"), 0o755))
	must(os.WriteFile(filepath.Join(g, "config"), []byte("[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = nope\n[remote \"origin\"]\n\turl = \"file:///x/y.git\" ; comment\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"), 0o644))
	must(os.WriteFile(filepath.Join(g, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	c := readCheckout(dir)
	if !c.IsRepo || c.Origin != "file:///x/y.git" || c.HasHEAD {
		t.Errorf("%+v", c)
	}
	must(os.WriteFile(filepath.Join(g, "packed-refs"), []byte("# pack-refs\n"+strings.Repeat("a", 40)+" refs/heads/main\n"), 0o644))
	if !readCheckout(dir).HasHEAD {
		t.Error("packed ref not found")
	}
	must(os.WriteFile(filepath.Join(g, "HEAD"), []byte("ref: refs/heads/../../../etc/passwd\n"), 0o644))
	if readCheckout(dir).HasHEAD {
		t.Error("ref with .. accepted")
	}
}

func isPersonNeeded(err error) bool {
	var pn *setup.PersonNeeded
	return errors.As(err, &pn)
}
