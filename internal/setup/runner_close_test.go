package setup

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// closingOp is a fakeOp that counts Close calls (the Packages step holds the
// install lock between Prepare and Run).
type closingOp struct {
	*fakeOp
	mu     sync.Mutex
	closes int
	// closedBeforeRun: Close was called before Run (it must come after).
	closedBeforeRun bool
}

func (o *closingOp) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closes++
	return nil
}

func (o *closingOp) Run(ctx context.Context, term IO) Result {
	o.mu.Lock()
	o.closedBeforeRun = o.closes > 0
	o.mu.Unlock()
	return o.fakeOp.Run(ctx, term)
}

func (o *closingOp) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.closes
}

// The runner closes an operation that implements Closer exactly once,
// whether Run was called or not, and never before Run.
func TestRunnerClosesOperationsOnce(t *testing.T) {
	cases := []struct {
		name    string
		mode    string // attended, yes, plan
		answer  any    // attended confirmation answer
		acts    []Action
		wantRun bool
	}{
		{name: "attended yes", mode: "attended", answer: true, wantRun: true},
		{name: "attended no", mode: "attended", answer: false},
		{name: "attended quit", mode: "attended", answer: ErrQuit},
		{name: "yes not answerable", mode: "yes"},
		{name: "plan", mode: "plan"},
		{name: "refused preview", mode: "attended", answer: true, acts: []Action{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			op := &closingOp{fakeOp: simpleOp(false)}
			if c.acts != nil {
				op.acts = c.acts
			}
			st := todo("dotfiles", nil)
			st.prepare = func(context.Context, *Env, Status, Asker) (Operation, error) { return op, nil }
			tr := newTestRun(t, st)
			switch c.mode {
			case "yes":
				tr.env.Unattended = true
			case "plan":
				tr.env.PlanOnly = true
			default:
				tr.opts.Asker = &scriptAsker{confirms: []any{c.answer}}
			}
			tr.run()
			if got := op.count(); got != 1 {
				t.Errorf("Close called %d times, want 1", got)
			}
			if ran := op.runCount() > 0; ran != c.wantRun {
				t.Errorf("Run called: %v, want %v", ran, c.wantRun)
			}
			if op.closedBeforeRun {
				t.Error("Close was called before Run")
			}
		})
	}
}

// ErrAlreadyDone from Prepare reports the step "already done" (exit 0), with
// a reason when the error carries one.
func TestRunnerErrAlreadyDone(t *testing.T) {
	for _, err := range []error{ErrAlreadyDone, fmt.Errorf("%w: every package is installed", ErrAlreadyDone)} {
		st := todo("dotfiles", nil)
		e := err
		st.prepare = func(context.Context, *Env, Status, Asker) (Operation, error) { return nil, e }
		tr := newTestRun(t, st)
		rep, code := tr.run()
		got := entry(t, rep, "dotfiles")
		if got.Outcome != AlreadyDone || code != 0 {
			t.Errorf("%v: outcome %s code %d", err, got.Outcome, code)
		}
		if errors.Is(err, ErrAlreadyDone) && err != ErrAlreadyDone && got.Reason == "" {
			t.Errorf("%v: the reason was dropped", err)
		}
	}
}
