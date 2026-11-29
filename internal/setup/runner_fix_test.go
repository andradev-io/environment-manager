package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// unattended makes tr a --yes run without a terminal.
func unattended(tr *testRun) *testRun {
	tr.env.Unattended = true
	tr.opts.Terminal = false
	tr.opts.In = nil
	return tr
}

// ---- Finding 1: unknown outcomes, Skipped with an error ----

func TestUnknownOutcomeIsFailedAndListed(t *testing.T) {
	for _, o := range []Outcome{99, -1} {
		op := simpleOp(true)
		op.run = func(context.Context, IO) Result { return Result{Outcome: o} }
		tr := unattended(newTestRun(t, todo(IDDotfiles, op)))
		rep, code := tr.run()
		if code != 1 {
			t.Fatalf("outcome %d: code %d, want 1", o, code)
		}
		if e := entry(t, rep, IDDotfiles); e.Outcome != Failed || !strings.Contains(e.Reason, "unknown outcome") {
			t.Fatalf("outcome %d: entry %+v", o, e)
		}
		if out := tr.stderr.String(); !strings.Contains(out, "failed          dotfiles") || !strings.Contains(out, "retry: envmgr setup --step dotfiles") {
			t.Fatalf("outcome %d: the step vanished from the summary:\n%s", o, out)
		}
	}
	// The report itself never counts an unknown outcome as success.
	if c := (&Report{Entries: []Entry{{ID: IDLink, Outcome: 42}}}).exitCode(); c != 1 {
		t.Fatalf("exitCode of an unknown outcome = %d", c)
	}
}

func TestSkippedWithErrorFromRun(t *testing.T) {
	cases := []struct {
		err     error
		want    Outcome
		code    int
		quit    bool
		laterOK bool // the later step still runs
	}{
		{errors.New("clone failed"), Failed, 1, false, true},
		{fmt.Errorf("wrapped: %w", errors.New("x")), Failed, 1, false, true},
		{ErrSkip, Skipped, 0, false, true},
		{fmt.Errorf("%w: not wanted", ErrSkip), Skipped, 0, false, true},
		{fmt.Errorf("%w (end of input)", ErrQuit), Skipped, 0, true, false},
	}
	for _, c := range cases {
		op := simpleOp(true)
		op.run = func(context.Context, IO) Result { return Result{Outcome: Skipped, Err: c.err} }
		later := simpleOp(true)
		tr := unattended(newTestRun(t, todo(IDDotfiles, op), todo(IDLink, later)))
		rep, code := tr.run()
		if e := entry(t, rep, IDDotfiles); e.Outcome != c.want || code != c.code || rep.Quit != c.quit {
			t.Errorf("err %v: outcome %v code %d quit %v", c.err, e.Outcome, code, rep.Quit)
		}
		if (later.runCount() == 1) != c.laterOK {
			t.Errorf("err %v: later step runs %d", c.err, later.runCount())
		}
	}
}

// ---- Finding 2: a forgotten hold is released when Run returns ----

func TestForgottenHoldIsReleasedWhenRunReturns(t *testing.T) {
	leaky := simpleOp(true)
	leaky.run = func(_ context.Context, term IO) Result {
		term.Hold("a forgetful child") // never released
		return Result{Outcome: Done}
	}
	inRun := make(chan struct{})
	proceed := make(chan struct{})
	second := simpleOp(true)
	second.run = func(context.Context, IO) Result {
		close(inRun)
		<-proceed
		return Result{Outcome: Done}
	}
	tr := unattended(newTestRun(t, todo(IDDotfiles, leaky), todo(IDLink, second)))
	exited := make(chan int, 2)
	tr.opts.Exit = func(c int) { exited <- c }
	got := make(chan int, 1)
	go func() {
		<-inRun
		tr.sigs <- os.Interrupt
		tr.sigs <- os.Interrupt
		select {
		case c := <-exited:
			got <- c
		case <-time.After(3 * time.Second):
			got <- -1
		}
		close(proceed)
	}()
	tr.run()
	if c := <-got; c != 130 {
		t.Fatalf("second Ctrl-C did not exit (%d): a released operation's hold still blocks it\n%s", c, tr.stderr.String())
	}
	if strings.Contains(tr.stderr.String(), "forgetful") {
		t.Fatalf("the finished operation's hold was still reported:\n%s", tr.stderr.String())
	}
}

