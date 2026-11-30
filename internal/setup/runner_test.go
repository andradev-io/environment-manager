package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
)

// ---- Invariant: attended Run only after a person's yes ----

func TestAttendedRunsOnlyAfterAPersonsYes(t *testing.T) {
	cases := []struct {
		input string
		runs  int
	}{
		{"y\n", 1},
		{"yes\n", 1},
		{"\n", 0},
		{"n\n", 0},
		{"yess\n", 0},
		{"", 0}, // end of input
	}
	for _, c := range cases {
		// Unattended: true must not matter in an attended run: a person answers.
		op := simpleOp(true)
		tr := newTestRun(t, todo(IDDotfiles, op))
		tr.input(c.input)
		tr.stdinW.Close()
		tr.run()
		if op.runCount() != c.runs {
			t.Errorf("input %q: Run called %d times, want %d", c.input, op.runCount(), c.runs)
		}
	}
}

func TestAttendedScriptedNoOrErrorNeverRuns(t *testing.T) {
	for _, answer := range []any{false, ErrQuit, ErrSkip, &PersonNeeded{Reason: "x"}, errors.New("broken")} {
		op := simpleOp(true)
		tr := newTestRun(t, todo(IDDotfiles, op))
		tr.opts.Asker = &scriptAsker{confirms: []any{answer}}
		tr.run()
		if op.runCount() != 0 {
			t.Errorf("answer %v: Run was called", answer)
		}
	}
}

func TestAttendedRunGetsTerminalIO(t *testing.T) {
	op := simpleOp(false)
	tr := newTestRun(t, todo(IDDotfiles, op))
	tr.opts.Asker = &scriptAsker{confirms: []any{true}}
	_, code := tr.run()
	if code != 0 || op.runCount() != 1 {
		t.Fatalf("code %d runs %d", code, op.runCount())
	}
	if op.term.In != tr.stdinR || op.term.Unattended || op.term.Out != tr.stderr || op.term.Err != tr.stderr || op.term.Hold == nil {
		t.Fatalf("IO = %+v", op.term)
	}
}

// ---- Invariant: --plan never calls Run and writes nothing ----

func TestPlanNeverRunsAndWritesNothing(t *testing.T) {
	op := simpleOp(true)
	op.panic = true
	other := &fakeOp{acts: []Action{{Summary: "elevated thing", Elevated: true, Runs: []string{"sudo", "apt"}}}, q: Question{Text: "Install?"}, panic: true}
	tr := newTestRun(t, todo(IDDotfiles, op), todo(IDLink, other), &fakeStep{id: IDHook, status: Status{State: StateDone}})
	tr.env.PlanOnly = true
	tr.env.Unattended = true // --plan wins
	tr.opts.Terminal = false
	tr.opts.In = nil
	if err := os.MkdirAll(tr.emHome, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(tr.home, ".bashrc"), []byte("x"), 0o600)
	beforeHome, beforeEM := snapshot(t, tr.home), snapshot(t, tr.emHome)
	time.Sleep(10 * time.Millisecond)
	rep, code := tr.run()
	if code != 0 {
		t.Fatalf("code %d\n%s", code, tr.stderr.String())
	}
	if snapshot(t, tr.home) != beforeHome || snapshot(t, tr.emHome) != beforeEM {
		t.Fatal("--plan changed the home or ENVMGR_HOME")
	}
	if _, err := os.Stat(filepath.Join(tr.emHome, LockFile)); !os.IsNotExist(err) {
		t.Fatal("--plan took the setup lock")
	}
	out := tr.stdout.String()
	for _, want := range []string{"write a file", "Will run: envmgr x", "Would ask: Continue?", "Runs:     sudo apt", "Plan (nothing was changed)", "to do", "dotfiles, link", "already done    hook"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(tr.stderr.String(), "write a file") {
		t.Fatal("the plan report went to stderr")
	}
	if !rep.Plan || entry(t, rep, IDDotfiles).Ran {
		t.Fatal("plan entry ran")
	}
}

func TestPlanPrepareGetsFlagAnswersOnly(t *testing.T) {
	var got string
	var confirmErr, secretErr error
	s := &fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, prepare: func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
		v, err := ask.Input(ctx, Question{ID: "dotfiles.source"}, "", nil)
		if err != nil {
			return nil, err
		}
		got = v
		_, confirmErr = ask.Confirm(ctx, Question{ID: "dotfiles.replace", Unattended: true})
		_, secretErr = ask.Secret(ctx, Question{ID: "config.key"})
		return nil, &PersonNeeded{Reason: "manual"}
	}}
	tr := newTestRun(t, s)
	tr.env.PlanOnly = true
	tr.env.Inputs.Answers = map[string]string{"dotfiles.source": "file:///repo"}
	tr.opts.Terminal = false
	_, code := tr.run()
	var pn *PersonNeeded
	if got != "file:///repo" || !errors.As(confirmErr, &pn) || !errors.As(secretErr, &pn) {
		t.Fatalf("got %q confirm %v secret %v", got, confirmErr, secretErr)
	}
	if code != 0 {
		t.Fatalf("--plan with needs-a-person entries exits %d, want 0", code)
	}
}

