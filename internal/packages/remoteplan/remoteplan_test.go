package remoteplan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// ---------------------------------------------------------------------------
// Test group 1: nothing runs without the person at the machine.

// Options, Check and Plan succeed with a runner whose Attach fails the test:
// options and check ask the managers nothing, and the plan only asks.
func TestPlannerStartsNoProgram(t *testing.T) {
	w := debianWorld(t)
	w.writeFile("version: 1\ngroups:\n  base: [jq, ripgrep]\n")
	ctx := context.Background()
	opts, err := w.planner.Options(ctx)
	if err != nil || !opts.File.Found || len(opts.File.Groups) != 1 {
		t.Fatalf("Options: %+v, %s", opts.File, describe(err))
	}
	specs := []pkgrequest.Spec{names("jq", "git"), groups("base")}
	for _, s := range specs {
		if err := w.planner.Check(ctx, s); err != nil {
			t.Fatalf("Check %+v: %s", s, describe(err))
		}
	}
	if n := w.m.queryCount(); n != 0 {
		t.Fatalf("options and check asked the managers %d questions; they plan without the engine", n)
	}
	for _, s := range specs {
		pl := w.plan(s)
		if pl.Steps.Install != 2 || !pl.Steps.SudoValidate {
			t.Fatalf("control: the plan of %+v installs %d packages, so a refused Attach would prove nothing", s, pl.Steps.Install)
		}
	}
	if w.m.queryCount() == 0 {
		t.Fatal("the plans asked the fake managers nothing")
	}
	if n := w.m.attachCount(); n != 0 {
		t.Fatalf("the planner started %d programs", n)
	}
}

// The agent's planner is the zero Planner: in a test binary its zero
// install.Host gets the engine's own runner, which refuses every query, so
// nothing starts, the fake machine is never asked, and every item that
// needed a question comes back failed.
func TestZeroHostRefusesEveryQuery(t *testing.T) {
	if p := New(); p.Service != nil || p.Host != nil || p.prepare != nil {
		t.Fatal("New is not the zero Planner")
	}
	w := debianWorld(t)
	p := &Planner{Service: w.planner.Service}
	pl, err := p.Plan(context.Background(), names("jq", "ripgrep"))
	if err != nil {
		t.Fatalf("Plan: %s", describe(err))
	}
	if !pl.Steps.Empty() {
		t.Fatalf("steps %+v: nothing could be checked, so nothing is planned to run", pl.Steps)
	}
	for _, n := range []string{"jq", "ripgrep"} {
		if it := itemOf(t, pl, n); it.Status != pkgrequest.StatusFailed {
			t.Errorf("%s: %+v, want failed", n, it)
		}
	}
	if state, reason, ok := pl.ZeroStepDecision(); !ok || state != pkgrequest.StateFailed || reason != pkgrequest.ReasonCheckFailed {
		t.Errorf("decision %s %s %v, want failed check_failed", state, reason, ok)
	}
	if n := w.m.queryCount() + w.m.attachCount(); n != 0 {
		t.Fatalf("the fake machine was used %d times, although the planner gave the engine no runner", n)
	}
}

// fakePrepared is a prepared plan the test makes up.
type fakePrepared struct {
	id     string
	review bool
	plan   plan.Plan
	steps  []install.Step
	items  []install.Item
	closed int
}

func (f *fakePrepared) ID() string            { return f.id }
func (f *fakePrepared) NeedsReview() bool     { return f.review }
func (f *fakePrepared) Plan() plan.Plan       { return f.plan }
func (f *fakePrepared) Steps() []install.Step { return f.steps }
func (f *fakePrepared) Items() []install.Item { return f.items }
func (f *fakePrepared) Close() error          { f.closed++; return nil }

const someID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// basePrepared: jq installs with apt through sudo, git was found installed
// by apt, its chosen source (the engine's presence step 1 reason).
func basePrepared() *fakePrepared {
	jq := plan.Entry{Name: "jq", Status: plan.Install, Manager: pkgid.Apt, ID: "jq"}
	git := plan.Entry{Name: "git", Status: plan.Install, Manager: pkgid.Apt, ID: "git"}
	return &fakePrepared{
		id:   someID,
		plan: plan.Plan{Machine: debian, Entries: []plan.Entry{jq, git}},
		steps: []install.Step{
			{Kind: install.StepSudoValidate, Elevated: true, Sudo: true},
			{Kind: install.StepInstall, Entry: jq, Elevated: true, Sudo: true},
			{Kind: install.StepSudoDrop, Sudo: true},
		},
		items: []install.Item{{Name: "git", Outcome: install.Already, Manager: pkgid.Apt, Reason: "installed with apt"}},
	}
}

// describe names an error for a test message without its text, which could
// carry a path if the planner let one through.
func describe(err error) string {
	var r *pkgrequest.Refusal
	switch {
	case err == nil:
		return "no error"
	case errors.As(err, &r):
		return "the refusal " + r.Code
	case errors.Is(err, ErrPlanFailed):
		return "plan_failed"
	case errors.Is(err, ErrInvalidSpec):
		return "the invalid-spec error"
	case errors.Is(err, ErrOptionsFailed):
		return "the options error"
	case errors.Is(err, context.Canceled):
		return "context canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context deadline exceeded"
	}
	return "an error the planner does not answer"
}

