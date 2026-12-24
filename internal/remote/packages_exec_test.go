package remote

// Phase F, work package F-3: the child's packages executor (sections 4 and 7
// of the design note; section 12 groups 1, 3, 5 and 6 on the child side).
// Every test runs on temp agent folders with a fake planner: nothing plans
// for real, nothing installs, no program starts.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// f3Planner is a fake pkgrequest.Planner. Each hook may be nil (a default
// answer); calls are recorded by op.
type f3Planner struct {
	mu      sync.Mutex
	calls   []string
	specs   []pkgrequest.Spec
	planCtx context.Context

	options func(ctx context.Context) (pkgrequest.Options, error)
	check   func(ctx context.Context, s pkgrequest.Spec) error
	plan    func(ctx context.Context, s pkgrequest.Spec) (pkgrequest.Plan, error)
}

func (p *f3Planner) record(op string, s pkgrequest.Spec) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, op)
	p.specs = append(p.specs, s)
}

func (p *f3Planner) count(op string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.calls {
		if c == op {
			n++
		}
	}
	return n
}

func (p *f3Planner) Options(ctx context.Context) (pkgrequest.Options, error) {
	p.record("options", pkgrequest.Spec{})
	if p.options != nil {
		return p.options(ctx)
	}
	return f3Options(), nil
}

func (p *f3Planner) Check(ctx context.Context, s pkgrequest.Spec) error {
	p.record("check", s)
	if p.check != nil {
		return p.check(ctx, s)
	}
	return nil
}

func (p *f3Planner) Plan(ctx context.Context, s pkgrequest.Spec) (pkgrequest.Plan, error) {
	p.record("plan", s)
	p.mu.Lock()
	p.planCtx = ctx
	p.mu.Unlock()
	if p.plan != nil {
		return p.plan(ctx, s)
	}
	return f3Plan(), nil
}

func f3Options() pkgrequest.Options {
	return pkgrequest.Options{
		File:    pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 2}}},
		Catalog: pkgrequest.OptionsCatalog{ID: "builtin", Revision: 3, Names: []string{"git", "ripgrep"}},
	}
}

const f3PlanID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// f3Plan is a plan with one install step (it waits for approval).
func f3Plan() pkgrequest.Plan {
	return pkgrequest.Plan{
		PlanID: f3PlanID,
		Items:  []pkgrequest.PlanItem{{Name: "git", Status: pkgrequest.StatusInstall, Manager: "winget", ID: "Git.Git"}},
		Steps:  pkgrequest.PlanSteps{Install: 1},
	}
}

// f3Env is a bound agent folder (parent.json with a packages allowance), a
// store beside it, a fake planner and the target a job of the running agent
// would get.
type f3Env struct {
	dir     string
	b       *Binding
	planner *f3Planner
	store   *pkgrequest.Store
	st      *PackagesState
	t       Target
	log     *syncBuf
}

func newF3Env(t *testing.T) *f3Env {
	t.Helper()
	b := fiBinding()
	dir := fiAgentDir(t, b)
	writeAllowance(t, dir, CapPackages, time.Now())
	e := &f3Env{dir: dir, b: b, planner: &f3Planner{}, store: PackagesStore(dir), log: &syncBuf{}}
	e.st = NewPackagesState(e.planner, e.store)
	e.st.logf = log.New(e.log, "", 0).Printf
	cred := b.Credential
	e.t = Target{
		Role:      RoleReadWrite,
		Caps:      b.Caps,
		Allowance: func(c string) (bool, error) { return allowanceSettled(dir, cred, c) },
		Packages:  e.st,
		BindingID: pkgrequest.BindingIDOf(cred),
	}
	t.Cleanup(e.st.stop)
	return e
}

func (e *f3Env) run(j Job) Result {
	return e.runTarget(e.t, j)
}

func (e *f3Env) runTarget(tg Target, j Job) Result {
	return ExecuteJobContext(withDotfilesLog(context.Background(), log.New(e.log, "", 0)), tg, j)
}

func f3NewID() string { return randomID(16) }

func f3Request(id string, groups ...string) Job {
	if len(groups) == 0 {
		groups = []string{"base"}
	}
	return Job{Op: OpPackagesRequest, Args: JobArgs{RequestID: id, PackageGroups: groups, RequestedBy: pkgrequest.RequestedByAdmin}}
}

func f3Names(id string, names ...string) Job {
	return Job{Op: OpPackagesRequest, Args: JobArgs{RequestID: id, PackageNames: names, RequestedBy: "token:ci"}}
}

func f3Cancel(id string) Job {
	return Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: id}}
}

// get is the stored record id (List: no sweep, no write).
func (e *f3Env) get(t *testing.T, id string) (pkgrequest.Record, bool) {
	t.Helper()
	recs, err := e.store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if i := recordIndex(recs, id); i >= 0 {
		return recs[i], true
	}
	return pkgrequest.Record{}, false
}

func (e *f3Env) records(t *testing.T) []pkgrequest.Record {
	t.Helper()
	recs, err := e.store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return recs
}

// waitRecord waits until record id is in state.
func (e *f3Env) waitRecord(t *testing.T, id, state string) pkgrequest.Record {
	t.Helper()
	var r pkgrequest.Record
	waitFor(t, func() bool {
		var ok bool
		r, ok = e.get(t, id)
		return ok && r.State == state
	})
	return r
}

// waitSlotFree waits until no planning goroutine holds the slot.
func (e *f3Env) waitSlotFree(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool { return e.st.slotID() == "" })
}

func (e *f3Env) storeBytes(t *testing.T) []byte {
	t.Helper()
	return fiStoreBytes(t, e.dir)
}