func TestPlanDetectionFailureExits1(t *testing.T) {
	s := &fakeStep{id: IDDotfiles, detect: func(context.Context, *Env) (Status, error) { return Status{}, errors.New("cannot read dotfiles.json") }}
	tr := newTestRun(t, s)
	tr.env.PlanOnly = true
	if _, code := tr.run(); code != 1 {
		t.Fatalf("code %d", code)
	}
}

// ---- Invariant: --yes never answers a question that needs a person ----

func TestYesNeverAnswersAPersonsQuestion(t *testing.T) {
	op := simpleOp(false) // Unattended false: --yes may not answer
	asksInput := &fakeStep{id: IDProfiles, status: Status{State: StateTodo}, prepare: func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
		_, err := ask.Input(ctx, Question{ID: "profiles.name", Text: "Profile name"}, "dev", nil)
		return nil, err
	}}
	asksSecret := &fakeStep{id: IDHook, status: Status{State: StateTodo}, prepare: func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
		_, err := ask.Secret(ctx, Question{ID: "config.key", Text: "API key"})
		return nil, err
	}}
	tr := newTestRun(t, todo(IDDotfiles, op), asksInput, asksSecret)
	tr.env.Unattended = true
	tr.opts.Terminal = false
	tr.opts.In = nil
	rep, code := tr.run()
	if code != exitcode.NeedsPerson {
		t.Fatalf("code %d, want 3\n%s", code, tr.stderr.String())
	}
	if op.runCount() != 0 {
		t.Fatal("--yes answered a confirmation that needs a person")
	}
	for _, id := range []ID{IDDotfiles, IDProfiles, IDHook} {
		if e := entry(t, rep, id); e.Outcome != NeedsPerson {
			t.Errorf("%s: %v (%s)", id, e.Outcome, e.Reason)
		}
	}
}

func TestYesAnswersWhatFlagsAllow(t *testing.T) {
	op := simpleOp(true)
	var chose string
	s := &fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, prepare: func(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error) {
		k, err := ask.Choose(ctx, Question{ID: "dotfiles.mode"}, []Choice{{"1", "clone"}, {"2", "register"}})
		chose = k
		return op, err
	}}
	tr := newTestRun(t, s)
	tr.env.Unattended = true
	tr.env.Inputs.Answers = map[string]string{"dotfiles.mode": "2"}
	tr.opts.Terminal = false
	tr.opts.In = nil
	_, code := tr.run()
	if code != 0 || op.runCount() != 1 || chose != "2" {
		t.Fatalf("code %d runs %d chose %q", code, op.runCount(), chose)
	}
	if op.term.In != nil || !op.term.Unattended {
		t.Fatalf("unattended IO = %+v", op.term)
	}
}

func TestYesSkipsWhatNobodyAsked(t *testing.T) {
	s := &fakeStep{id: IDProfiles, status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, ErrSkip
	}}
	tr := newTestRun(t, s)
	tr.env.Unattended = true
	tr.opts.Terminal = false
	if rep, code := tr.run(); code != 0 || entry(t, rep, IDProfiles).Outcome != Skipped {
		t.Fatalf("code %d", code)
	}
}

// ---- Invariant: a failed step does not stop the others ----