// Plan asks the engine for a plan-only Prepare of RequestFor(spec) with the
// planner's Host and Service, and closes what it gets.
func TestPlanUsesPlanOnlyAndRequestFor(t *testing.T) {
	if planOptions() != (install.Options{PlanOnly: true}) {
		t.Fatalf("the planner's engine options are %+v, want only PlanOnly", planOptions())
	}
	w := debianWorld(t)
	for _, s := range []pkgrequest.Spec{names("jq", "git"), groups("base", "work")} {
		fp := basePrepared()
		calls := 0
		w.planner.prepare = func(_ context.Context, h *install.Host, svc *packages.Service, req packages.Request, o install.Options) (preparedPlan, error) {
			calls++
			if o != (install.Options{PlanOnly: true}) {
				t.Errorf("engine options %+v, want only PlanOnly", o)
			}
			if !reflect.DeepEqual(req, RequestFor(s)) {
				t.Errorf("request %+v, want RequestFor's %+v", req, RequestFor(s))
			}
			if h != w.planner.Host || svc != w.planner.Service {
				t.Error("the engine did not get the planner's host and service")
			}
			return fp, nil
		}
		pl, err := w.planner.Plan(context.Background(), s)
		if err != nil {
			t.Fatalf("Plan: %s", describe(err))
		}
		if calls != 1 || fp.closed != 1 {
			t.Errorf("prepared %d times, closed %d times; want once each", calls, fp.closed)
		}
		want := pkgrequest.Plan{PlanID: someID, Items: []pkgrequest.PlanItem{
			{Name: "jq", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "jq", Elevated: true, Sudo: true},
			{Name: "git", Status: pkgrequest.StatusPresent, Manager: "apt", ID: "git"},
		}, Steps: pkgrequest.PlanSteps{Install: 1, SudoValidate: true, SudoDrop: true}}
		if !reflect.DeepEqual(pl, want) {
			t.Errorf("summary\n%+v\nwant\n%+v", pl, want)
		}
	}
}

// What the engine says when it fails stays on the machine: the planner
// answers fixed errors, the context's own errors, and refusals, and closes
// whatever the engine prepared.
func TestPlanErrorsAreFixed(t *testing.T) {
	w := debianWorld(t)
	engineText := "package file " + w.home + ": cannot be read"
	var fp *fakePrepared
	var prepErr error
	calls := 0
	w.planner.prepare = func(ctx context.Context, _ *install.Host, _ *packages.Service, _ packages.Request, _ install.Options) (preparedPlan, error) {
		calls++
		if prepErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, prepErr
		}
		return fp, nil
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel2()

	cases := []struct {
		name    string
		ctx     context.Context
		spec    pkgrequest.Spec
		prep    func() *fakePrepared
		err     error
		is      error
		refusal string
		prepare int
		closed  int
	}{
		{name: "engine error", ctx: context.Background(), spec: names("jq"), err: errors.New(engineText), is: ErrPlanFailed, prepare: 1},
		{name: "cancelled", ctx: cancelled, spec: names("jq"), err: errors.New(engineText), is: context.Canceled, prepare: 1},
		{name: "deadline", ctx: expired, spec: names("jq"), err: errors.New(engineText), is: context.DeadlineExceeded, prepare: 1},
		{name: "empty plan id", ctx: context.Background(), spec: names("jq"),
			prep: func() *fakePrepared { p := basePrepared(); p.id = ""; return p }, is: ErrPlanFailed, prepare: 1, closed: 1},
		{name: "needs review", ctx: context.Background(), spec: groups("base"),
			prep: func() *fakePrepared { p := basePrepared(); p.review = true; return p }, refusal: pkgrequest.CodeNeedsReview, prepare: 1, closed: 1},
		{name: "both lists", ctx: context.Background(), spec: pkgrequest.Spec{Groups: []string{"base"}, Names: []string{"jq"}}, is: ErrInvalidSpec},
		{name: "no list", ctx: context.Background(), spec: pkgrequest.Spec{}, is: ErrInvalidSpec},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls, prepErr, fp = 0, c.err, nil
			if c.prep != nil {
				fp = c.prep()
			}
			pl, err := w.planner.Plan(c.ctx, c.spec)
			switch {
			case c.refusal != "":
				if refusalCode(err) != c.refusal {
					t.Fatalf("%s, want the refusal %s", describe(err), c.refusal)
				}
			case !errors.Is(err, c.is):
				t.Fatalf("%s, want %v", describe(err), c.is)
			}
			if err != nil && strings.Contains(err.Error(), w.home) {
				t.Fatal("the error text carries the envmgr home path")
			}
			if c.is == ErrPlanFailed && err.Error() != pkgrequest.ErrorText(pkgrequest.ReasonPlanFailed) {
				t.Errorf("the error text is not plan_failed's fixed text (%d bytes)", len(err.Error()))
			}
			if !reflect.DeepEqual(pl, pkgrequest.Plan{}) {
				t.Errorf("a failed plan answered %+v", pl)
			}
			if calls != c.prepare {
				t.Errorf("prepared %d times, want %d", calls, c.prepare)
			}
			if fp != nil && fp.closed != c.closed {
				t.Errorf("closed %d times, want %d", fp.closed, c.closed)
			}
		})
	}
}