// add stores recs as new records of the store (as another writer would).
func (e *f3Env) add(t *testing.T, recs ...pkgrequest.Record) {
	t.Helper()
	if err := e.store.Update(func(have []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(have, recs...), nil
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
}

// f3Rec is a record of binding bid in state (with reason), received at.
// Records past planning carry a plan; running and the after-run states are
// approved, and a finished or failed run carries its result.
func f3Rec(id, bid, state, reason string, at time.Time) pkgrequest.Record {
	r := pkgrequest.Record{
		ID: id, BindingID: bid, Rev: 1, State: state, Reason: reason,
		Spec: pkgrequest.Spec{Groups: []string{"base"}}, RequestedBy: pkgrequest.RequestedByAdmin,
		ReceivedAt: at, ExpiresAt: at.Add(pkgrequest.Expiry),
	}
	planned := state != pkgrequest.StatePlanning && !(state == pkgrequest.StateFailed && slices.Contains([]string{
		pkgrequest.ReasonPlanTimeout, pkgrequest.ReasonPlanFailed, pkgrequest.ReasonPlanTooLarge, pkgrequest.ReasonPlanInterrupted, pkgrequest.ReasonNeedsReview,
	}, reason)) && !(state == pkgrequest.StateCancelled || state == pkgrequest.StateExpired || state == pkgrequest.StateRejected)
	if planned {
		p := f3Plan()
		r.Rev, r.Plan, r.PlannedRev, r.PlannedAt = 2, &p, 2, at
	}
	ran := state == pkgrequest.StateRunning || state == pkgrequest.StateFinished && reason == "" ||
		state == pkgrequest.StateFailed && slices.Contains([]string{pkgrequest.ReasonInstallFailed, pkgrequest.ReasonInterrupted, pkgrequest.ReasonStoppedUnknown}, reason)
	if ran {
		r.Rev, r.ApprovedAt = 3, at
	}
	if pkgrequest.IsFinal(state) {
		r.Rev++
		r.FinishedAt = at
	}
	codes := map[string]int{"": 0, pkgrequest.ReasonInstallFailed: 1, pkgrequest.ReasonInterrupted: 130}
	if code, ok := codes[reason]; ran && pkgrequest.IsFinal(state) && ok {
		r.Result = &pkgrequest.RunResult{ExitCode: code, Items: []pkgrequest.ResultItem{{Name: "git", Outcome: pkgrequest.OutcomeInstalled, Manager: "winget"}}}
	}
	return r
}

func wantCode(t *testing.T, what string, res Result, code string) {
	t.Helper()
	if res.OK || res.Code != code || res.Error != pkgrequest.ErrorText(code) {
		t.Fatalf("%s: got ok=%v code=%q error=%q, want %s with its fixed text", what, res.OK, res.Code, res.Error, code)
	}
}

func wantState(t *testing.T, what string, res Result, id, state string) {
	t.Helper()
	if !res.OK || res.Code != "" || res.Packages == nil || res.Packages.RequestID != id || res.Packages.State != state {
		t.Fatalf("%s: got %+v (packages %+v), want ok with state %s", what, res, res.Packages, state)
	}
}

// A request is checked, stored planning (rev 1, the binding id, expiry 24 h
// after receipt) and answered planning at once; the plan comes in the
// background, under a context with the planning deadline, and the record
// then waits for approval with its plan (plannedRev and plannedAt set with
// it). The planner is given the request's names only.
func TestF3RequestStoresThenPlans(t *testing.T) {
	e := newF3Env(t)
	id := f3NewID()
	before := time.Now()
	res := e.run(f3Request(id, "base", "dev"))
	wantState(t, "request", res, id, pkgrequest.StatePlanning)
	r := e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
	e.waitSlotFree(t)
	if r.BindingID != pkgrequest.BindingIDOf(e.b.Credential) || r.RequestedBy != pkgrequest.RequestedByAdmin || !slices.Equal(r.Spec.Groups, []string{"base", "dev"}) || r.Spec.Names != nil {
		t.Fatalf("stored record: %+v", r)
	}
	if r.ReceivedAt.Before(before.Add(-time.Second)) || !r.ExpiresAt.Equal(r.ReceivedAt.Add(pkgrequest.Expiry)) {
		t.Fatalf("times: received %v expires %v", r.ReceivedAt, r.ExpiresAt)
	}
	if r.Rev != 2 || r.PlannedRev != 2 || r.PlannedAt.IsZero() || r.Plan == nil || r.Plan.PlanID != f3PlanID || r.ReportedRev != 0 || r.Reason != "" {
		t.Fatalf("planned record: rev %d plannedRev %d plannedAt %v plan %+v", r.Rev, r.PlannedRev, r.PlannedAt, r.Plan)
	}
	if got := e.planner.count("check"); got != 1 {
		t.Fatalf("Check called %d times", got)
	}
	e.planner.mu.Lock()
	ctx := e.planner.planCtx
	specs := slices.Clone(e.planner.specs)
	e.planner.mu.Unlock()
	dl, ok := ctx.Deadline()
	if !ok || dl.Sub(before) > pkgrequest.PlanDeadline+time.Second || dl.Sub(before) < pkgrequest.PlanDeadline-10*time.Second {
		t.Fatalf("planning context deadline %v (ok %v), want about %v", dl.Sub(before), ok, pkgrequest.PlanDeadline)
	}
	for _, s := range specs[1:] {
		if !slices.Equal(s.Groups, []string{"base", "dev"}) || s.Names != nil {
			t.Fatalf("planner got spec %+v", s)
		}
	}
	// names travel as names only
	e2 := newF3Env(t)
	id2 := f3NewID()
	wantState(t, "names", e2.run(f3Names(id2, "git", "ripgrep")), id2, pkgrequest.StatePlanning)
	r2 := e2.waitRecord(t, id2, pkgrequest.StateAwaitingApproval)
	if !slices.Equal(r2.Spec.Names, []string{"git", "ripgrep"}) || r2.Spec.Groups != nil || r2.RequestedBy != "token:ci" {
		t.Fatalf("names record: %+v", r2)
	}
}

// A plan with no step is decided at once (section 4, "Zero steps"), with
// its plan stored; a planning failure fails the record without a plan.
func TestF3PlanOutcomes(t *testing.T) {
	item := func(name, status string) pkgrequest.PlanItem {
		return pkgrequest.PlanItem{Name: name, Status: status}
	}
	many := make([]pkgrequest.PlanItem, pkgrequest.MaxPlanItems+1)
	for i := range many {
		many[i] = item(fmt.Sprintf("p%d", i), pkgrequest.StatusPresent)
	}
	home := t.TempDir()
	for name, c := range map[string]struct {
		plan          pkgrequest.Plan
		err           error
		state, reason string
		keepsPlan     bool
	}{
		"nothing to install": {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: []pkgrequest.PlanItem{item("git", pkgrequest.StatusPresent), item("jq", pkgrequest.StatusSkipped)}}, state: pkgrequest.StateFinished, reason: pkgrequest.ReasonNothingToInstall, keepsPlan: true},
		"needs a person":     {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: []pkgrequest.PlanItem{item("git", pkgrequest.StatusPresent), item("vscode", pkgrequest.StatusNeedsPerson)}}, state: pkgrequest.StateFinished, reason: pkgrequest.ReasonNeedsPerson, keepsPlan: true},
		"check failed":       {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: []pkgrequest.PlanItem{item("vscode", pkgrequest.StatusNeedsPerson), item("jq", pkgrequest.StatusFailed)}}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonCheckFailed, keepsPlan: true},
		"needs review":       {err: &pkgrequest.Refusal{Code: pkgrequest.CodeNeedsReview}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonNeedsReview},
		"too large refusal":  {err: &pkgrequest.Refusal{Code: pkgrequest.CodePlanTooLarge}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanTooLarge},
		"too many items":     {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: many}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanTooLarge},
		"too many steps":     {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: f3Plan().Items, Steps: pkgrequest.PlanSteps{Install: pkgrequest.MaxPlanSteps, Refresh: true}}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanTooLarge},
		"deadline":           {err: context.DeadlineExceeded, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanTimeout},
		"planner error":      {err: fmt.Errorf("cannot read %s", filepath.Join(home, "packages.yaml")), state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanFailed},
		"other refusal":      {err: &pkgrequest.Refusal{Code: pkgrequest.CodeUnknownGroup}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanFailed},
		"invalid manager":    {plan: pkgrequest.Plan{PlanID: f3PlanID, Items: []pkgrequest.PlanItem{{Name: "git", Status: pkgrequest.StatusInstall, Manager: "curl", ID: "git"}}, Steps: pkgrequest.PlanSteps{Install: 1}}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanFailed},
		"no plan id":         {plan: pkgrequest.Plan{Items: f3Plan().Items, Steps: pkgrequest.PlanSteps{Install: 1}}, state: pkgrequest.StateFailed, reason: pkgrequest.ReasonPlanFailed},
	} {
		t.Run(name, func(t *testing.T) {
			e := newF3Env(t)
			e.planner.plan = func(context.Context, pkgrequest.Spec) (pkgrequest.Plan, error) { return c.plan, c.err }
			id := f3NewID()
			wantState(t, "request", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
			r := e.waitRecord(t, id, c.state)
			if r.Reason != c.reason || (r.Plan != nil) != c.keepsPlan || r.FinishedAt.IsZero() || r.Rev != 2 {
				t.Fatalf("got %s/%s plan %v finishedAt %v rev %d", r.State, r.Reason, r.Plan != nil, r.FinishedAt, r.Rev)
			}
			if c.keepsPlan && (r.PlannedRev != r.Rev || r.PlannedAt.IsZero()) {
				t.Fatalf("plannedRev %d plannedAt %v", r.PlannedRev, r.PlannedAt)
			}
			if !c.keepsPlan && (r.PlannedRev != 0 || !r.PlannedAt.IsZero()) {
				t.Fatalf("a failed plan left plannedRev %d", r.PlannedRev)
			}
			if strings.Contains(string(e.storeBytes(t)), home) || strings.Contains(e.log.String(), home) {
				t.Fatal("the planner's error text reached the store or the log")
			}
		})
	}
}