func TestFailedStepDoesNotStopOthers(t *testing.T) {
	failRun := simpleOp(true)
	failRun.run = func(context.Context, IO) Result { return Result{Outcome: Failed, Err: errors.New("git clone failed")} }
	detectFails := &fakeStep{id: IDSecrets, detect: func(context.Context, *Env) (Status, error) { return Status{}, errors.New("unreadable") }}
	prepareFails := &fakeStep{id: IDLink, status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, errors.New("manifest invalid")
	}}
	last := simpleOp(true)
	tr := newTestRun(t, todo(IDDotfiles, failRun), detectFails, prepareFails, todo(IDHook, last))
	tr.opts.Asker = &scriptAsker{confirms: []any{true, true}}
	rep, code := tr.run()
	if code != exitcode.Failed {
		t.Fatalf("code %d", code)
	}
	if last.runCount() != 1 {
		t.Fatal("the last step did not run after failures")
	}
	for _, id := range []ID{IDDotfiles, IDSecrets, IDLink} {
		if entry(t, rep, id).Outcome != Failed {
			t.Errorf("%s: %v", id, entry(t, rep, id).Outcome)
		}
	}
	if !strings.Contains(tr.stderr.String(), "retry: envmgr setup --step dotfiles") {
		t.Fatalf("no retry line:\n%s", tr.stderr.String())
	}
}

func TestDoneWithErrorIsFailed(t *testing.T) {
	op := simpleOp(true)
	op.run = func(context.Context, IO) Result { return Result{Outcome: Done, Err: errors.New("half")} }
	tr := newTestRun(t, todo(IDDotfiles, op))
	tr.opts.Asker = &scriptAsker{confirms: []any{true}}
	if _, code := tr.run(); code != 1 {
		t.Fatalf("code %d", code)
	}
}

// ---- Invariant: elevated actions first, with what really runs ----

func TestElevatedActionsFirstWithRuns(t *testing.T) {
	op := &fakeOp{
		acts: []Action{
			{Summary: "install git", Elevated: true, Command: []string{"envmgr", "packages", "install"}, Runs: []string{"sudo", "apt-get", "install", "-y", "git"}},
			{Summary: "link files", Command: []string{"envmgr", "dotfiles", "link"}, Backups: []string{"~/.vimrc"}},
		},
		q: Question{Text: "Continue?"},
	}
	tr := newTestRun(t, todo(IDDotfiles, op))
	tr.opts.Asker = &scriptAsker{confirms: []any{false}}
	tr.run()
	out := tr.stderr.String()
	i, j := strings.Index(out, "install git"), strings.Index(out, "link files")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("elevated action not first:\n%s", out)
	}
	for _, want := range []string{"install git  [runs as root]", "Runs:     sudo apt-get install -y git", "Will run: envmgr dotfiles link", "Moves aside: ~/.vimrc"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}

	bad := &fakeOp{acts: []Action{{Summary: "normal"}, {Summary: "elevated", Elevated: true}}, q: Question{Text: "Continue?"}}
	tr = newTestRun(t, todo(IDDotfiles, bad))
	tr.opts.Asker = &scriptAsker{confirms: []any{true}}
	rep, code := tr.run()
	if code != 1 || bad.runCount() != 0 || entry(t, rep, IDDotfiles).Outcome != Failed {
		t.Fatalf("an elevated action after a normal one ran: code %d", code)
	}
}

// ---- Invariant: elevated Windows, --yes without --allow-elevated ----

func elevatedWindows(tr *testRun) {
	tr.env.Machine.OS = "windows"
	tr.env.Machine.Privilege.Elevated = true
}