// ---- Finding 3: a signal during the per-step Detect starts no Prepare ----

func TestSignalDuringRedetectStartsNoPrepare(t *testing.T) {
	var tr *testRun
	op := simpleOp(true)
	op.panic = true
	s := todo(IDDotfiles, op)
	calls := 0
	s.detect = func(ctx context.Context, _ *Env) (Status, error) {
		calls++
		if calls == 2 { // the re-Detect before the step
			tr.sigs <- os.Interrupt
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
		return Status{State: StateTodo, Summary: "to do"}, nil
	}
	tr = unattended(newTestRun(t, s))
	rep, code := tr.run()
	if s.prepares != 0 {
		t.Fatal("Prepare was called with a cancelled context")
	}
	if code != 130 || entry(t, rep, IDDotfiles).Outcome != Interrupted {
		t.Fatalf("code %d outcome %v", code, entry(t, rep, IDDotfiles).Outcome)
	}
}

// ---- Finding 4: empty previews, elevated actions without Runs, typed nil ----

type nilOpStep struct{ *fakeStep }

func (nilOpStep) Prepare(context.Context, *Env, Status, Asker) (Operation, error) {
	var op *fakeOp
	return op, nil
}

func TestBadOperationsAreInternalErrorsInEveryMode(t *testing.T) {
	ops := map[string]func() Step{
		"empty preview": func() Step {
			return todo(IDDotfiles, &fakeOp{q: Question{Text: "Continue?", Unattended: true}, panic: true})
		},
		"empty non-nil preview": func() Step {
			return todo(IDDotfiles, &fakeOp{acts: []Action{}, q: Question{Text: "Continue?", Unattended: true}, panic: true})
		},
		"elevated without Runs": func() Step {
			return todo(IDDotfiles, &fakeOp{acts: []Action{{Summary: "install", Elevated: true, Command: []string{"envmgr", "x"}}},
				q: Question{Text: "Continue?", Unattended: true}, panic: true})
		},
		"typed nil": func() Step {
			return nilOpStep{&fakeStep{id: IDDotfiles, status: Status{State: StateTodo}}}
		},
	}
	for name, mk := range ops {
		for _, mode := range []string{"attended", "yes", "plan"} {
			tr := newTestRun(t, mk())
			asker := &scriptAsker{confirms: []any{true}}
			switch mode {
			case "attended":
				tr.opts.Asker = asker
			case "yes":
				unattended(tr)
			case "plan":
				tr.env.PlanOnly = true
			}
			rep, code := tr.run()
			e := entry(t, rep, IDDotfiles)
			if code != 1 || e.Outcome != Failed || !strings.Contains(e.Reason, "internal error") || e.Ran {
				t.Errorf("%s, %s: code %d entry %+v", name, mode, code, e)
			}
			if len(asker.asked) != 0 {
				t.Errorf("%s, %s: confirmed %+v", name, mode, asker.asked)
			}
			if strings.Contains(tr.stdout.String(), "Would ask") {
				t.Errorf("%s, %s: the plan would ask", name, mode)
			}
		}
	}
}

func TestElevatedWithoutRunsIsFineWhenTheProcessIsElevated(t *testing.T) {
	// envmgr's own write, elevated because the process is (section 7).
	op := &fakeOp{acts: []Action{{Summary: "write a file", Elevated: true, Command: []string{"envmgr", "x"}}},
		q: Question{Text: "Continue?", Unattended: true}}
	tr := unattended(newTestRun(t, todo(IDDotfiles, op)))
	tr.env.Machine.Privilege.Root = true
	if _, code := tr.run(); code != 0 || op.runCount() != 1 {
		t.Fatalf("code %d runs %d\n%s", code, op.runCount(), tr.stderr.String())
	}
}

// ---- Finding 6: the flag asker agrees with the terminal menu ----

func TestFlagAskerMenuAgreesWithTerminal(t *testing.T) {
	c := []Choice{{Key: "bash"}, {Key: "zsh"}, {Key: "fish"}}
	a := NewFlagAsker(map[string]string{"hook.shells": "fish\tbash", "x": "quit"}, false)
	got, err := a.ChooseMany(context.Background(), Question{ID: "hook.shells"}, c)
	if err != nil || strings.Join(got, ",") != "bash,fish" {
		t.Fatalf("tab separator: %v %v", got, err)
	}
	bad := []Choice{{Key: "a"}, {Key: "quit"}}
	if _, err := a.Choose(context.Background(), Question{ID: "x"}, bad); err == nil {
		t.Fatal("flag Choose accepts a menu whose key is a quit word")
	}
	if _, err := a.ChooseMany(context.Background(), Question{ID: "x"}, bad); err == nil {
		t.Fatal("flag ChooseMany accepts a menu whose key is a quit word")
	}
}

// ---- Finding 7: ErrQuit in --plan stops later steps ----

func TestPlanQuitStopsLaterSteps(t *testing.T) {
	quitter := &fakeStep{id: IDDotfiles, status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, ErrQuit
	}}
	later := todo(IDLink, simpleOp(true))
	tr := newTestRun(t, quitter, later)
	tr.env.PlanOnly = true
	rep, code := tr.run()
	if later.prepares != 0 {
		t.Fatal("--plan prepared a step after quit")
	}
	if e := entry(t, rep, IDLink); code != 0 || !rep.Quit || e.Outcome != Skipped || !strings.Contains(e.Reason, "quit") {
		t.Fatalf("code %d quit %v entry %+v", code, rep.Quit, e)
	}
}