// The summary describes exactly what the engine prepared, or the plan fails:
// a step or a decision it cannot place, an outcome no plan has, a value the
// hub would refuse, a plan made with privileges.
func TestSummarizeRefusesWhatItCannotDescribe(t *testing.T) {
	if _, err := summarize(basePrepared()); err != nil {
		t.Fatalf("control: the base plan fails: %s", describe(err))
	}
	ripgrep := plan.Entry{Name: "ripgrep", Status: plan.Install, Manager: pkgid.Apt, ID: "ripgrep"}
	many := func(n int) []plan.Entry {
		out := make([]plan.Entry, n)
		for i := range out {
			out[i] = plan.Entry{Name: fmt.Sprintf("p%d", i), Status: plan.Unknown}
		}
		return out
	}
	cases := []struct {
		name    string
		change  func(p *fakePrepared)
		refusal string // "" means ErrPlanFailed
	}{
		{name: "plan id not lower-case hex", change: func(p *fakePrepared) { p.id = strings.ToUpper(someID) }},
		{name: "plan made as root", change: func(p *fakePrepared) { p.plan.Machine.Privilege.Root = true }},
		{name: "plan made in an elevated terminal", change: func(p *fakePrepared) {
			p.plan.Machine = platform.Machine{OS: "windows", Privilege: platform.Privilege{Elevated: true}}
		}},
		{name: "step for no entry", change: func(p *fakePrepared) {
			p.steps = append(p.steps, install.Step{Kind: install.StepInstall, Entry: ripgrep, Elevated: true, Sudo: true})
		}},
		{name: "two steps for one entry", change: func(p *fakePrepared) { p.steps = append(p.steps, p.steps[1]) }},
		{name: "step and decision for one entry", change: func(p *fakePrepared) {
			p.items = append(p.items, install.Item{Name: "jq", Outcome: install.Already})
		}},
		{name: "entry neither stepped nor decided", change: func(p *fakePrepared) { p.items = nil }},
		{name: "decision for no entry", change: func(p *fakePrepared) {
			p.items = append(p.items, install.Item{Name: "ripgrep", Outcome: install.Already})
		}},
		{name: "two decisions for one entry", change: func(p *fakePrepared) { p.items = append(p.items, p.items[0]) }},
		{name: "entry listed twice", change: func(p *fakePrepared) { p.plan.Entries = append(p.plan.Entries, p.plan.Entries[1]) }},
		{name: "installed is not a plan outcome", change: func(p *fakePrepared) { p.items[0].Outcome = install.Installed }},
		{name: "not run is not a plan outcome", change: func(p *fakePrepared) { p.items[0].Outcome = install.NotRun }},
		{name: "interrupted is not a plan outcome", change: func(p *fakePrepared) { p.items[0].Outcome = install.Interrupted }},
		{name: "unknown step kind", change: func(p *fakePrepared) { p.steps[0].Kind = 99 }},
		{name: "manager outside the list", change: func(p *fakePrepared) { p.steps[1].Entry.Manager = "zypper" }},
		{name: "invalid package id", change: func(p *fakePrepared) { p.steps[1].Entry.ID = "-y" }},
		{name: "invalid bucket", change: func(p *fakePrepared) { p.steps[1].Entry.Bucket = "../main" }},
		{name: "sudo without elevated", change: func(p *fakePrepared) { p.steps[1].Elevated = false }},
		{name: "elevated without sudo", change: func(p *fakePrepared) { p.steps[1].Sudo = false }},
		{name: "invalid name", change: func(p *fakePrepared) {
			p.plan.Entries[1].Name = "Git"
			p.items[0].Name = "Git"
		}},
		{name: "install step without a manager", change: func(p *fakePrepared) { p.steps[1].Entry.Manager, p.steps[1].Entry.ID = "", "" }},
		{name: "decided item with an id and no manager", change: func(p *fakePrepared) {
			p.plan.Entries[1].Manager = ""
			p.items[0].Outcome = install.NeedsPerson
		}},
		{name: "decided item with a manager and no id", change: func(p *fakePrepared) {
			p.plan.Entries[1].ID = ""
			p.items[0].Outcome = install.NeedsPerson
		}},
		{name: "bucket on an apt install step", change: func(p *fakePrepared) { p.steps[1].Entry.Bucket = "main" }},
		{name: "bucket on a decided apt item", change: func(p *fakePrepared) {
			p.plan.Entries[1].Bucket = "main"
			p.items[0].Outcome = install.Failed
		}},
		{name: "string over the limit", change: func(p *fakePrepared) { p.steps[1].Entry.ID = strings.Repeat("a", 257) },
			refusal: pkgrequest.CodePlanTooLarge},
		{name: "items over the limit", change: func(p *fakePrepared) { p.plan.Entries = append(p.plan.Entries, many(499)...) },
			refusal: pkgrequest.CodePlanTooLarge},
		{name: "steps over the limit", change: func(p *fakePrepared) {
			for len(p.steps) <= pkgrequest.MaxPlanSteps {
				p.steps = append(p.steps, install.Step{Kind: install.StepRefresh})
			}
		}, refusal: pkgrequest.CodePlanTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := basePrepared()
			c.change(p)
			pl, err := summarize(p)
			switch {
			case c.refusal != "":
				if refusalCode(err) != c.refusal {
					t.Fatalf("%s, want the refusal %s", describe(err), c.refusal)
				}
			case !errors.Is(err, ErrPlanFailed):
				t.Fatalf("%s, want plan_failed", describe(err))
			}
			if !reflect.DeepEqual(pl, pkgrequest.Plan{}) {
				t.Errorf("a refused summary answered %+v", pl)
			}
		})
	}
	// 500 items fit.
	p := basePrepared()
	p.plan.Entries = append(p.plan.Entries[:1], many(499)...)
	p.items = nil
	for _, e := range p.plan.Entries[1:] {
		p.items = append(p.items, install.Item{Name: e.Name, Outcome: install.Failed})
	}
	if pl, err := summarize(p); err != nil || len(pl.Items) != pkgrequest.MaxPlanItems {
		t.Fatalf("500 items: %d items, %s", len(pl.Items), describe(err))
	}
}