func TestElevatedYesWithoutAllowWritesNothingExits3(t *testing.T) {
	op := simpleOp(true)
	gitUser := programUserStep{&fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, op: op, programs: []string{"git"}}}
	var sawNotAllowed bool
	gitUser.detect = func(_ context.Context, env *Env) (Status, error) {
		sawNotAllowed = env.ProgramsNotAllowed
		return Status{State: StateTodo}, nil
	}
	tr := newTestRun(t, gitUser)
	elevatedWindows(tr)
	tr.env.Unattended = true
	tr.opts.Terminal = false
	tr.opts.In = nil
	before := snapshot(t, tr.home)
	rep, code := tr.run()
	if code != exitcode.NeedsPerson {
		t.Fatalf("code %d", code)
	}
	if op.runCount() != 0 {
		t.Fatal("ran without --allow-elevated")
	}
	if _, err := os.Stat(tr.emHome); !os.IsNotExist(err) {
		t.Fatal("ENVMGR_HOME was written (setup lock) although nothing may change")
	}
	if snapshot(t, tr.home) != before {
		t.Fatal("home changed")
	}
	if !sawNotAllowed {
		t.Fatal("programs found through PATH were allowed to run elevated without a yes")
	}
	if e := entry(t, rep, IDDotfiles); e.Outcome != NeedsPerson || !strings.Contains(e.Reason, "--allow-elevated") {
		t.Fatalf("entry %+v", e)
	}
	if !strings.Contains(tr.stderr.String(), "runs as administrator") {
		t.Fatalf("lines not marked:\n%s", tr.stderr.String())
	}

	// With --allow-elevated it runs, still marked.
	op2 := simpleOp(true)
	tr = newTestRun(t, programUserStep{&fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, op: op2, programs: []string{"git"}}})
	elevatedWindows(tr)
	tr.env.Unattended = true
	tr.env.AllowElevated = true
	tr.opts.Terminal = false
	if _, code := tr.run(); code != 0 || op2.runCount() != 1 || tr.env.ProgramsNotAllowed {
		t.Fatalf("with --allow-elevated: code %d runs %d", code, op2.runCount())
	}
	if !strings.Contains(tr.stderr.String(), "write a file  [runs as administrator]") {
		t.Fatalf("not marked:\n%s", tr.stderr.String())
	}
}

func TestElevatedAttendedAsksProgramsFirstAndMarksConfirmation(t *testing.T) {
	op := simpleOp(true)
	s := programUserStep{&fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, op: op, programs: []string{"gopass", "git", "git"}}}
	tr := newTestRun(t, s)
	elevatedWindows(tr)
	asker := &scriptAsker{confirms: []any{false, true}}
	tr.opts.Asker = asker
	tr.run()
	if len(asker.asked) != 2 || asker.asked[0].ID != "setup.elevated.programs" || !strings.Contains(asker.asked[0].Text, "git, gopass") {
		t.Fatalf("questions %+v", asker.asked)
	}
	if s.detects == 0 || !tr.env.ProgramsNotAllowed {
		t.Fatal("a no to the programs question must set ProgramsNotAllowed before Detect")
	}
	q := asker.asked[1]
	if !strings.HasPrefix(q.Text, "Everything listed runs as administrator") || q.Unattended {
		t.Fatalf("confirmation %+v", q)
	}
}

func TestElevatedPlanAnswersNoToPrograms(t *testing.T) {
	s := programUserStep{&fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, programs: []string{"git"}}}
	tr := newTestRun(t, s)
	elevatedWindows(tr)
	tr.env.PlanOnly = true
	tr.env.AllowElevated = true
	tr.run()
	if !tr.env.ProgramsNotAllowed {
		t.Fatal("--plan let programs run elevated")
	}
}

// ---- Invariant: printed text is escaped ----

func TestStepTextIsEscaped(t *testing.T) {
	esc := "\x1b]0;owned\x07\x1b[2J" + string(rune(0x202e)) + "\r"
	op := &fakeOp{
		acts: []Action{{Summary: "a" + esc, Command: []string{"envmgr", "x" + esc}, Runs: []string{"git", esc}, Backups: []string{esc}}},
		q:    Question{Text: "ok?" + esc},
	}
	s := &fakeStep{id: IDDotfiles, title: "T" + esc, status: Status{State: StateTodo, Summary: "s" + esc,
		Findings: []Finding{{Item: "i" + esc, Detail: "d" + esc, Fix: "f" + esc}}}, op: op}
	failing := &fakeStep{id: IDLink, status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, &PersonNeeded{Reason: "r" + esc, Leftovers: []Leftover{{Text: "l" + esc, Command: "c" + esc}}}
	}}
	check := &fakeStep{id: IDCheck, status: Status{State: StateDone, Findings: []Finding{{Item: "git" + esc, Detail: esc, Fix: esc}}}}
	for _, mode := range []string{"attended", "plan"} {
		tr := newTestRun(t, check, s, failing)
		tr.input("y\n")
		if mode == "plan" {
			tr.env.PlanOnly = true
		}
		tr.run()
		for name, out := range map[string]string{"stdout": tr.stdout.String(), "stderr": tr.stderr.String()} {
			if strings.ContainsAny(out, "\x1b\x07\r"+string(rune(0x202e))) {
				t.Errorf("%s %s holds raw control characters:\n%q", mode, name, out)
			}
		}
	}
}

