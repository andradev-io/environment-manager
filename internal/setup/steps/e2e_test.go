package steps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
)

func yesAnswers(source, mode string) map[string]string {
	return map[string]string{AnswerDotfilesSource: source, AnswerLinkMode: mode, AnswerHookShells: "bash"}
}

// The unattended happy path in a temp home, then the idempotence contract: a
// second identical run changes nothing and reports every step done.
func TestUnattendedHappyPathAndSecondRunChangesNothing(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	mode := f.linkModeHere()
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(filepath.Join(f.home, "dotfiles"))
	r := f.run(yesRun, yesAnswers(src, mode), "")
	if r.code != 0 {
		t.Fatalf("exit %d\nstderr:\n%s", r.code, r.stderr)
	}
	r.outcome(t, setup.IDCheck, setup.AlreadyDone)
	r.outcome(t, setup.IDDotfiles, setup.Done)
	r.outcome(t, setup.IDSecrets, setup.NotNeeded)
	r.outcome(t, setup.IDLink, setup.Done)
	r.outcome(t, setup.IDProfiles, setup.Skipped)
	r.outcome(t, setup.IDHook, setup.Done)
	if r.stdout != "" {
		t.Errorf("a real run wrote to stdout:\n%s", r.stdout)
	}
	dest := filepath.Join(f.home, "dotfiles")
	if _, err := dotfiles.LoadManifest(dest); err != nil {
		t.Fatalf("not cloned: %v", err)
	}
	if got := readFile(t, filepath.Join(f.home, ".gitconfig")); !strings.Contains(got, "name = t") {
		t.Errorf(".gitconfig = %q", got)
	}
	if !strings.Contains(readFile(t, filepath.Join(f.home, ".bashrc")), hook.BeginMarker) {
		t.Error("no hook block in .bashrc")
	}
	if !strings.Contains(r.stderr, "new shell needed") {
		t.Errorf("no restart note:\n%s", r.stderr)
	}

	before := snapshot(t, f.home, f.em)
	r2 := f.run(yesRun, yesAnswers(src, mode), "")
	if r2.code != 0 {
		t.Fatalf("second run exit %d\n%s", r2.code, r2.stderr)
	}
	for _, id := range []setup.ID{setup.IDDotfiles, setup.IDLink, setup.IDHook} {
		r2.outcome(t, id, setup.AlreadyDone)
	}
	if after := snapshot(t, f.home, f.em); after != before {
		t.Errorf("the second run changed files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if strings.Contains(r2.stderr, "new shell needed") {
		t.Error("a run that changed nothing asks for a new shell")
	}

	// Contract per step: Detect says done (or nothing to do), Prepare returns
	// no operation and writes nothing.
	env := f.newEnv(yesAnswers(src, mode))
	env.Unattended = true
	snap := snapshot(t, f.home, f.em)
	for _, s := range newSteps(f.d) {
		st, err := s.Detect(context.Background(), env)
		if err != nil {
			t.Fatalf("%s: %v", s.ID(), err)
		}
		switch s.ID() {
		case setup.IDSecrets:
			wantState(t, st, setup.StateNotApplicable)
			continue
		case setup.IDProfiles:
			wantState(t, st, setup.StateTodo)
			continue
		}
		wantState(t, st, setup.StateDone)
		op, err := s.Prepare(context.Background(), env, st, setup.NewFlagAsker(env.Inputs.Answers, false))
		if op != nil || err != nil {
			t.Errorf("%s: Prepare after done = %v, %v", s.ID(), op, err)
		}
	}
	if snapshot(t, f.home, f.em) != snap {
		t.Error("Detect or Prepare wrote something")
	}
}

// --plan writes nothing in the home or ENVMGR_HOME and exits 0.
func TestPlanWritesNothing(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	f.write(".bashrc", "alias ll='ls -l'\n")
	before := snapshot(t, f.home, f.em)
	for _, mode := range []runMode{planRun, planYesRun} {
		r := f.run(mode, yesAnswers(src, f.linkModeHere()), "")
		if r.code != 0 {
			t.Errorf("plan exit %d\n%s\n%s", r.code, r.stdout, r.stderr)
		}
		if !strings.Contains(r.stdout, "Plan (nothing was changed)") || !strings.Contains(r.stdout, "envmgr dotfiles clone") {
			t.Errorf("plan report:\n%s", r.stdout)
		}
		for _, e := range r.rep.Entries {
			if e.Ran {
				t.Errorf("%s ran under --plan", e.ID)
			}
		}
	}
	if after := snapshot(t, f.home, f.em); after != before {
		t.Errorf("--plan changed files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// An attended run on a piped "terminal": every answer typed, nothing guessed.
func TestAttendedPipedHappyPath(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	input := strings.Join([]string{
		"1", // dotfiles: clone a repository (the menu is numbered from 1)
		src, // repository URL
		"",  // folder: the default ~/dotfiles
		"y", // clone and register it?
		"y", // link them?
		"d", // profiles: done (add none)
		"1", // hook: bash (the only shell found)
		"y", // add the hook?
		"",
	}, "\n")
	if !canSymlink(t) {
		// Symlinks are refused here: the link step asks for the mode first.
		input = strings.Replace(input, "y\ny\nd\n", "y\n1\ny\nd\n", 1)
	}
	r := f.run(attendedRun, nil, input)
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
	r.outcome(t, setup.IDDotfiles, setup.Done)
	r.outcome(t, setup.IDLink, setup.Done)
	r.outcome(t, setup.IDHook, setup.Done)
	r.outcome(t, setup.IDProfiles, setup.Skipped)
	if !strings.Contains(r.stderr, "Will run: envmgr dotfiles clone") {
		t.Errorf("no equivalent command in the preview:\n%s", r.stderr)
	}
	// Second attended run: only the profiles menu is asked again (there is
	// still no profile, and nothing is remembered); nothing changes.
	before := snapshot(t, f.home, f.em)
	r2 := f.run(attendedRun, nil, "d\n")
	if r2.code != 0 || r2.rep.Quit {
		t.Fatalf("second run exit %d quit %v\n%s", r2.code, r2.rep.Quit, r2.stderr)
	}
	if snapshot(t, f.home, f.em) != before {
		t.Error("second attended run changed files")
	}
}

// --yes without --dotfiles, --link or --hook changes nothing and exits 0.
func TestYesWithoutFlagsDoesNothing(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	before := snapshot(t, f.home, f.em)
	r := f.run(yesRun, nil, "")
	if r.code != 0 {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
	r.outcome(t, setup.IDDotfiles, setup.AlreadyDone)
	r.outcome(t, setup.IDLink, setup.Skipped)
	r.outcome(t, setup.IDHook, setup.Skipped)
	after := snapshot(t, f.home, f.em)
	// The setup lock file is the only new file.
	if after == before {
		return
	}
	for _, line := range strings.Split(after, "\n") {
		if !strings.Contains(before, line) && !strings.Contains(line, setup.LockFile) && !strings.HasPrefix(line, f.em+" ") {
			t.Errorf("--yes without flags wrote %s", line)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err == nil {
		t.Error("linked without --link")
	}
}

// A link conflict under --yes --link: the missing entry is linked, the
// conflict is left untouched and the run exits 3.
func TestYesLinkLeavesConflictsToAPerson(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo)
	mine := f.write(".vimrc", "my own vimrc\n")
	r := f.run(yesRun, map[string]string{AnswerLinkMode: f.linkModeHere()}, "")
	if r.code != 3 {
		t.Fatalf("exit %d, want 3\n%s", r.code, r.stderr)
	}
	r.outcome(t, setup.IDLink, setup.NeedsPerson)
	if got := readFile(t, mine); got != "my own vimrc\n" {
		t.Errorf("conflict changed: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err != nil {
		t.Errorf("missing entry not linked: %v", err)
	}
	if baks, _ := filepath.Glob(filepath.Join(f.home, ".vimrc.envmgr-bak-*")); len(baks) > 0 {
		t.Errorf("--yes made a backup: %v", baks)
	}
	if !strings.Contains(r.stderr, ".vimrc") {
		t.Errorf("the conflict is not listed:\n%s", r.stderr)
	}
}

// Elevated Windows process, --yes without --allow-elevated: no PATH program
// runs (git, gopass), nothing is written, exit 3.
func TestElevatedYesWithoutAllowRunsNothingWritesNothing(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	f.env.Machine = platform.Machine{OS: "windows", Arch: "amd64", Privilege: platform.Privilege{Elevated: true}}
	before := snapshot(t, f.home, f.em)
	r := f.run(yesRun, yesAnswers(src, LinkModeCopy), "")
	if r.code != 3 {
		t.Fatalf("exit %d, want 3\n%s", r.code, r.stderr)
	}
	if n := f.queryCount(); n != 0 {
		t.Errorf("%d programs ran: %v", n, f.queries)
	}
	if p, v := f.gopass.counts(); p+v != 0 {
		t.Errorf("gopass ran %d+%d times", p, v)
	}
	r.outcome(t, setup.IDDotfiles, setup.NeedsPerson)
	if after := snapshot(t, f.home, f.em); after != before {
		// only the lock is allowed? No: blocked elevated runs take no lock either.
		t.Errorf("files changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// The Programs lists that the runner asks about in an elevated process.
func TestProgramUsers(t *testing.T) {
	f := newFixture(t)
	got := map[setup.ID][]string{}
	for _, s := range newSteps(f.d) {
		if pu, ok := s.(setup.ProgramUser); ok {
			got[s.ID()] = pu.Programs()
		}
	}
	for id, want := range map[setup.ID]string{setup.IDCheck: "git", setup.IDDotfiles: "git", setup.IDSecrets: "gopass", setup.IDProfiles: "gopass"} {
		if len(got[id]) != 1 || got[id][0] != want {
			t.Errorf("%s Programs = %v, want [%s]", id, got[id], want)
		}
	}
	// The hook step reads the execution policy with powershell.exe only on
	// Windows (systemDir set); elsewhere it declares nothing.
	for _, id := range []setup.ID{setup.IDLink, setup.IDHook} {
		if len(got[id]) != 0 {
			t.Errorf("%s declares programs %v but runs none here", id, got[id])
		}
	}
}

// The registry accepts the steps and orders them as the plan says.
func TestRegistryOrder(t *testing.T) {
	reg, err := setup.NewRegistry(New(Options{})...)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range reg.Steps() {
		ids = append(ids, string(s.ID()))
	}
	if got := strings.Join(ids, ","); got != "check,dotfiles,secrets,link,profiles,hook" {
		t.Errorf("order %s", got)
	}
}