// ---------------------------------------------------------------------------
// Test group 4: plan id, plan_changed and the summary.

// The summary of an apt install on Linux: the item, its source, the sudo
// flags and the step counts, and the plan waits for approval.
func TestPlanSummaryOfAnAptInstall(t *testing.T) {
	w := debianWorld(t)
	pl := w.plan(names("jq"))
	if !pkgrequest.ValidPlanID(pl.PlanID) {
		t.Fatalf("plan id %q", pl.PlanID)
	}
	want := []pkgrequest.PlanItem{{Name: "jq", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "jq", Elevated: true, Sudo: true}}
	if !reflect.DeepEqual(pl.Items, want) {
		t.Errorf("items %+v, want %+v", pl.Items, want)
	}
	if pl.Steps != (pkgrequest.PlanSteps{Install: 1, SudoValidate: true, SudoDrop: true}) {
		t.Errorf("steps %+v", pl.Steps)
	}
	if _, _, ok := pl.ZeroStepDecision(); ok {
		t.Error("a plan with an install step was decided without an approval")
	}
}

// Agent plan and approval with identical fakes: the same plan id. The plan
// is computed afresh each time, and the approval's attended Prepare of the
// same request (RequestFor, Options{}) gets the id the agent reported.
func TestSamePlanIDForIdenticalFakes(t *testing.T) {
	w := debianWorld(t)
	w.writeFile("version: 1\ngroups:\n  base: [jq, ripgrep]\n")
	for _, s := range []pkgrequest.Spec{names("jq", "ripgrep"), groups("base")} {
		first, second := w.plan(s), w.plan(s)
		if first.PlanID != second.PlanID || !reflect.DeepEqual(first, second) {
			t.Fatalf("%+v: two plans of the same machine differ: %s and %s", s, first.PlanID, second.PlanID)
		}
		p := w.prepareAttended(s)
		if p.ID() != first.PlanID {
			t.Fatalf("%+v: the approval's plan id %s, the agent's %s", s, p.ID(), first.PlanID)
		}
		if err := p.Close(); err != nil {
			t.Fatal("closing the attended plan failed")
		}
	}
	if n := w.m.attachCount(); n != 0 {
		t.Fatalf("preparing started %d programs", n)
	}
}

// What the approval would see differently changes the plan id, so the
// approval ends plan_changed and runs nothing: a package that became present,
// a manager that appeared or disappeared, a changed package file, another
// PATH in the approval's environment.
func TestPlanChangedTriggersChangeTheID(t *testing.T) {
	t.Run("a package became present", func(t *testing.T) {
		w := debianWorld(t)
		before := w.plan(names("jq", "ripgrep"))
		w.m.installed[key(pkgid.Apt, "jq")] = true
		after := w.plan(names("jq", "ripgrep"))
		if before.PlanID == after.PlanID {
			t.Fatal("the plan id did not change")
		}
		if it := itemOf(t, after, "jq"); it.Status != pkgrequest.StatusPresent {
			t.Errorf("jq %+v, want present", it)
		}
	})
	t.Run("a manager disappeared", func(t *testing.T) {
		w := debianWorld(t)
		before := w.plan(names("jq"))
		w.managers = nil
		after := w.plan(names("jq"))
		if before.PlanID == after.PlanID {
			t.Fatal("the plan id did not change")
		}
		if it := itemOf(t, after, "jq"); it.Status != pkgrequest.StatusNeedsPerson || it.Manager != "" {
			t.Errorf("jq %+v, want needs_person with no manager", it)
		}
	})
	t.Run("a manager appeared", func(t *testing.T) {
		w := newWorld(t, winMachine, chocoInfo)
		before := w.plan(names("jq"))
		w.managers = []platform.ManagerInfo{wingetInfo, chocoInfo}
		after := w.plan(names("jq"))
		if before.PlanID == after.PlanID {
			t.Fatal("the plan id did not change")
		}
		if it := itemOf(t, after, "jq"); it.Status != pkgrequest.StatusInstall || it.Manager != "winget" {
			t.Errorf("jq %+v, want an install with winget", it)
		}
	})
	t.Run("the package file changed", func(t *testing.T) {
		w := debianWorld(t)
		w.writeFile("version: 1\ngroups:\n  base: [jq]\n")
		before := w.plan(groups("base"))
		w.writeFile("version: 1\n# the same packages\ngroups:\n  base: [jq]\n")
		comment := w.plan(groups("base"))
		w.writeFile("version: 1\ngroups:\n  base: [jq, ripgrep]\n")
		added := w.plan(groups("base"))
		if before.PlanID == comment.PlanID || comment.PlanID == added.PlanID {
			t.Fatal("the plan id did not change with the file")
		}
	})
	t.Run("another PATH", func(t *testing.T) {
		w := debianWorld(t)
		before := w.plan(names("jq"))
		w.bins["/opt/tools/bin/jq"] = true
		if same := w.plan(names("jq")); same.PlanID != before.PlanID {
			t.Fatal("control: a binary outside PATH changed the plan")
		}
		w.useEnv([]string{"PATH=/opt/tools/bin:/usr/bin:/bin", "HOME=/home/ana", "TERM=xterm-256color"})
		after := w.plan(names("jq"))
		if before.PlanID == after.PlanID {
			t.Fatal("the plan id did not change")
		}
		if it := itemOf(t, after, "jq"); it.Status != pkgrequest.StatusPresent || it.Manager != "" {
			t.Errorf("jq %+v, want present by its binary", it)
		}
	})
}