// ---- Finding 8: the first-signal message while a hold is active ----

func TestFirstSignalWhileHeldSaysWhatHappens(t *testing.T) {
	inRun := make(chan struct{})
	proceed := make(chan struct{})
	op := simpleOp(true)
	op.run = func(_ context.Context, term IO) Result {
		release := term.Hold("the installer")
		defer release()
		close(inRun)
		<-proceed
		return Result{Outcome: Done}
	}
	tr := unattended(newTestRun(t, todo(IDDotfiles, op)))
	go func() {
		<-inRun
		tr.sigs <- os.Interrupt
		time.Sleep(150 * time.Millisecond)
		close(proceed)
	}()
	tr.run()
	out := tr.stderr.String()
	if strings.Contains(out, "Press Ctrl-C again to stop at once") {
		t.Fatalf("promises a stop the hold prevents:\n%s", out)
	}
	if !strings.Contains(out, "Waiting for the installer to finish") {
		t.Fatalf("does not say what it waits for:\n%s", out)
	}
}

// ---- Hostile step ids are escaped wherever they are printed ----

func TestHostileStepIDIsEscaped(t *testing.T) {
	bad := ID("dotfiles\x1b[2J\r" + string(rune(0x202e)) + " ")
	failing := &fakeStep{id: bad, status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, errors.New("boom")
	}}
	person := &fakeStep{id: bad + "2", status: Status{State: StateTodo}, prepare: func(context.Context, *Env, Status, Asker) (Operation, error) {
		return nil, &PersonNeeded{Reason: "do it"}
	}}
	for _, plan := range []bool{false, true} {
		tr := unattended(newTestRun(t, failing, person))
		tr.env.PlanOnly = plan
		tr.run()
		for name, out := range map[string]string{"stdout": tr.stdout.String(), "stderr": tr.stderr.String()} {
			if strings.ContainsAny(out, "\x1b\r‮ ") {
				t.Errorf("plan %v %s: raw id printed:\n%q", plan, name, out)
			}
		}
	}
}
