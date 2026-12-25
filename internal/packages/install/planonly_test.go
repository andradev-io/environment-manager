package install

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Phase F (admin panel, remote package requests): with Options.PlanOnly the
// engine wraps the runner it resolved in queryOnlyRunner, so a plan asks its
// questions and can start no installer, whatever runner it was given. These
// tests pin that wrap; the rest of the engine is unchanged (its own tests).

// sudoSpec is a program the engine would start for an install (sudo -v).
var sudoSpec = proc.Spec{Path: "/usr/bin/sudo", Args: []string{"-v"}, Env: []string{}, Dir: "/"}

// With PlanOnly and a recording runner, the queries reach the runner, and the
// runner the engine resolved refuses Attach with its query-only error: the
// recording runner records no Attach.
func TestPlanOnlyRunnerRefusesAttach(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq"), Options{PlanOnly: true})
	if len(p.Steps()) == 0 {
		t.Fatal("control: the plan has no step, so a refused Attach would mean nothing")
	}
	if len(w.m.queries) == 0 {
		t.Fatal("the plan asked the recording runner nothing: the queries do not pass through")
	}
	qr, ok := p.h.runner.(queryOnlyRunner)
	if !ok {
		t.Fatalf("the plan-only runner is %T, not the query-only wrap", p.h.runner)
	}
	if qr.queries != proc.Runner(w.m) {
		t.Fatalf("the wrap asks %T, not the runner the engine resolved (the recording one)", qr.queries)
	}
	code, err := p.h.runner.Attach(sudoSpec)
	if code != -1 || !errors.Is(err, errQueryOnly) || !errors.Is(err, proc.ErrInvalidSpec) {
		t.Fatalf("Attach under PlanOnly: %d (query-only refusal %v); want -1 and the query-only refusal", code, errors.Is(err, errQueryOnly))
	}
	if n := w.m.attachCount(); n != 0 {
		t.Fatalf("the recording runner was asked to start %d programs", n)
	}
	// Queries still pass through the wrap unchanged.
	before := len(w.m.queries)
	res, err := p.h.runner.Query(context.Background(), proc.Spec{Path: "/usr/bin/apt-cache", Args: []string{"pkgnames", "--", "jq"}, Env: []string{}, Dir: "/tmp/q"}, time.Second)
	if err != nil || res.ExitCode != 0 || string(res.Stdout) != "jq\n" {
		t.Fatalf("a query through the wrap: exit %d, error %v, %d bytes of output", res.ExitCode, err != nil, len(res.Stdout))
	}
	if len(w.m.queries) != before+1 {
		t.Fatalf("the query did not reach the recording runner (%d queries, want %d)", len(w.m.queries), before+1)
	}
}

// Even if later engine code ran a plan-only Prepared (its "runs nothing"
// switched off and an install lock given), no installer could start: every
// Attach is refused, nothing is installed, and the report is not a success.
func TestPlanOnlyPreparedStartsNoInstallerEvenWhenForcedToRun(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq", "ripgrep"), Options{PlanOnly: true})
	want := []string{
		"/usr/bin/sudo -v",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- jq",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- ripgrep",
		"/usr/bin/sudo -k",
	}
	if got := argvs(p); !slices.Equal(got, want) {
		t.Fatalf("the plan-only Prepare made %d steps, not the %d of an attended apt install of two packages", len(got), len(want))
	}
	lock, err := takeLock(w.home)
	if err != nil {
		t.Fatalf("control: the install lock could not be taken (locked %v)", errors.Is(err, ErrLocked))
	}
	p.mu.Lock()
	p.noRun, p.lock = "", lock
	p.mu.Unlock()

	rep := w.run(p)
	if got := attached(w.m); len(got) != 0 {
		t.Fatalf("a plan-only Prepared started %d programs", len(got))
	}
	for _, n := range []string{"jq", "ripgrep"} {
		if it := itemOf(t, rep.Items, n); it.Outcome == Installed {
			t.Errorf("%s reported installed", n)
		}
		if w.m.installed[key("apt", n)] {
			t.Errorf("%s was installed", n)
		}
	}
	if rep.ExitCode() == exitcode.OK {
		t.Errorf("exit %d: a run that started nothing reported success", rep.ExitCode())
	}
}