// ---- Invariant: output destinations ----

func TestNothingOnStdoutOutsidePlan(t *testing.T) {
	for _, unattended := range []bool{false, true} {
		op := simpleOp(true)
		tr := newTestRun(t, &fakeStep{id: IDCheck, status: Status{State: StateDone, Findings: []Finding{{Item: "git", Detail: "ok"}}}}, todo(IDDotfiles, op))
		tr.env.Unattended = unattended
		tr.input("y\n")
		tr.run()
		if tr.stdout.String() != "" {
			t.Fatalf("stdout got %q", tr.stdout.String())
		}
		for _, want := range []string{"Checking this machine", "[1/1] Step dotfiles", "Summary", "done            dotfiles"} {
			if !strings.Contains(tr.stderr.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, tr.stderr.String())
			}
		}
	}
}

// ---- Exit codes (section 2) ----

func TestExitCodeOK(t *testing.T) {
	tr := newTestRun(t,
		&fakeStep{id: IDCheck, status: Status{State: StateDone}},
		todo(IDDotfiles, simpleOp(true)),
		&fakeStep{id: IDSecrets, status: Status{State: StateNotApplicable, Summary: "no references"}},
		&fakeStep{id: IDLink, status: Status{State: StateDone}},
		&fakeStep{id: IDProfiles, status: Status{State: StateTodo}, op: simpleOp(true)},
	)
	tr.opts.Asker = &scriptAsker{confirms: []any{true, false}}
	rep, code := tr.run()
	if code != 0 {
		t.Fatalf("code %d\n%s", code, tr.stderr.String())
	}
	want := map[ID]Outcome{IDCheck: AlreadyDone, IDDotfiles: Done, IDSecrets: NotNeeded, IDLink: AlreadyDone, IDProfiles: Skipped}
	for id, o := range want {
		if got := entry(t, rep, id).Outcome; got != o {
			t.Errorf("%s: %v, want %v", id, got, o)
		}
	}
}

func TestExitCodeNoTerminalRefused(t *testing.T) {
	op := simpleOp(true)
	s := todo(IDDotfiles, op)
	tr := newTestRun(t, s)
	tr.opts.Terminal = false
	start := time.Now()
	_, err := Run(context.Background(), tr.opts)
	if exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), "--plan") || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 2*time.Second || s.detects != 0 || op.runCount() != 0 {
		t.Fatal("did something before refusing")
	}
	if _, statErr := os.Stat(tr.emHome); !os.IsNotExist(statErr) {
		t.Fatal("wrote ENVMGR_HOME before refusing")
	}
}

func TestExitCodeSudoRefused(t *testing.T) {
	s := todo(IDDotfiles, simpleOp(true))
	tr := newTestRun(t, s)
	tr.env.Machine.Privilege.Root = true
	tr.env.Machine.Privilege.SudoUser = "ana"
	tr.env.Unattended = true
	_, err := Run(context.Background(), tr.opts)
	if exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), "sudo") || s.detects != 0 {
		t.Fatalf("err %v", err)
	}
	// Plain root (containers, CI): a note, and the run goes on.
	tr = newTestRun(t, todo(IDDotfiles, simpleOp(true)))
	tr.env.Machine.Privilege.Root = true
	tr.env.Unattended = true
	if _, code := tr.run(); code != 0 || !strings.Contains(tr.stderr.String(), "runs as root") {
		t.Fatalf("plain root: code %d\n%s", code, tr.stderr.String())
	}
}