// A plan takes no install lock (PlanOnly): it is made while an approval
// holds the lock.
func TestPlanTakesNoInstallLock(t *testing.T) {
	w := debianWorld(t)
	held := w.prepareAttended(names("jq"))
	p, err := w.planner.Host.Prepare(context.Background(), w.planner.Service, RequestFor(names("jq")), install.Options{})
	if !errors.Is(err, install.ErrLocked) {
		if p != nil {
			_ = p.Close()
		}
		t.Fatalf("control: a second attended Prepare was not refused for the lock (error: %v)", err != nil)
	}
	pl := w.plan(names("jq"))
	if pl.PlanID != held.ID() {
		t.Errorf("plan id %s, the held approval's %s", pl.PlanID, held.ID())
	}
}

// The engine's Prepared behind a plan can neither run nor record anything,
// even in the hands of code that gets it before the planner closes it: it is
// not runnable, its Run starts nothing and reports every step not run, its
// RecordApproval records nothing, and the plan writes no file in any of the
// person's folders (envmgr home, home, XDG, APPDATA, temp). The package file
// is in a registered dotfiles repository (a repository file, whose reviewed
// install steps an attended run records), so only the plan-only options keep
// RecordApproval from writing: the control at the end records with an
// attended Prepare of the same request.
func TestPlansPreparedCannotRunOrRecord(t *testing.T) {
	w := debianWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal("control: the dotfiles repository could not be registered")
	}
	if err := os.WriteFile(filepath.Join(repo, pkgfile.FileName), []byte("version: 1\ngroups:\n  base: [jq, ripgrep]\n"), 0o600); err != nil {
		t.Fatal("control: the repository's package file could not be written")
	}
	approvals := filepath.Join(w.home, install.ApprovalsFile)
	folders := filepath.Dir(w.home) // every folder isolate made, and the repository
	if rel, err := filepath.Rel(folders, repo); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatal("control: the repository is outside the folders the test lists")
	}
	before := treeOf(t, folders)
	seen := 0
	w.planner.prepare = func(ctx context.Context, h *install.Host, svc *packages.Service, req packages.Request, o install.Options) (preparedPlan, error) {
		pp, err := enginePrepare(ctx, h, svc, req, o)
		if err != nil {
			return nil, err
		}
		seen++
		p, ok := pp.(*install.Prepared)
		if !ok {
			t.Fatalf("the engine prepared a %T", pp)
		}
		if len(p.Steps()) == 0 {
			t.Fatal("control: the plan has no step to run")
		}
		if !p.Plan().RepoFile || p.NeedsReview() || p.Plan().FilePath == "" || p.Plan().FileHash == "" {
			t.Fatalf("control: not a reviewed repository file (repository file %v, needs review %v)", p.Plan().RepoFile, p.NeedsReview())
		}
		if p.Runnable() {
			t.Error("the plan's Prepared is runnable")
		}
		if err := p.RecordApproval(); err != nil {
			t.Error("RecordApproval of the plan's Prepared failed")
		}
		for _, it := range p.Run(ctx, install.Terminal{}).Items {
			if it.Outcome != install.NotRun && it.Outcome != install.Already {
				t.Errorf("%s: outcome %v after Run, want not run", it.Name, it.Outcome)
			}
		}
		return pp, nil
	}
	pl := w.plan(groups("base"))
	if seen != 1 || pl.Steps.Install != 2 {
		t.Fatalf("control: prepared %d times, %d installs planned", seen, pl.Steps.Install)
	}
	if n := w.m.attachCount(); n != 0 {
		t.Fatalf("the plan's Prepared started %d programs", n)
	}
	if after := treeOf(t, folders); !slices.Equal(before, after) {
		t.Errorf("planning changed the person's folders (%d entries before, %d after)", len(before), len(after))
	}
	if _, err := os.Lstat(approvals); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the plan's RecordApproval wrote the approvals file")
	}

	// Control: an attended Prepare of the same request records its approval.
	held := w.prepareAttended(groups("base"))
	if held.ID() != pl.PlanID {
		t.Errorf("the attended plan id %s, the agent's %s", held.ID(), pl.PlanID)
	}
	if err := held.RecordApproval(); err != nil {
		t.Fatal("control: the attended RecordApproval failed")
	}
	if _, err := os.Lstat(approvals); err != nil {
		t.Fatal("control: the attended RecordApproval wrote no approvals file, so the plan's check proves nothing")
	}
}

// treeOf lists every folder under dir, and every file with its size and
// modification time, relative to dir, sorted. A folder's own time is left
// out: Windows updates it lazily after a write, so it can change between two
// listings with nothing done in between.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			out = append(out, rel+string(filepath.Separator))
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, rel+" "+strconv.FormatInt(info.Size(), 10)+" "+info.ModTime().UTC().Format(time.RFC3339Nano))
		return nil
	})
	if err != nil {
		t.Fatal("the isolated folders could not be listed")
	}
	slices.Sort(out)
	return out
}

// The package file became someone else's after Check (an origin line):
// the plan is refused needs_review, and so is a new check.
func TestNeedsReviewAtPlanTime(t *testing.T) {
	w := debianWorld(t)
	w.writeFile("version: 1\ngroups:\n  base: [jq, ripgrep]\n")
	if err := w.planner.Check(context.Background(), groups("base")); err != nil {
		t.Fatalf("Check: %s", describe(err))
	}
	w.writeFile("version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base: [jq, ripgrep]\n")
	if _, err := w.planner.Plan(context.Background(), groups("base")); refusalCode(err) != pkgrequest.CodeNeedsReview {
		t.Fatalf("Plan: %s, want needs_review", describe(err))
	}
	if err := w.planner.Check(context.Background(), groups("base")); refusalCode(err) != pkgrequest.CodeNeedsReview {
		t.Fatalf("Check: %s, want needs_review", describe(err))
	}
}