// The planner's Check refuses with a code: the answer is that code with its
// fixed text, nothing is stored and nothing is planned. unknown_package
// carries the name only when the request named it; any other error is
// packages_unavailable, and no planner text leaves the machine.
func TestF3CheckRefusals(t *testing.T) {
	home := t.TempDir()
	for _, code := range []string{pkgrequest.CodeNoPackageFile, pkgrequest.CodeFileInvalid, pkgrequest.CodeUnknownGroup, pkgrequest.CodeNeedsReview, pkgrequest.CodePlanTooLarge, pkgrequest.CodePackagesUnavailable} {
		e := newF3Env(t)
		e.planner.check = func(context.Context, pkgrequest.Spec) error { return &pkgrequest.Refusal{Code: code} }
		res := e.run(f3Request(f3NewID()))
		wantCode(t, code, res, code)
		if res.Packages != nil || e.storeBytes(t) != nil || e.planner.count("plan") != 0 {
			t.Fatalf("%s: answer %+v, store %q, plans %d", code, res.Packages, e.storeBytes(t), e.planner.count("plan"))
		}
		e.waitSlotFree(t)
	}
	e := newF3Env(t)
	e.planner.check = func(_ context.Context, s pkgrequest.Spec) error {
		return &pkgrequest.Refusal{Code: pkgrequest.CodeUnknownPackage, Name: s.Names[len(s.Names)-1]}
	}
	res := e.run(f3Names(f3NewID(), "git", "nosuch"))
	wantCode(t, "unknown package", res, pkgrequest.CodeUnknownPackage)
	if res.Packages == nil || res.Packages.Name != "nosuch" || res.Packages.RequestID != "" || res.Packages.State != "" {
		t.Fatalf("unknown package answer %+v", res.Packages)
	}
	e.planner.check = func(context.Context, pkgrequest.Spec) error {
		return &pkgrequest.Refusal{Code: pkgrequest.CodeUnknownPackage, Name: "elsewhere"}
	}
	if res := e.run(f3Names(f3NewID(), "git")); res.Code != pkgrequest.CodeUnknownPackage || res.Packages != nil {
		t.Fatalf("a name the request did not carry was sent: %+v", res.Packages)
	}
	for name, err := range map[string]error{
		"error with a path": fmt.Errorf("open %s: denied", filepath.Join(home, ".envmgr.packages.yaml")),
		"unknown code":      &pkgrequest.Refusal{Code: "install_now", Name: "git"},
	} {
		e.planner.check = func(context.Context, pkgrequest.Spec) error { return err }
		res := e.run(f3Names(f3NewID(), "git"))
		wantCode(t, name, res, pkgrequest.CodePackagesUnavailable)
		if b, _ := json.Marshal(res); strings.Contains(string(b), home) || strings.Contains(e.log.String(), home) {
			t.Fatalf("%s: planner text left: %s", name, b)
		}
	}
	if e.storeBytes(t) != nil {
		t.Fatal("a refused request was stored")
	}
}