// The wrap changes nothing but Attach: with identical fakes, a plan-only
// Prepare asks the same questions in the same order, decides the same items
// and gives the same steps and plan id as an attended one.
func TestPlanOnlyAsksTheSameQueriesAndGivesTheSamePlan(t *testing.T) {
	setup := func() *world {
		w := debianWorld(t)
		w.m.installed[key("apt", "git")] = true
		w.bins["/usr/bin/fd"] = true
		return w
	}
	req := names("jq", "git", "fd", "gnupg")
	attendedWorld, planWorld := setup(), setup()
	attended := attendedWorld.prepare(req, Options{})
	plan := planWorld.prepare(req, Options{PlanOnly: true})

	if attended.ID() != plan.ID() {
		t.Errorf("plan id %s under PlanOnly, %s attended", plan.ID(), attended.ID())
	}
	if a, b := argvs(attended), argvs(plan); !slices.Equal(a, b) {
		t.Errorf("the steps differ (%d attended, %d plan-only)", len(a), len(b))
	}
	if a, b := attendedWorld.m.eventLog(), planWorld.m.eventLog(); a != b || a == "" {
		t.Errorf("the questions differ, or none were asked (%d and %d bytes of events)", len(a), len(b))
	}
	if a, b := attended.Items(), plan.Items(); !slices.EqualFunc(a, b, func(x, y Item) bool { return x == y }) {
		t.Errorf("the decided items differ (%d attended, %d plan-only)", len(a), len(b))
	}
	if planWorld.m.attachCount() != 0 || attendedWorld.m.attachCount() != 0 {
		t.Error("preparing started a program")
	}
}

// Without PlanOnly nothing changes: the engine keeps the runner it was given
// (no wrap), and a confirmed run reaches it.
func TestWithoutPlanOnlyTheRunnerIsNotWrapped(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq"), Options{})
	if p.h.runner != proc.Runner(w.m) {
		t.Fatalf("an attended Prepare runs through %T, not the runner it was given", p.h.runner)
	}
	rep := w.run(p)
	if w.m.attachCount() == 0 || itemOf(t, rep.Items, "jq").Outcome != Installed {
		t.Fatalf("control: the attended run installed nothing (%d programs started)", w.m.attachCount())
	}
}

// The zero Host in a test binary with PlanOnly: the engine's refuseRunner
// answers every query (errNoRunner) and the wrap refuses Attach, so a plan
// that reaches the real engine without a fake starts nothing, and every
// item it could not check comes back failed.
func TestPlanOnlyZeroHostRefusesEverything(t *testing.T) {
	tmp := t.TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(v, tmp) // the default working folders of the zero Host go here
	}
	w := newWorld(t, debian, []platform.ManagerInfo{aptInfo})
	p, err := (&Host{}).Prepare(context.Background(), w.svc, names("jq", "ripgrep"), Options{PlanOnly: true})
	if err != nil {
		t.Fatalf("the plan-only Prepare of the zero Host failed (refused %v, locked %v)", errors.Is(err, ErrRefused), errors.Is(err, ErrLocked))
	}
	defer p.Close()
	qr, ok := p.h.runner.(queryOnlyRunner)
	if !ok {
		t.Fatalf("the plan-only runner is %T", p.h.runner)
	}
	if _, ok := qr.queries.(refuseRunner); !ok {
		t.Fatalf("the zero Host in a test binary resolved %T, not refuseRunner", qr.queries)
	}
	if _, err := p.h.runner.Query(context.Background(), proc.Spec{Path: "/usr/bin/dpkg-query", Env: []string{}, Dir: "/"}, time.Second); !errors.Is(err, errNoRunner) {
		t.Fatal("a query was not refused with errNoRunner")
	}
	if _, err := p.h.runner.Attach(sudoSpec); !errors.Is(err, errQueryOnly) {
		t.Fatal("Attach was not refused with the query-only error")
	}
	if len(p.Steps()) != 0 {
		t.Errorf("%d steps: nothing could be checked, so nothing can be planned to run", len(p.Steps()))
	}
	for _, n := range []string{"jq", "ripgrep"} {
		if it := itemOf(t, p.Items(), n); it.Outcome != Failed {
			t.Errorf("%s: outcome %v, want failed", n, it.Outcome)
		}
	}
	if len(w.m.queries) != 0 || w.m.attachCount() != 0 {
		t.Error("the fake machine was asked although the Host gave no runner")
	}
}