// A plan over the limits is refused, never cut: 500 items fit, 501 do not.
func TestPlanOverTheLimits(t *testing.T) {
	file := func(n int) string {
		var b strings.Builder
		b.WriteString("version: 1\ngroups:\n  many:\n")
		for i := range n {
			fmt.Fprintf(&b, "    - p%04d\n", i)
		}
		return b.String()
	}
	w := debianWorld(t)
	w.writeFile(file(pkgrequest.MaxPlanItems))
	if err := w.planner.Check(context.Background(), groups("many")); err != nil {
		t.Fatalf("Check of 500 items: %s", describe(err))
	}
	if pl := w.plan(groups("many")); len(pl.Items) != pkgrequest.MaxPlanItems {
		t.Fatalf("500 items planned as %d", len(pl.Items))
	}
	w.writeFile(file(pkgrequest.MaxPlanItems + 1))
	if err := w.planner.Check(context.Background(), groups("many")); refusalCode(err) != pkgrequest.CodePlanTooLarge {
		t.Fatalf("Check of 501 items: %s, want plan_too_large", describe(err))
	}
	if _, err := w.planner.Plan(context.Background(), groups("many")); refusalCode(err) != pkgrequest.CodePlanTooLarge {
		t.Fatalf("Plan of 501 items: %s, want plan_too_large", describe(err))
	}
}

// Zero steps, no approval possible: the record is decided from the items.
func TestZeroStepDecisions(t *testing.T) {
	t.Run("every item present or skipped", func(t *testing.T) {
		w := debianWorld(t)
		w.m.installed[key(pkgid.Apt, "jq")] = true
		w.writeFile("version: 1\ngroups:\n  base:\n    - jq\n    - zsh: {os: [darwin]}\n")
		decided(t, w.plan(groups("base")), pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall)
	})
	t.Run("an item for a person", func(t *testing.T) {
		w := debianWorld(t)
		w.m.installed[key(pkgid.Apt, "jq")] = true
		decided(t, w.plan(names("jq", "gnupg")), pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson)
	})
	t.Run("a failed item", func(t *testing.T) {
		w := debianWorld(t)
		w.m.failing[key(pkgid.Apt, "jq")] = true
		decided(t, w.plan(names("jq", "gnupg")), pkgrequest.StateFailed, pkgrequest.ReasonCheckFailed)
	})
}

func decided(t *testing.T, pl pkgrequest.Plan, state, reason string) {
	t.Helper()
	if !pl.Steps.Empty() {
		t.Fatalf("control: the plan has steps %+v", pl.Steps)
	}
	if s, r, ok := pl.ZeroStepDecision(); !ok || s != state || r != reason {
		t.Fatalf("decision %s %s %v, want %s %s (items %+v)", s, r, ok, state, reason, pl.Items)
	}
}

// Summary statuses follow Prepare's decisions after its queries, in plan
// order: the plan's own manual, blocked and unknown never appear, and only
// an entry whose source the plan chose names a manager.
func TestSummaryStatusesFollowPrepare(t *testing.T) {
	w := debianWorld(t)
	w.m.installed[key(pkgid.Apt, "git")] = true
	w.m.failing[key(pkgid.Apt, "curl")] = true
	w.bins["/usr/bin/tmux"] = true
	w.writeFile("version: 1\ngroups:\n  base:\n" +
		"    - jq\n" + // installs with apt
		"    - git\n" + // apt says it is installed
		"    - curl\n" + // apt cannot tell
		"    - tmux\n" + // its binary is on PATH
		"    - gnupg\n" + // manual
		"    - ripgrep: {via: choco}\n" + // blocked: no choco on Linux
		"    - zsh: {os: [darwin]}\n" + // skipped
		"    - notapkg\n") // unknown
	pl := w.plan(groups("base"))
	want := []pkgrequest.PlanItem{
		{Name: "jq", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "jq", Elevated: true, Sudo: true},
		{Name: "git", Status: pkgrequest.StatusPresent, Manager: "apt", ID: "git"},
		{Name: "curl", Status: pkgrequest.StatusFailed, Manager: "apt", ID: "curl"},
		{Name: "tmux", Status: pkgrequest.StatusPresent},
		{Name: "gnupg", Status: pkgrequest.StatusNeedsPerson},
		{Name: "ripgrep", Status: pkgrequest.StatusNeedsPerson},
		{Name: "zsh", Status: pkgrequest.StatusSkipped},
		{Name: "notapkg", Status: pkgrequest.StatusFailed},
	}
	if !reflect.DeepEqual(pl.Items, want) {
		t.Fatalf("items\n%+v\nwant\n%+v", pl.Items, want)
	}
	if pl.Steps != (pkgrequest.PlanSteps{Install: 1, SudoValidate: true, SudoDrop: true}) {
		t.Errorf("steps %+v", pl.Steps)
	}
	for _, it := range pl.Items {
		if !slices.Contains(pkgrequest.PlanStatuses, it.Status) {
			t.Errorf("%s has the status %s", it.Name, it.Status)
		}
	}
}

// An entry that needs root on a machine without a usable sudo is for a
// person.
func TestNeedsRootWithoutSudo(t *testing.T) {
	w := debianWorld(t)
	w.sudo = install.Sudo{Why: "sudo is not installed"}
	pl := w.plan(names("jq"))
	if it := itemOf(t, pl, "jq"); it != (pkgrequest.PlanItem{Name: "jq", Status: pkgrequest.StatusNeedsPerson, Manager: "apt", ID: "jq"}) {
		t.Errorf("jq %+v", it)
	}
	decided(t, pl, pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson)
}