// Group 3 on the child: options and request need the local packages
// allowance of the running credential, whatever the parent claims (a hostile
// parent listing the cap); an allowance of dotfiles alone, another
// credential or none answers not_granted; cancel needs no grant. An
// allowance that cannot be read is a passing refusal (planner_busy), never
// not_granted, and changes nothing.
func TestF3ChildChecksTheGrant(t *testing.T) {
	e := newF3Env(t)
	id := f3NewID()
	wantState(t, "granted request", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
	e.waitSlotFree(t)
	stored := e.storeBytes(t)
	calls := len(e.planner.calls)

	notGranted := func(what string, tg Target) {
		t.Helper()
		for _, j := range []Job{{Op: OpPackagesOptions}, f3Request(f3NewID())} {
			wantCode(t, what+" "+j.Op, e.runTarget(tg, j), CodeNotGranted)
		}
	}
	// the parent lists packages (a hostile hub), the person never allowed it
	b2 := loadBound(t, e.dir)
	b2.dropAllowance(CapPackages, nil)
	b2.setAllowance(CapDotfiles, time.Now())
	if err := SaveBinding(e.dir, b2); err != nil {
		t.Fatal(err)
	}
	hostile := e.t
	hostile.Caps = []string{CapInventory, CapHosts, CapPackages}
	notGranted("hub holds the cap", hostile)
	// another credential's allowance never passes
	writeAllowance(t, e.dir, CapPackages, time.Now())
	other := e.t
	otherCred := randomID(SecretBytes)
	other.Allowance = func(c string) (bool, error) { return allowanceSettled(e.dir, otherCred, c) }
	notGranted("another credential", other)
	none := e.t
	none.Allowance = nil
	notGranted("no allowance check", none)
	dotOnly := e.t
	dotOnly.Allowance = func(c string) (bool, error) { return c == CapDotfiles, nil }
	notGranted("dotfiles only", dotOnly)
	if !slices.Equal(e.storeBytes(t), stored) || len(e.planner.calls) != calls {
		t.Fatal("a refused job changed the store or reached the planner")
	}

	// an allowance that cannot be read: planner_busy, nothing changed
	for name, tg := range map[string]Target{
		"allowance error": func() Target {
			x := e.t
			x.Allowance = func(string) (bool, error) { return false, errAllowUnderway }
			return x
		}(),
	} {
		for _, j := range []Job{{Op: OpPackagesOptions}, f3Request(f3NewID())} {
			wantCode(t, name, e.runTarget(tg, j), CodePlannerBusy)
		}
	}
	saved := loadBound(t, e.dir)
	fiUnreadableBinding(t, e.dir)
	wantCode(t, "unreadable parent.json", e.run(f3Request(f3NewID())), CodePlannerBusy)
	if !slices.Equal(e.storeBytes(t), stored) || len(e.planner.calls) != calls {
		t.Fatal("an unreadable allowance changed the store or reached the planner")
	}
	if strings.Contains(e.log.String(), e.dir) {
		t.Fatalf("the log names the agent folder: %q", e.log.String())
	}
	fiSaveBinding(t, e.dir, saved)

	// cancel works without the grant
	b3 := loadBound(t, e.dir)
	b3.dropAllowance(CapPackages, nil)
	if err := SaveBinding(e.dir, b3); err != nil {
		t.Fatal(err)
	}
	none.Allowance = nil
	wantState(t, "cancel without the grant", e.runTarget(none, f3Cancel(id)), id, pkgrequest.StateCancelled)
	if r, _ := e.get(t, id); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonByParent {
		t.Fatalf("cancelled record %s/%s", r.State, r.Reason)
	}
}

// Group 6 on the child: a root, elevated or service agent answers
// privileged for options and request; a read-only binding refuses request
// (read_only) and allows options and cancel. Neither reaches the planner for
// a refused op.
func TestF3PrivilegedAndRole(t *testing.T) {
	e := newF3Env(t)
	priv := e.t
	priv.Privileged = true
	wantCode(t, "privileged options", e.runTarget(priv, Job{Op: OpPackagesOptions}), CodePrivileged)
	wantCode(t, "privileged request", e.runTarget(priv, f3Request(f3NewID())), CodePrivileged)
	wantCode(t, "privileged cancel of an unknown id", e.runTarget(priv, f3Cancel(f3NewID())), CodeUnknownRequest)
	ro := e.t
	ro.Role = RoleReadOnly
	wantCode(t, "read-only request", e.runTarget(ro, f3Request(f3NewID())), CodeReadOnly)
	if len(e.planner.calls) != 0 || e.storeBytes(t) != nil {
		t.Fatal("a refused job reached the planner or the store")
	}
	res := e.runTarget(ro, Job{Op: OpPackagesOptions})
	if !res.OK || res.Packages == nil || res.Packages.Options == nil || res.Packages.Options.Catalog.ID != "builtin" {
		t.Fatalf("read-only options: %+v", res)
	}
	id := f3NewID()
	wantState(t, "request", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
	wantState(t, "read-only cancel", e.runTarget(ro, f3Cancel(id)), id, pkgrequest.StateCancelled)
}

// A nil state, planner or store answers packages_unavailable for every op,
// and so does a target without a valid binding id for request and cancel.
func TestF3Unavailable(t *testing.T) {
	e := newF3Env(t)
	for name, tg := range map[string]Target{
		"no state":   func() Target { x := e.t; x.Packages = nil; return x }(),
		"no planner": func() Target { x := e.t; x.Packages = NewPackagesState(nil, e.store); return x }(),
		"no store":   func() Target { x := e.t; x.Packages = NewPackagesState(e.planner, nil); return x }(),
	} {
		for _, j := range []Job{{Op: OpPackagesOptions}, f3Request(f3NewID()), f3Cancel(f3NewID())} {
			wantCode(t, name+" "+j.Op, e.runTarget(tg, j), CodePackagesUnavailable)
		}
	}
	nobid := e.t
	nobid.BindingID = ""
	for _, j := range []Job{f3Request(f3NewID()), f3Cancel(f3NewID())} {
		wantCode(t, "no binding id "+j.Op, e.runTarget(nobid, j), CodePackagesUnavailable)
	}
	if len(e.planner.calls) != 0 || e.storeBytes(t) != nil {
		t.Fatal("an unavailable job reached the planner or the store")
	}
}

// Options: the planner's answer within the limits; over them plan_too_large
// (never cut); an invalid answer or a failure packages_unavailable.
func TestF3Options(t *testing.T) {
	e := newF3Env(t)
	res := e.run(Job{Op: OpPackagesOptions})
	if !res.OK || res.Packages == nil || res.Packages.Options == nil || len(res.Packages.Options.File.Groups) != 1 || res.Packages.RequestID != "" {
		t.Fatalf("options: %+v", res)
	}
	names := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("p%d", i)
		}
		return out
	}
	groups := func(n int) []pkgrequest.OptionGroup {
		out := make([]pkgrequest.OptionGroup, n)
		for i := range out {
			out[i] = pkgrequest.OptionGroup{Name: fmt.Sprintf("g%d", i), Items: 1}
		}
		return out
	}
	full := f3Options()
	full.File.Groups, full.Catalog.Names = groups(pkgrequest.MaxOptionGroups), names(pkgrequest.MaxCatalogNames)
	e.planner.options = func(context.Context) (pkgrequest.Options, error) { return full, nil }
	if res := e.run(Job{Op: OpPackagesOptions}); !res.OK || len(res.Packages.Options.Catalog.Names) != pkgrequest.MaxCatalogNames {
		t.Fatalf("options at the limits: ok %v code %q", res.OK, res.Code)
	}
	for name, c := range map[string]struct {
		o    pkgrequest.Options
		err  error
		code string
	}{
		"too many groups": {o: func() pkgrequest.Options {
			o := f3Options()
			o.File.Groups = groups(pkgrequest.MaxOptionGroups + 1)
			return o
		}(), code: CodePlanTooLarge},
		"a group over the file limit": {o: func() pkgrequest.Options {
			o := f3Options()
			o.File.Groups[0].Items = pkgrequest.MaxOptionItems + 1
			return o
		}(), code: CodePlanTooLarge},
		"too many names": {o: func() pkgrequest.Options {
			o := f3Options()
			o.Catalog.Names = names(pkgrequest.MaxCatalogNames + 1)
			return o
		}(), code: CodePlanTooLarge},
		"refusal":         {err: &pkgrequest.Refusal{Code: pkgrequest.CodePlanTooLarge}, code: CodePlanTooLarge},
		"bad group name":  {o: func() pkgrequest.Options { o := f3Options(); o.File.Groups[0].Name = "../x"; return o }(), code: CodePackagesUnavailable},
		"bad catalog id":  {o: func() pkgrequest.Options { o := f3Options(); o.Catalog.ID = "x\x1b[2J"; return o }(), code: CodePackagesUnavailable},
		"groups, no file": {o: func() pkgrequest.Options { o := f3Options(); o.File.Found = false; return o }(), code: CodePackagesUnavailable},
		"failure":         {err: errors.New("catalog at " + e.dir), code: CodePackagesUnavailable},
	} {
		e.planner.options = func(context.Context) (pkgrequest.Options, error) { return c.o, c.err }
		res := e.run(Job{Op: OpPackagesOptions})
		wantCode(t, name, res, c.code)
		if res.Packages != nil {
			t.Fatalf("%s: a refused options answer carries %+v", name, res.Packages)
		}
	}
	if strings.Contains(e.log.String(), e.dir) {
		t.Fatal("the planner's text reached the log")
	}
}