func TestExitCodeLockBusyRefused(t *testing.T) {
	tr := newTestRun(t, todo(IDDotfiles, simpleOp(true)))
	unlock, err := Lock(tr.emHome)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	tr.env.Unattended = true
	_, err = Run(context.Background(), tr.opts)
	if exitcode.Code(err) != exitcode.Refused || !errors.Is(err, err) || !strings.Contains(err.Error(), "another envmgr setup is running") {
		t.Fatalf("err %v", err)
	}
	// --plan takes no lock, so it still works.
	tr.env.PlanOnly = true
	if _, err := Run(context.Background(), tr.opts); err != nil {
		t.Fatalf("plan under a held lock: %v", err)
	}
}

func TestLockReleasedAfterRun(t *testing.T) {
	tr := newTestRun(t, todo(IDDotfiles, simpleOp(true)))
	tr.env.Unattended = true
	if _, code := tr.run(); code != 0 {
		t.Fatal(code)
	}
	unlock, err := Lock(tr.emHome)
	if err != nil {
		t.Fatalf("lock still held after Run: %v", err)
	}
	unlock()
}

func TestExitCodeNeedsPerson(t *testing.T) {
	blocked := &fakeStep{id: IDLink, status: Status{State: StateBlocked, Summary: "git is missing", Findings: []Finding{{State: StateBlocked, Item: "git", Detail: "not found", Fix: "install git"}}}}
	tr := newTestRun(t, blocked)
	tr.env.Unattended = true
	rep, code := tr.run()
	if code != 3 || blocked.prepares != 0 {
		t.Fatalf("code %d prepares %d", code, blocked.prepares)
	}
	if e := entry(t, rep, IDLink); e.Outcome != NeedsPerson || len(e.Leftovers) != 1 || e.Leftovers[0].Command != "install git" {
		t.Fatalf("entry %+v", e)
	}
	if !strings.Contains(tr.stderr.String(), "by hand") || !strings.Contains(tr.stderr.String(), "install git") {
		t.Fatalf("summary:\n%s", tr.stderr.String())
	}
}

func TestNilOperationStates(t *testing.T) {
	done := &fakeStep{id: IDDotfiles, status: Status{State: StateDone}}
	partial := &fakeStep{id: IDLink, status: Status{State: StatePartial, Summary: "src missing"}}
	unknown := &fakeStep{id: IDHook, status: Status{State: StateUnknown, Summary: "cannot tell"}}
	tr := newTestRun(t, done, partial, unknown)
	tr.env.Unattended = true
	rep, code := tr.run()
	if code != 3 {
		t.Fatalf("code %d", code)
	}
	if entry(t, rep, IDDotfiles).Outcome != AlreadyDone || entry(t, rep, IDLink).Outcome != NeedsPerson || entry(t, rep, IDHook).Outcome != NeedsPerson {
		t.Fatalf("outcomes %+v", rep.Entries)
	}
}

func TestExitCodePrecedence(t *testing.T) {
	failing := simpleOp(true)
	failing.run = func(context.Context, IO) Result { return Result{Outcome: Failed, Err: errors.New("x")} }
	person := &fakeStep{id: IDLink, status: Status{State: StateBlocked}}
	tr := newTestRun(t, todo(IDDotfiles, failing), person)
	tr.env.Unattended = true
	if _, code := tr.run(); code != 1 {
		t.Fatalf("failed + needs a person = %d, want 1", code)
	}
}

// ---- Ctrl-C ----

func TestCtrlCAtPromptExits130AfterReport(t *testing.T) {
	first := simpleOp(true)
	second := simpleOp(true)
	secondStep := todo(IDLink, second)
	tr := newTestRun(t, todo(IDDotfiles, first), secondStep)
	go func() {
		time.Sleep(200 * time.Millisecond) // blocked on the confirmation read
		tr.sigs <- os.Interrupt
	}()
	rep, code := tr.run()
	if code != exitcode.Interrupted {
		t.Fatalf("code %d\n%s", code, tr.stderr.String())
	}
	if first.runCount()+second.runCount() != 0 {
		t.Fatal("something ran after Ctrl-C")
	}
	if secondStep.prepares != 0 {
		t.Fatal("a step was started after Ctrl-C")
	}
	if entry(t, rep, IDLink).Outcome != Interrupted {
		t.Fatal("remaining step not reported as interrupted")
	}
	if len(tr.exitCalls()) != 0 {
		t.Fatal("one signal must not exit at once")
	}
	if !strings.Contains(tr.stderr.String(), "Summary") {
		t.Fatal("no report after Ctrl-C")
	}
	// The line typed after the cancel is not taken by a leftover read.
	tr.input("for someone else\n")
	tr.stdinW.Close()
	buf := make([]byte, 64)
	n, _ := tr.stdinR.Read(buf)
	if string(buf[:n]) != "for someone else\n" {
		t.Fatalf("input after cancel: %q", buf[:n])
	}
}