// Windows, a normal terminal: a choco item needs a person (envmgr never
// elevates), and the request ends finished needs_person when it is the only
// item. The summary names choco, so the panel can say why.
func TestWindowsChocoItemNeedsAPerson(t *testing.T) {
	w := newWorld(t, winMachine, chocoInfo)
	pl := w.plan(names("jq"))
	if it := itemOf(t, pl, "jq"); it != (pkgrequest.PlanItem{Name: "jq", Status: pkgrequest.StatusNeedsPerson, Manager: "choco", ID: "jq"}) {
		t.Errorf("jq %+v", it)
	}
	decided(t, pl, pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson)
}

// Windows with a winget item beside the choco one: the plan installs the
// winget item (never elevated), and the choco item stays for a person.
func TestWindowsWingetBesideChoco(t *testing.T) {
	w := newWorld(t, winMachine, wingetInfo, chocoInfo)
	w.writeFile("version: 1\ngroups:\n  tools:\n    - git\n    - jq: {via: choco}\n")
	pl := w.plan(groups("tools"))
	want := []pkgrequest.PlanItem{
		{Name: "git", Status: pkgrequest.StatusInstall, Manager: "winget", ID: "Git.Git"},
		{Name: "jq", Status: pkgrequest.StatusNeedsPerson, Manager: "choco", ID: "jq"},
	}
	if !reflect.DeepEqual(pl.Items, want) {
		t.Fatalf("items %+v, want %+v", pl.Items, want)
	}
	if pl.Steps != (pkgrequest.PlanSteps{Install: 1}) {
		t.Errorf("steps %+v", pl.Steps)
	}
	if _, _, ok := pl.ZeroStepDecision(); ok {
		t.Error("a plan with a winget step was decided without an approval")
	}
}