// Section 4, step 2, inside the store write after the sweep: a repeated
// delivery answers the record's state and stores nothing (no second check);
// one open request (request_open) and MaxPerDay records received in a day
// (rate_limited) refuse with nothing stored; records older than a day do not
// count.
func TestF3OneOpenAndRate(t *testing.T) {
	e := newF3Env(t)
	id := f3NewID()
	wantState(t, "first", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
	e.waitSlotFree(t)
	stored := e.storeBytes(t)
	wantState(t, "repeated delivery", e.run(f3Request(id)), id, pkgrequest.StateAwaitingApproval)
	wantCode(t, "second open", e.run(f3Request(f3NewID())), CodeRequestOpen)
	if !slices.Equal(e.storeBytes(t), stored) || e.planner.count("check") != 1 {
		t.Fatal("a repeated or refused request changed the store or reached the planner")
	}
	// a running record of another binding is still an install on this machine
	e2 := newF3Env(t)
	now := time.Now()
	e2.add(t, f3Rec(f3NewID(), "fedcba9876543210", pkgrequest.StateRunning, "", now))
	holdRunLock(t, e2.dir)
	wantCode(t, "running elsewhere", e2.run(f3Request(f3NewID())), CodeRequestOpen)

	// the daily rate
	e3 := newF3Env(t)
	bid := e3.t.BindingID
	var recs []pkgrequest.Record
	for i := 0; i < pkgrequest.MaxPerDay-1; i++ {
		recs = append(recs, f3Rec(f3NewID(), bid, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now.Add(-time.Duration(i)*time.Minute)))
	}
	recs = append(recs, f3Rec(f3NewID(), bid, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now.Add(-pkgrequest.RateWindow-time.Minute)))
	e3.add(t, recs...)
	id3 := f3NewID()
	wantState(t, "the 20th in a day", e3.run(f3Request(id3)), id3, pkgrequest.StatePlanning)
	e3.waitRecord(t, id3, pkgrequest.StateAwaitingApproval)
	wantState(t, "cancel", e3.run(f3Cancel(id3)), id3, pkgrequest.StateCancelled)
	e3.waitSlotFree(t)
	before := e3.storeBytes(t)
	wantCode(t, "the 21st in a day", e3.run(f3Request(f3NewID())), CodeRateLimited)
	if !slices.Equal(e3.storeBytes(t), before) {
		t.Fatal("a rate-limited request was stored")
	}
}

// holdRunLock takes the run lock of dir as `envmgr packages pending approve`
// does, until the returned func or the test's end.
func holdRunLock(t *testing.T, dir string) func() {
	t.Helper()
	unlock, err := lockAgentFile(dir, pkgrequest.RunLockFile, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(unlock) }
	t.Cleanup(release)
	return release
}

// The planning slot (group 5): a cancel during planning cancels its context
// and the plan is dropped; while the goroutine still runs a new request
// answers planner_busy and nothing is stored; once it returned, a request is
// accepted. An expiry or a binding change of the record during planning
// cancels the context too.
func TestF3PlanningSlot(t *testing.T) {
	e := newF3Env(t)
	stopped := make(chan struct{})
	release := make(chan struct{})
	e.planner.plan = func(ctx context.Context, _ pkgrequest.Spec) (pkgrequest.Plan, error) {
		<-ctx.Done()
		close(stopped)
		<-release // the queries take a while to stop
		return f3Plan(), nil
	}
	id := f3NewID()
	wantState(t, "request", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	waitFor(t, func() bool { return e.planner.count("plan") == 1 })
	wantState(t, "cancel while planning", e.run(f3Cancel(id)), id, pkgrequest.StateCancelled)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel did not cancel the planning context")
	}
	before := e.storeBytes(t)
	other := f3NewID()
	wantCode(t, "while the goroutine still runs", e.run(f3Request(other)), CodePlannerBusy)
	if !slices.Equal(e.storeBytes(t), before) {
		t.Fatal("a planner_busy request was stored")
	}
	close(release)
	e.waitSlotFree(t)
	if r, _ := e.get(t, id); r.State != pkgrequest.StateCancelled || r.Plan != nil {
		t.Fatalf("the plan of a cancelled request was stored: %s %v", r.State, r.Plan != nil)
	}
	e.planner.plan = nil
	wantState(t, "after it returned", e.run(f3Request(other)), other, pkgrequest.StatePlanning)
	e.waitRecord(t, other, pkgrequest.StateAwaitingApproval)

	// an expiry during planning (the next write's sweep) cancels it
	clock := time.Now()
	var mu sync.Mutex
	e2 := newF3Env(t)
	e2.store.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	ctxs := make(chan context.Context, 1)
	e2.planner.plan = func(ctx context.Context, _ pkgrequest.Spec) (pkgrequest.Plan, error) {
		ctxs <- ctx
		<-ctx.Done()
		return pkgrequest.Plan{}, ctx.Err()
	}
	id2 := f3NewID()
	wantState(t, "request", e2.run(f3Request(id2)), id2, pkgrequest.StatePlanning)
	pctx := <-ctxs
	mu.Lock()
	clock = clock.Add(pkgrequest.Expiry)
	mu.Unlock()
	// the write is a second request's (answered planner_busy, the slot is
	// still taken): its sweep expires the record, and the planning stops
	before = e2.storeBytes(t)
	wantCode(t, "a request after the expiry", e2.run(f3Request(f3NewID())), CodePlannerBusy)
	select {
	case <-pctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("an expiry did not cancel the planning context")
	}
	if slices.Equal(e2.storeBytes(t), before) {
		t.Fatal("the request's sweep did not write the expiry")
	}
	e2.waitSlotFree(t)
	if r, _ := e2.get(t, id2); r.State != pkgrequest.StateExpired {
		t.Fatalf("expired during planning: %s/%s", r.State, r.Reason)
	}

	// a binding change during planning (join --force) cancels it
	e3 := newF3Env(t)
	e3.planner.plan = e2.planner.plan
	id3 := f3NewID()
	wantState(t, "request", e3.run(f3Request(id3)), id3, pkgrequest.StatePlanning)
	pctx = <-ctxs
	fiSaveBinding(t, e3.dir, fiBinding())
	_ = e3.run(f3Cancel(f3NewID()))
	select {
	case <-pctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a binding change did not cancel the planning context")
	}
	e3.waitSlotFree(t)
	if r, _ := e3.get(t, id3); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonBindingChanged {
		t.Fatalf("binding changed during planning: %s/%s", r.State, r.Reason)
	}
}

// packages.cancel: planning or awaiting_approval become cancelled
// (by_parent, rev raised, finishedAt set, plannedRev unchanged); running
// answers running; a final record request_final with its state; an id this
// binding does not have unknown_request (another binding's included).
func TestF3Cancel(t *testing.T) {
	e := newF3Env(t)
	id := f3NewID()
	wantState(t, "request", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	planned := e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
	e.waitSlotFree(t)
	wantState(t, "cancel", e.run(f3Cancel(id)), id, pkgrequest.StateCancelled)
	r, _ := e.get(t, id)
	if r.Reason != pkgrequest.ReasonByParent || r.Rev != planned.Rev+1 || r.PlannedRev != planned.PlannedRev || r.FinishedAt.IsZero() || r.Plan == nil {
		t.Fatalf("cancelled record: %+v", r)
	}
	res := e.run(f3Cancel(id))
	wantCode(t, "cancel again", res, CodeRequestFinal)
	if res.Packages == nil || res.Packages.RequestID != id || res.Packages.State != pkgrequest.StateCancelled {
		t.Fatalf("request_final answer %+v", res.Packages)
	}
	wantCode(t, "unknown id", e.run(f3Cancel(f3NewID())), CodeUnknownRequest)

	now := time.Now()
	running := f3NewID()
	foreign := f3NewID()
	e.add(t, f3Rec(running, e.t.BindingID, pkgrequest.StateRunning, "", now))
	holdRunLock(t, e.dir)
	before := e.storeBytes(t)
	res = e.run(f3Cancel(running))
	wantCode(t, "running", res, CodeRunning)
	if !slices.Equal(e.storeBytes(t), before) {
		t.Fatal("a cancel changed a running record")
	}
	e.add(t, f3Rec(foreign, "fedcba9876543210", pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, now))
	wantCode(t, "another binding's record", e.run(f3Cancel(foreign)), CodeUnknownRequest)
}

// The synchronous part of every op is bounded well under the hub's
// OfflineAfter (10 s by default): while a job runs the child does not poll.
// A slow planner (a Check or Options that never looks at its context, a Plan
// that takes minutes) never holds the job: the check is answered
// planner_busy after packagesSyncBudget and keeps the slot until it ends,
// options likewise, and planning runs in its goroutine.
func TestF3SyncPartIsBounded(t *testing.T) {
	const offlineAfter = 10 * time.Second // HubConfig's default
	// the longest a job can take: the budget, then the second write's lock
	// wait; or, when the allowance's wait and the first write's lock wait spend
	// the budget, those two (the request is then answered without the second)
	worst := max(packagesSyncBudget, allowSettleWait) + pkgrequest.StoreLockWait
	if worst > offlineAfter*3/4 {
		t.Fatalf("a packages job may take %v, too close to OfflineAfter %v", worst, offlineAfter)
	}
	e := newF3Env(t)
	slow := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-slow:
		default:
			close(slow)
		}
	})
	e.planner.check = func(context.Context, pkgrequest.Spec) error { <-slow; return nil }
	started := time.Now()
	res := e.run(f3Request(f3NewID()))
	took := time.Since(started)
	wantCode(t, "slow check", res, CodePlannerBusy)
	if took < packagesSyncBudget-100*time.Millisecond || took > packagesSyncBudget+2*time.Second {
		t.Fatalf("a slow check held the job %v (budget %v)", took, packagesSyncBudget)
	}
	if e.storeBytes(t) != nil {
		t.Fatal("a request whose check did not answer was stored")
	}

	// the mechanism with a short budget (the check keeps the slot until it ends)
	short(t, 150*time.Millisecond)
	wantCode(t, "while the slow check still runs", e.run(f3Request(f3NewID())), CodePlannerBusy)
	close(slow)
	e.waitSlotFree(t)
	e.planner.check = nil

	// a Check that answered in time with the budget spent (a slow allowance
	// or first write): no second write, nothing stored, the slot freed
	checks := e.planner.count("check")
	func() {
		defer func(old func(time.Time) time.Duration) { packagesElapsed = old }(packagesElapsed)
		packagesElapsed = func(time.Time) time.Duration { return packagesSyncBudget }
		wantCode(t, "budget spent after the check", e.run(f3Request(f3NewID())), CodePlannerBusy)
	}()
	if e.planner.count("check") != checks+1 {
		t.Fatal("the request did not reach its check")
	}
	if e.storeBytes(t) != nil {
		t.Fatal("a request whose budget was spent was stored")
	}
	if e.st.slotID() != "" {
		t.Fatal("a request whose budget was spent kept the slot")
	}

	optSlow := make(chan struct{})
	e.planner.options = func(context.Context) (pkgrequest.Options, error) { <-optSlow; return f3Options(), nil }
	started = time.Now()
	wantCode(t, "slow options", e.run(Job{Op: OpPackagesOptions}), CodePlannerBusy)
	if took := time.Since(started); took > time.Second {
		t.Fatalf("slow options held the job %v", took)
	}
	wantCode(t, "options while one runs", e.run(Job{Op: OpPackagesOptions}), CodePlannerBusy)
	close(optSlow)
	waitFor(t, func() bool { return e.run(Job{Op: OpPackagesOptions}).OK })

	planSlow := make(chan struct{})
	e.planner.plan = func(ctx context.Context, _ pkgrequest.Spec) (pkgrequest.Plan, error) {
		<-planSlow
		return f3Plan(), nil
	}
	id := f3NewID()
	started = time.Now()
	wantState(t, "slow plan", e.run(f3Request(id)), id, pkgrequest.StatePlanning)
	if took := time.Since(started); took > time.Second {
		t.Fatalf("a slow plan held the job %v", took)
	}
	close(planSlow)
	e.waitRecord(t, id, pkgrequest.StateAwaitingApproval)
}