func TestSecondCtrlCExitsAtOnce(t *testing.T) {
	op := simpleOp(true)
	tr := newTestRun(t, todo(IDDotfiles, op))
	restored := false
	tr.opts.BeforeExit = func() { restored = true }
	exited := make(chan int, 1)
	tr.opts.Exit = func(c int) { exited <- c }
	done := make(chan struct{})
	go func() { tr.run(); close(done) }()
	time.Sleep(150 * time.Millisecond)
	tr.sigs <- os.Interrupt
	tr.sigs <- os.Interrupt
	select {
	case c := <-exited:
		if c != 130 || !restored {
			t.Fatalf("exit %d restored %v", c, restored)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Ctrl-C did not exit")
	}
	<-done
}

func TestHeldOperationIsNotInterruptedBySignals(t *testing.T) {
	inRun := make(chan struct{})
	proceed := make(chan struct{})
	finished := false
	op := simpleOp(true)
	op.run = func(ctx context.Context, term IO) Result {
		release := term.Hold("the gopass installer")
		defer release()
		close(inRun)
		<-proceed // a fake installer that is never killed
		finished = true
		if ctx.Err() == nil {
			return Result{Outcome: Failed, Err: errors.New("ctx should be cancelled by the first signal")}
		}
		return Result{Outcome: Done}
	}
	later := simpleOp(true)
	laterStep := todo(IDLink, later)
	tr := newTestRun(t, todo(IDDotfiles, op), laterStep)
	tr.env.Unattended = true
	tr.opts.Terminal = false
	go func() {
		<-inRun
		tr.sigs <- os.Interrupt
		tr.sigs <- os.Interrupt
		time.Sleep(200 * time.Millisecond)
		close(proceed)
	}()
	rep, code := tr.run()
	if !finished || entry(t, rep, IDDotfiles).Outcome != Done {
		t.Fatal("the held operation did not run to its end")
	}
	if len(tr.exitCalls()) != 0 {
		t.Fatalf("exited while held: %v", tr.exitCalls())
	}
	if later.runCount() != 0 || laterStep.prepares != 0 {
		t.Fatal("a step started after Ctrl-C")
	}
	if code != 130 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(tr.stderr.String(), "Waiting for the gopass installer") {
		t.Fatalf("no waiting message:\n%s", tr.stderr.String())
	}
}

func TestInterruptedOutcomeFromRunGives130(t *testing.T) {
	op := simpleOp(true)
	op.run = func(context.Context, IO) Result { return Result{Outcome: Interrupted} }
	failing := simpleOp(true)
	failing.run = func(context.Context, IO) Result { return Result{Outcome: Failed, Err: errors.New("x")} }
	tr := newTestRun(t, todo(IDDotfiles, failing), todo(IDLink, op))
	tr.env.Unattended = true
	if _, code := tr.run(); code != 130 {
		t.Fatalf("interrupted + failed = %d, want 130", code)
	}
}

// ---- Quit and end of input ----

func TestQuitStopsTheRun(t *testing.T) {
	first := simpleOp(true)
	second := simpleOp(true)
	third := todo(IDHook, simpleOp(true))
	tr := newTestRun(t, todo(IDDotfiles, first), todo(IDLink, second), third)
	tr.opts.Asker = &scriptAsker{confirms: []any{true, ErrQuit}}
	rep, code := tr.run()
	if code != 0 || first.runCount() != 1 || second.runCount() != 0 || third.prepares != 0 {
		t.Fatalf("code %d", code)
	}
	if !rep.Quit || entry(t, rep, IDLink).Outcome != Skipped || entry(t, rep, IDHook).Outcome != Skipped {
		t.Fatalf("%+v", rep.Entries)
	}
}

func TestEndOfInputQuits(t *testing.T) {
	op := simpleOp(true)
	third := todo(IDHook, simpleOp(true))
	tr := newTestRun(t, todo(IDDotfiles, op), third)
	tr.stdinW.Close()
	rep, code := tr.run()
	if code != 0 || op.runCount() != 0 || !rep.Quit || third.prepares != 0 {
		t.Fatalf("code %d quit %v", code, rep.Quit)
	}
}

func TestQuitCodeComesFromWhatRan(t *testing.T) {
	failing := simpleOp(true)
	failing.run = func(context.Context, IO) Result { return Result{Outcome: Failed, Err: errors.New("x")} }
	tr := newTestRun(t, todo(IDDotfiles, failing), todo(IDLink, simpleOp(true)))
	tr.opts.Asker = &scriptAsker{confirms: []any{true, ErrQuit}}
	if _, code := tr.run(); code != 1 {
		t.Fatalf("code %d", code)
	}
}

// ---- Runner order and contract details ----

func TestDetectAgainBeforeEachStepAndRestartsPassed(t *testing.T) {
	op := simpleOp(true)
	op.run = func(context.Context, IO) Result {
		return Result{Outcome: Done, Restarts: []Restart{{Kind: RestartShell, Reason: "hook added to ~/.bashrc"}}}
	}
	var seen []Restart
	second := &fakeStep{id: IDHook, status: Status{State: StateTodo}, prepare: func(_ context.Context, env *Env, _ Status, _ Asker) (Operation, error) {
		seen = append([]Restart(nil), env.Restarts...)
		return nil, ErrSkip
	}}
	first := todo(IDDotfiles, op)
	tr := newTestRun(t, first, second)
	tr.env.Unattended = true
	rep, _ := tr.run()
	if first.detects != 2 || second.detects != 2 {
		t.Fatalf("detects %d %d, want 2 each (overview + before the step)", first.detects, second.detects)
	}
	if len(seen) != 1 || seen[0].Reason != "hook added to ~/.bashrc" {
		t.Fatalf("restarts seen by the next step: %+v", seen)
	}
	if len(rep.Restarts) != 1 || !strings.Contains(tr.stderr.String(), "new shell needed: hook added to ~/.bashrc") {
		t.Fatalf("summary:\n%s", tr.stderr.String())
	}
}

func TestTableAndCheckHeader(t *testing.T) {
	check := &fakeStep{id: IDCheck, status: Status{State: StateDone, Findings: []Finding{{Item: "git", Detail: "2.45 ok"}}}}
	tr := newTestRun(t, check, &fakeStep{id: IDDotfiles, status: Status{State: StateTodo, Summary: "no repository registered"}, op: simpleOp(true)},
		&fakeStep{id: IDSecrets, status: Status{State: StateNotApplicable, Summary: "no profile has secret references"}})
	tr.env.PlanOnly = true
	tr.run()
	out := tr.stdout.String()
	for _, want := range []string{"Checking this machine (nothing is changed)", "  git        2.45 ok", "  dotfiles   to do       no repository registered", "  secrets    not needed  no profile has secret references"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if check.detects != 1 {
		t.Fatalf("check detected %d times", check.detects)
	}
}

func TestCheckAdviceIsListedWithoutChangingTheCode(t *testing.T) {
	check := &fakeStep{id: IDCheck, status: Status{State: StateDone, Findings: []Finding{
		{State: StatePartial, Item: "policy", Detail: "Windows PowerShell policy blocks profile scripts", Fix: "Set-ExecutionPolicy -Scope CurrentUser RemoteSigned"},
		{State: StateDone, Item: "git", Detail: "ok", Fix: "never shown as by hand"},
	}}}
	tr := newTestRun(t, check)
	tr.env.Unattended = true
	if _, code := tr.run(); code != 0 {
		t.Fatalf("code %d", code)
	}
	out := tr.stderr.String()
	if !strings.Contains(out, "by hand         policy: Windows PowerShell policy blocks profile scripts") || !strings.Contains(out, "Set-ExecutionPolicy -Scope CurrentUser RemoteSigned") {
		t.Fatalf("summary:\n%s", out)
	}
	if strings.Count(out, "never shown as by hand") != 1 { // only in the check header
		t.Fatalf("a done finding was listed as by hand:\n%s", out)
	}
}