// The summary never carries a path, a command line, a reason or the package
// file's place, even when the prepared plan does: here a manager and a
// binary live in a folder of the person, and the package file is in the
// envmgr home.
func TestSummaryCarriesNoPathOrCommand(t *testing.T) {
	w := debianWorld(t)
	folder := "/home/ana/folder-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	w.managers = append(w.managers, platform.ManagerInfo{Manager: pkgid.Brew, Path: folder + "/.linuxbrew/bin/brew", Usable: true})
	w.bins[folder+"/bin/tmux"] = true
	w.useEnv([]string{"PATH=" + folder + "/bin:/usr/bin:/bin", "HOME=" + folder, "TERM=xterm-256color"})
	w.writeFile("version: 1\ngroups:\n  tools:\n    - jq\n    - tmux\n    - ripgrep: {via: brew}\n")

	p := w.prepareAttended(groups("tools"))
	inSteps, inEntries, inFile := false, false, p.Plan().FilePath != ""
	for _, st := range p.Steps() {
		inSteps = inSteps || strings.Contains(strings.Join(st.Argv, " "), folder)
	}
	for _, e := range p.Plan().Entries {
		inEntries = inEntries || strings.Contains(e.FoundAt, folder) && strings.Contains(e.Reason, folder)
	}
	if !inSteps || !inEntries || !inFile {
		t.Fatalf("control: the prepared plan does not carry the paths (steps %v, entries %v, file %v)", inSteps, inEntries, inFile)
	}
	if err := p.Close(); err != nil {
		t.Fatal("closing the attended plan failed")
	}

	pl := w.plan(groups("tools"))
	want := []pkgrequest.PlanItem{
		{Name: "jq", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "jq", Elevated: true, Sudo: true},
		{Name: "tmux", Status: pkgrequest.StatusPresent},
		{Name: "ripgrep", Status: pkgrequest.StatusInstall, Manager: "brew", ID: "ripgrep"},
	}
	if !reflect.DeepEqual(pl.Items, want) {
		t.Fatalf("control: items %+v, want %+v", pl.Items, want)
	}
	b, err := json.Marshal(pl)
	if err != nil {
		t.Fatal("the summary does not marshal to JSON")
	}
	for _, c := range []struct{ what, text string }{
		{"the person's folder", folder},
		{"the envmgr home path", w.home},
		{"the envmgr home path (JSON)", strings.ReplaceAll(w.home, `\`, `\\`)},
		{"the package file's name", ".envmgr.packages"},
		{"a program path", "/usr/bin"},
		{"a program", "apt-get"},
		{"a command-line flag", "--no-remove"},
		{"a presence reason", "found at"},
		{"a decision reason", "installed with"},
	} {
		if strings.Contains(string(b), c.text) {
			t.Errorf("the summary carries %s", c.what)
		}
	}
}

// ---------------------------------------------------------------------------
// Check.

// Check maps what planning says to the request codes, and runs no process.
func TestCheckCodes(t *testing.T) {
	const valid = "version: 1\ngroups:\n  base: [jq, ripgrep]\n  work: [git]\n"
	const others = "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base: [jq]\n"
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name     string
		file     string
		managers []platform.ManagerInfo
		ctx      context.Context
		spec     pkgrequest.Spec
		code     string // "" means no error, unless err is set
		refName  string
		err      error
	}{
		{name: "groups", file: valid, spec: groups("work", "base")},
		{name: "names", file: valid, spec: names("jq", "git")},
		{name: "names without a file", spec: names("jq")},
		{name: "no package file", spec: groups("base"), code: pkgrequest.CodeNoPackageFile},
		{name: "file does not parse", file: "version: 1\ngroups: [\n", spec: groups("base"), code: pkgrequest.CodeFileInvalid},
		{name: "file of another version", file: "version: 9\ngroups:\n  base: [jq]\n", spec: groups("base"), code: pkgrequest.CodeFileInvalid},
		{name: "a package defined twice differently", file: "version: 1\ngroups:\n  base:\n    - jq\n  work:\n    - jq: {via: brew}\n",
			spec: groups("base", "work"), code: pkgrequest.CodeFileInvalid},
		{name: "unknown group", file: valid, spec: groups("base", "play"), code: pkgrequest.CodeUnknownGroup},
		{name: "unknown package", spec: names("jq", "notapkg", "zzz"), code: pkgrequest.CodeUnknownPackage, refName: "notapkg"},
		{name: "names use the built-in catalog only", file: "version: 1\ngroups:\n  base:\n    - mytool: {apt: mytool}\n",
			spec: names("mytool"), code: pkgrequest.CodeUnknownPackage, refName: "mytool"},
		{name: "unknown in a group is not refused", file: "version: 1\ngroups:\n  base: [jq, notapkg]\n", spec: groups("base")},
		{name: "manual is not refused", spec: names("gnupg")},
		{name: "blocked is not refused", spec: names("jq"),
			managers: []platform.ManagerInfo{{Manager: pkgid.Apt, Path: aptInfo.Path, Why: "apt-get is missing"}}},
		{name: "someone else's file", file: others, spec: groups("base"), code: pkgrequest.CodeNeedsReview},
		{name: "names ignore someone else's file", file: others, spec: names("jq")},
		{name: "invalid spec", spec: pkgrequest.Spec{Names: []string{"jq", "jq"}}, err: ErrInvalidSpec},
		{name: "cancelled", ctx: cancelled, file: valid, spec: groups("base"), err: context.Canceled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := debianWorld(t)
			if c.file != "" {
				w.writeFile(c.file)
			}
			if c.managers != nil {
				w.managers = c.managers
			}
			ctx := c.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			err := w.planner.Check(ctx, c.spec)
			switch {
			case c.err != nil:
				if !errors.Is(err, c.err) || refusalCode(err) != "" {
					t.Fatalf("%s, want %v", describe(err), c.err)
				}
			case c.code == "":
				if err != nil {
					t.Fatalf("%s, want none", describe(err))
				}
			default:
				var r *pkgrequest.Refusal
				if !errors.As(err, &r) || r.Code != c.code || r.Name != c.refName {
					t.Fatalf("%s (name %q), want the refusal %s %q", describe(err), refusalName(err), c.code, c.refName)
				}
				if err.Error() != pkgrequest.ErrorText(c.code) {
					t.Errorf("the error text is not the code's fixed text (%d bytes)", len(err.Error()))
				}
			}
			if err != nil && strings.Contains(err.Error(), w.home) {
				t.Error("the error text carries the envmgr home path")
			}
			if n := w.m.queryCount() + w.m.attachCount(); n != 0 {
				t.Fatalf("Check used the fake managers %d times", n)
			}
		})
	}
}

func refusalName(err error) string {
	var r *pkgrequest.Refusal
	if errors.As(err, &r) {
		return r.Name
	}
	return ""
}

// The unknown-group code is pkgfile's sentinel (pkgfile.ErrUnknownGroup),
// which the service's error for a missing group wraps: this pins the two
// together through the service a check uses. A missing group whose name
// starts another group's name is still missing; a file whose groups conflict
// is not a missing group.
func TestUnknownGroupIsRecognised(t *testing.T) {
	w := debianWorld(t)
	w.writeFile("version: 1\ngroups:\n  base: [jq]\n  base-extra: [git]\n")
	_, _, err := w.planner.Service.PlanBasis(context.Background(), RequestFor(groups("bas")), manager.Mode{})
	if err == nil || errors.Is(err, pkgfile.ErrInvalid) || errors.Is(err, pkgfile.ErrNoFile) {
		t.Fatalf("control: the service did not refuse the missing group as such (an error: %v)", err != nil)
	}
	if !errors.Is(err, pkgfile.ErrUnknownGroup) {
		t.Fatal("the service's error for a missing group does not match pkgfile.ErrUnknownGroup")
	}
	for _, g := range [][]string{{"base-extra", "bas"}, {"bas"}, {"base", "ba"}} {
		if err := w.planner.Check(context.Background(), groups(g...)); refusalCode(err) != pkgrequest.CodeUnknownGroup {
			t.Fatalf("Check %v: %s, want unknown_group", g, describe(err))
		}
	}
	for _, g := range [][]string{{"base"}, {"base-extra"}, {"base", "base-extra"}} {
		if err := w.planner.Check(context.Background(), groups(g...)); err != nil {
			t.Fatalf("Check %v: %s, want no refusal", g, describe(err))
		}
	}

	w.writeFile("version: 1\ngroups:\n  base:\n    - jq\n  work:\n    - jq: {via: brew}\n")
	_, _, err = w.planner.Service.PlanBasis(context.Background(), RequestFor(groups("base", "work")), manager.Mode{})
	if err == nil || errors.Is(err, pkgfile.ErrUnknownGroup) {
		t.Fatalf("conflicting groups: %v matches pkgfile.ErrUnknownGroup", err != nil)
	}
	if err := w.planner.Check(context.Background(), groups("base", "work")); refusalCode(err) != pkgrequest.CodeFileInvalid {
		t.Fatalf("Check of conflicting groups: %s, want file_invalid", describe(err))
	}
}