// short sets packagesSyncBudget to d for the test.
func short(t *testing.T, d time.Duration) {
	t.Helper()
	old := packagesSyncBudget
	packagesSyncBudget = d
	t.Cleanup(func() { packagesSyncBudget = old })
}

// Every answer is checked before it is sent; a store that cannot be used is
// answered with a code (planner_busy for a busy lock, packages_unavailable for
// a damaged or newer store) and its text stays on the machine.
func TestF3StoreTroubleAndAnswerCheck(t *testing.T) {
	e := newF3Env(t)
	if err := os.WriteFile(filepath.Join(e.dir, pkgrequest.StoreFile), []byte(`{"version": 99, "requests": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "newer store", e.run(f3Request(f3NewID())), CodePackagesUnavailable)
	if err := os.WriteFile(filepath.Join(e.dir, pkgrequest.StoreFile), []byte(`{"version": 1, "requests": [], "x": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "damaged store", e.run(f3Cancel(f3NewID())), CodePackagesUnavailable)
	if err := os.Remove(filepath.Join(e.dir, pkgrequest.StoreFile)); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockAgentFile(e.dir, pkgrequest.StoreLockFile, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, "busy store", e.run(f3Request(f3NewID())), CodePlannerBusy)
	unlock()
	e.waitSlotFree(t)
	if strings.Contains(e.log.String(), e.dir) {
		t.Fatalf("the log names the agent folder: %q", e.log.String())
	}

	for name, res := range map[string]Result{
		"free text":    {Code: CodeNotGranted, Error: "see " + e.dir},
		"unknown code": {Code: "exec", Error: pkgrequest.ErrorText("exec")},
		"bad id":       {OK: true, Packages: &pkgrequest.Answer{RequestID: "../x", State: pkgrequest.StatePlanning}},
		"bad state":    {OK: true, Packages: &pkgrequest.Answer{RequestID: f3NewID(), State: "installing"}},
		"bad name":     {Code: CodeUnknownPackage, Error: pkgrequest.ErrorText(CodeUnknownPackage), Packages: &pkgrequest.Answer{Name: "git; rm"}},
		"ok with code": {OK: true, Code: CodeRunning},
	} {
		got := checkPackagesAnswer(context.Background(), res)
		wantCode(t, name, got, CodePackagesUnavailable)
	}
	good := Result{OK: true, Packages: &pkgrequest.Answer{RequestID: f3NewID(), State: pkgrequest.StatePlanning}}
	if got := checkPackagesAnswer(context.Background(), good); !got.OK || got.Packages != good.Packages {
		t.Fatalf("a valid answer was replaced: %+v", got)
	}
}

// Group 1 (source scan): F-3's files never name the install engine, a
// prepared plan or the approval record; the agent only plans through the
// injected planner (TestRemoteDoesNotDependOnPackages covers the imports).
func TestF3SourceNamesNoInstaller(t *testing.T) {
	for _, f := range []string{"packages_exec.go", "packages_report.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"install.", "Prepared", "RecordApproval("} {
			if strings.Contains(string(src), word) {
				t.Errorf("%s names %q", f, word)
			}
		}
	}
}

// The agent's log line for a packages job: the op, the id's prefix, ok, the
// state and the code; never a group or package name or any text.
func TestF3JobLine(t *testing.T) {
	id := f3NewID()
	line := packagesJobLine(f3Names(id, "secretpkg"), Result{OK: true, Packages: &pkgrequest.Answer{RequestID: id, State: pkgrequest.StatePlanning}})
	if line != "packages request="+id[:8]+" op=packages.request ok=true state=planning code=-" {
		t.Fatalf("line %q", line)
	}
	line = packagesJobLine(Job{Op: OpPackagesOptions}, Result{Code: "x\x1b[2J", Error: "text from /home"})
	if line != "packages request=- op=packages.options ok=false state=- code=other" {
		t.Fatalf("line %q", line)
	}
}
