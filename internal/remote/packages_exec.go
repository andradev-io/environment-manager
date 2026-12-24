package remote

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The child side of package requests (admin panel phase F, sections 4 and 7
// of the design note): the three packages ops a parent may relay, checked
// again on this machine, and the single planning slot. A request is never an
// install: the agent stores it and plans it with the planner it was given
// (the engine in plan-only mode, which refuses to start any installer), and
// an install runs only in `envmgr packages pending approve`, in a terminal on
// this machine. Nothing from the parent reaches a command: it sends group or
// catalog names, a request id and who asked, nothing else.
//
// What leaves this machine is fixed: codes with pkgrequest's fixed texts, the
// request id and state, the options (names and counts) and, for
// unknown_package, a name the request itself carried. No planner or store
// error text, path or command line is ever sent; the agent's log gets fixed
// texts and ids only.

// packagesSyncBudget bounds the synchronous part of a packages job: the
// planner's Options and Check (no process; they read the package file and
// the built-in catalog) must answer within it, counted from the job's start
// (the allowance's wait and the first store write included), or the job
// answers planner_busy while the call ends on its own. A request whose budget
// is spent when Check answered is answered planner_busy too, before its
// second store write, so only that write's lock wait (pkgrequest.StoreLockWait)
// can come after the budget: a job takes at most about packagesSyncBudget +
// StoreLockWait (6 s; the allowance's wait plus the first write's lock wait,
// allowSettleWait + StoreLockWait, is less), well under the hub's OfflineAfter
// (10 s by default): while a job runs the child does not poll, and the hub
// must not take it for offline. The planning itself runs later, in the
// background slot. A var for tests.
var packagesSyncBudget = 4 * time.Second

// packagesElapsed is time.Since, the job's spent budget (a var for tests).
var packagesElapsed = time.Since

// packagesPlanStoreAttempts is how many times the planning goroutine tries
// to store its outcome, packagesPlanStoreWait apart (vars for tests), before
// it hands the record to the report loop as lost (PackagesState.lost).
var (
	packagesPlanStoreAttempts = 4
	packagesPlanStoreWait     = time.Second
)

// PackagesState is what an agent keeps for package requests across jobs
// (admin panel phase F, section 4): the planner (PackagesPlanner when the
// agent was made), the request store in the agent folder, and the single
// planning slot (at most one planning goroutine per agent; a request while
// it is taken answers planner_busy, so a parent cannot stack planning
// goroutines by cancelling and asking again). The agent builds it and hands
// it to every job as Target.Packages. A nil PackagesState, planner or store
// answers every packages job packages_unavailable.
type PackagesState struct {
	planner pkgrequest.Planner
	store   *pkgrequest.Store
	// logf is the agent's log (nil: nothing is logged). Lines carry ids,
	// states, reasons, codes and counts only.
	logf func(format string, args ...any)

	mu          sync.Mutex
	slot        *planningSlot // the planning goroutine (or a Check still ending); nil when free
	optionsBusy bool          // an Options call still runs
	// lost holds the requests whose plan outcome could not be stored after
	// packagesPlanStoreAttempts writes: the report loop's next pass makes
	// each failed (plan_failed) if it is still planning (failLost), so it
	// never holds the machine's one open slot until it expires.
	lost map[string]bool

	// kick wakes the report loop after a write of this agent (buffered 1).
	kick chan struct{}
	// startDone is set once the agent-start pass (packagesAtStart) has run
	// (atomic: Run and its report goroutine both run that pass).
	startDone atomic.Bool
}

// planningSlot is the one planning goroutine of an agent: the request it
// plans, the planning context (pkgrequest.PlanDeadline, cancelled by a
// cancel, an expiry or a binding change of its record, and by the agent's
// stop) and done, closed when the goroutine has returned.
type planningSlot struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// stored is set once the request's record is in the store; before that
	// a missing record is not a reason to cancel.
	stored bool
}

// NewPackagesState returns the package request state of an agent that plans
// with planner and stores requests in store.
func NewPackagesState(planner pkgrequest.Planner, store *pkgrequest.Store) *PackagesState {
	return &PackagesState{planner: planner, store: store, kick: make(chan struct{}, 1)}
}

// signal wakes the report loop (never blocks).
func (st *PackagesState) signal() {
	select {
	case st.kick <- struct{}{}:
	default:
	}
}

func (st *PackagesState) logff(format string, args ...any) {
	if st.logf != nil {
		st.logf(format, args...)
	}
}

// claimSlot takes the planning slot for request id; false when it is taken.
func (st *PackagesState) claimSlot(id string) (*planningSlot, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.slot != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), pkgrequest.PlanDeadline)
	s := &planningSlot{id: id, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	st.slot = s
	return s, true
}

// release frees the slot s (once its goroutine has returned).
func (st *PackagesState) release(s *planningSlot) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s.cancel()
	if st.slot == s {
		st.slot = nil
		close(s.done)
	}
}

// slotBusy reports whether the slot is taken by anything but mine.
func (st *PackagesState) slotBusy(mine *planningSlot) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.slot != nil && st.slot != mine
}

// markStored records that the slot's request is in the store.
func (st *PackagesState) markStored(s *planningSlot) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s.stored = true
}

// slotID is the request the slot plans, "" when it is free.
func (st *PackagesState) slotID() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.slot == nil {
		return ""
	}
	return st.slot.id
}

// cancelIfClosed cancels the planning context when recs (the records an
// Update wrote) no longer hold the slot's request as planning: a cancel,
// an expiry or a binding change closed it, so its queries stop now and its
// plan is dropped.
func (st *PackagesState) cancelIfClosed(recs []pkgrequest.Record) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.slot
	if s == nil || !s.stored {
		return
	}
	if i := recordIndex(recs, s.id); i < 0 || recs[i].State != pkgrequest.StatePlanning {
		s.cancel()
	}
}

// afterWrite follows a write this agent made outside its own Update calls
// (Store.CancelOpen): the planning context of a record it closed is
// cancelled, and the report loop is woken.
func (st *PackagesState) afterWrite() {
	if recs, err := st.store.List(); err == nil {
		st.cancelIfClosed(recs)
	}
	st.signal()
}

// markLost hands the request id, whose plan outcome could not be stored, to
// the report loop (failLost) and wakes it.
func (st *PackagesState) markLost(id string) {
	st.mu.Lock()
	if st.lost == nil {
		st.lost = map[string]bool{}
	}
	st.lost[id] = true
	st.mu.Unlock()
	st.signal()
}

// lostIDs is the lost set's ids, read before a write that runs failLost.
func (st *PackagesState) lostIDs() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	ids := make([]string, 0, len(st.lost))
	for id := range st.lost {
		ids = append(ids, id)
	}
	return ids
}

// failLost runs inside a store write of the report loop (after its sweep):
// each request of ids (lostIDs) that is still planning for binding bid
// becomes failed (plan_failed), with no plan; it returns their ids. A lost
// request that moved on meanwhile (a cancel, an expiry, a binding change) or
// is gone is left as it is.
func failLost(recs []pkgrequest.Record, ids []string, bid string, now time.Time) []string {
	var failed []string
	for _, id := range ids {
		i := recordIndex(recs, id)
		if i < 0 {
			continue
		}
		if r := &recs[i]; r.State == pkgrequest.StatePlanning && r.BindingID == bid {
			r.Rev++
			r.State, r.Reason, r.FinishedAt = pkgrequest.StateFailed, pkgrequest.ReasonPlanFailed, now
			failed = append(failed, id)
		}
	}
	return failed
}

// forgetLost drops ids from the lost set once the write that ran failLost
// for them was stored.
func (st *PackagesState) forgetLost(ids []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, id := range ids {
		delete(st.lost, id)
	}
}

// stop cancels the planning context (the agent stops). The record stays
// planning; the next agent start makes it failed (plan_interrupted).
func (st *PackagesState) stop() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.slot != nil {
		st.slot.cancel()
	}
}

// beginOptions takes the options flag; false while an Options call runs.
func (st *PackagesState) beginOptions() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.optionsBusy {
		return false
	}
	st.optionsBusy = true
	return true
}

func (st *PackagesState) endOptions() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.optionsBusy = false
}

func recordIndex(recs []pkgrequest.Record, id string) int {
	return slices.IndexFunc(recs, func(r pkgrequest.Record) bool { return r.ID == id })
}

// executePackages runs a validated packages job on the child (section 4).
// ExecuteJobContext ran j.Validate first (known op, the argument allow-list,
// the request id, the names, who asked). Then, in order:
//
//  1. the planner and the store (t.Packages; else packages_unavailable);
//  2. for options and request, never for cancel: the local allowance
//     t.Allowance(CapPackages) (else not_granted, also when the parent lists
//     the cap: this machine decides); an allowance that cannot be read (an
//     `envmgr agent allow` still under way, or parent.json unreadable)
//     answers planner_busy, a passing refusal, so the parent keeps its
//     mirror of the grant (a not_granted makes it drop it); the role for
//     request (read_only); the privilege (privileged);
//  3. the op, under the store lock after the sweep, the planning itself in
//     the background slot with pkgrequest.PlanDeadline.
//
// It never installs: the planner runs the engine with PlanOnly, and an
// install runs only in `envmgr packages pending approve`. The answer carries
// no child free text: codes with pkgrequest.ErrorText, ids, states and
// names (checkPackagesAnswer).
func executePackages(ctx context.Context, t Target, j Job) Result {
	start := time.Now() // packagesSyncBudget counts from here, the allowance's wait included
	st := t.Packages
	if st == nil || st.planner == nil || st.store == nil {
		return packagesRefusal(CodePackagesUnavailable, nil)
	}
	if j.Op != OpPackagesCancel {
		if res, refused := packagesGate(ctx, t, j); refused {
			return res
		}
	}
	var res Result
	switch j.Op {
	case OpPackagesOptions:
		res = st.options(ctx, start)
	case OpPackagesRequest:
		res = st.request(ctx, t, j, start)
	case OpPackagesCancel:
		res = st.cancelRequest(ctx, t, j)
	default:
		return Result{Error: fmt.Sprintf("unknown operation %q", j.Op), Code: CodeUnknownOperation}
	}
	return checkPackagesAnswer(ctx, res)
}

// packagesGate is step 2 of executePackages for options and request: the
// allowance, then the role (request only), then the privilege.
func packagesGate(ctx context.Context, t Target, j Job) (Result, bool) {
	if t.Allowance == nil {
		return packagesRefusal(CodeNotGranted, nil), true
	}
	ok, err := t.Allowance(CapPackages)
	if err != nil {
		dotfilesLogf(ctx, "packages job answered %s: %s", CodePlannerBusy, allowanceTrouble(err))
		return packagesRefusal(CodePlannerBusy, nil), true
	}
	if !ok {
		return packagesRefusal(CodeNotGranted, nil), true
	}
	if j.Mutates() && t.Role != RoleReadWrite {
		return packagesRefusal(CodeReadOnly, nil), true
	}
	if t.Privileged {
		return packagesRefusal(CodePrivileged, nil), true
	}
	return Result{}, false
}

// allowanceTrouble says, with a fixed text, why the allowance could not be
// read (for this machine's log; parent.json's path and content stay out).
func allowanceTrouble(err error) string {
	if errors.Is(err, errAllowUnderway) {
		return "an `envmgr agent allow` on this machine did not finish in time"
	}
	return "this machine's parent binding (parent.json in the agent folder) cannot be read"
}

// packagesRefusal is the answer of a refused packages job: the code and its
// fixed text, and ans when the code carries one (request_final's state,
// unknown_package's name).
func packagesRefusal(code string, ans *pkgrequest.Answer) Result {
	return Result{Code: code, Error: pkgrequest.ErrorText(code), Packages: ans}
}

// options is packages.options: the planner's Options within
// packagesSyncBudget, at most one call at a time, checked against the
// limits (plan_too_large over them, never cut).
func (st *PackagesState) options(ctx context.Context, start time.Time) Result {
	if !st.beginOptions() {
		return packagesRefusal(CodePlannerBusy, nil)
	}
	type answer struct {
		o   pkgrequest.Options
		err error
	}
	octx, cancel := context.WithDeadline(ctx, start.Add(packagesSyncBudget))
	ch := make(chan answer, 1)
	go func() {
		o, err := st.planner.Options(octx)
		st.endOptions() // before the answer: the next request may ask again
		ch <- answer{o, err}
	}()
	var got answer
	select {
	case got = <-ch:
		cancel()
	case <-octx.Done():
		cancel()
		dotfilesLogf(ctx, "packages options answered %s: the package file or the catalog took too long to read", CodePlannerBusy)
		return packagesRefusal(CodePlannerBusy, nil)
	}
	var rf *pkgrequest.Refusal
	switch {
	case got.err == nil:
	case errors.As(got.err, &rf) && rf.Code == CodePlanTooLarge:
		return packagesRefusal(CodePlanTooLarge, nil)
	case errors.Is(got.err, context.DeadlineExceeded), errors.Is(got.err, context.Canceled):
		return packagesRefusal(CodePlannerBusy, nil)
	default:
		dotfilesLogf(ctx, "packages options answered %s: the planner could not list the options", CodePackagesUnavailable)
		return packagesRefusal(CodePackagesUnavailable, nil)
	}
	if code := checkOptions(got.o); code != "" {
		return packagesRefusal(code, nil)
	}
	o := got.o
	return Result{OK: true, Packages: &pkgrequest.Answer{Options: &o}}
}

// checkOptions checks an options answer before it is sent: plan_too_large
// over the limits, packages_unavailable for anything else that is not a
// valid answer (a name that is not pkgid.ValidName, a catalog id that is not
// one short line, groups of a file that is missing or invalid); "" when it
// may go.
func checkOptions(o pkgrequest.Options) string {
	if len(o.File.Groups) > pkgrequest.MaxOptionGroups || len(o.Catalog.Names) > pkgrequest.MaxCatalogNames || len(o.Catalog.ID) > pkgrequest.MaxStringBytes {
		return CodePlanTooLarge
	}
	if (!o.File.Found || o.File.Invalid) && len(o.File.Groups) > 0 {
		return CodePackagesUnavailable
	}
	if pkgid.CheckText(o.Catalog.ID, pkgrequest.MaxStringBytes) != nil || o.Catalog.Revision < 0 {
		return CodePackagesUnavailable
	}
	for _, g := range o.File.Groups {
		if g.Items > pkgrequest.MaxOptionItems {
			return CodePlanTooLarge
		}
	}
	for _, g := range o.File.Groups {
		if !pkgid.ValidName(g.Name) || g.Items < 0 {
			return CodePackagesUnavailable
		}
	}
	for _, n := range o.Catalog.Names {
		if !pkgid.ValidName(n) {
			return CodePackagesUnavailable
		}
	}
	return ""
}

// request is packages.request (section 4, steps 1 to 5).
// The allowance, the role and the privilege were checked (packagesGate).
func (st *PackagesState) request(ctx context.Context, t Target, j Job, start time.Time) Result {
	if !pkgrequest.ValidBindingID(t.BindingID) {
		return packagesRefusal(CodePackagesUnavailable, nil)
	}
	id := j.Args.RequestID
	spec := pkgrequest.Spec{Groups: j.Args.PackageGroups, Names: j.Args.PackageNames}
	// step 2: a repeated delivery, one open request, the daily rate, the slot
	if res, decided := st.admit(ctx, t.BindingID, id, nil); decided {
		return res
	}
	slot, ok := st.claimSlot(id)
	if !ok {
		return packagesRefusal(CodePlannerBusy, nil)
	}
	// step 3: the planner's check (no process); a refusal stores nothing
	late, err := st.check(slot, spec, start)
	if late {
		dotfilesLogf(ctx, "packages request=%s answered %s: the check took too long", id[:8], CodePlannerBusy)
		return packagesRefusal(CodePlannerBusy, nil)
	}
	if err != nil {
		st.release(slot)
		return checkRefusal(ctx, err, spec)
	}
	// the budget spent (a slow allowance or first write, a Check that
	// answered at its deadline): no second write, whose lock wait would come
	// on top of it
	if packagesElapsed(start) >= packagesSyncBudget {
		st.release(slot)
		dotfilesLogf(ctx, "packages request=%s answered %s: the check took too long", id[:8], CodePlannerBusy)
		return packagesRefusal(CodePlannerBusy, nil)
	}
	// step 4: store it (the step 2 rules again, under the same lock)
	rec := pkgrequest.Record{ID: id, BindingID: t.BindingID, Rev: 1, State: pkgrequest.StatePlanning, Spec: spec, RequestedBy: j.Args.RequestedBy}
	res, decided := st.admit(ctx, t.BindingID, id, &admission{rec: rec, slot: slot})
	if decided {
		st.release(slot)
		return res
	}
	st.markStored(slot)
	st.logff("packages request=%s state=%s reason=- items=0", id[:8], pkgrequest.StatePlanning)
	// step 5: plan in the background slot
	go st.plan(slot, spec, t.BindingID)
	st.signal()
	return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: id, State: pkgrequest.StatePlanning}}
}

// admission is the record step 4 stores, and the slot the request holds.
type admission struct {
	rec  pkgrequest.Record
	slot *planningSlot
}

// admit runs the step 2 rules of packages.request under the store lock,
// after the sweep: a record with id answers its state (of this binding;
// another binding's request_final) and nothing is stored; else an open
// record refuses request_open, MaxPerDay records received in RateWindow
// rate_limited, and a slot taken by another request planner_busy. With add
// it then stores add.rec (received now). decided is false when the request
// may go on (add nil) or was stored (add set).
func (st *PackagesState) admit(ctx context.Context, bid, id string, add *admission) (Result, bool) {
	var out Result
	decided := false
	var wrote []pkgrequest.Record
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		decided, wrote = true, recs
		if i := recordIndex(recs, id); i >= 0 {
			if recs[i].BindingID != bid {
				out = packagesRefusal(CodeRequestFinal, nil)
				return recs, nil
			}
			out = Result{OK: true, Packages: &pkgrequest.Answer{RequestID: id, State: recs[i].State}}
			return recs, nil
		}
		received := 0
		for _, r := range recs {
			if pkgrequest.IsOpen(r.State) {
				out = packagesRefusal(CodeRequestOpen, nil)
				return recs, nil
			}
			if now.Sub(r.ReceivedAt) < pkgrequest.RateWindow {
				received++
			}
		}
		if received >= pkgrequest.MaxPerDay {
			out = packagesRefusal(CodeRateLimited, nil)
			return recs, nil
		}
		var mine *planningSlot
		if add != nil {
			mine = add.slot
		}
		if st.slotBusy(mine) {
			out = packagesRefusal(CodePlannerBusy, nil)
			return recs, nil
		}
		decided = false
		if add == nil {
			return recs, nil
		}
		rec := add.rec
		rec.ReceivedAt = now
		rec.ExpiresAt = now.Add(pkgrequest.Expiry)
		wrote = append(recs, rec)
		return wrote, nil
	})
	if err != nil {
		return packagesStoreTrouble(ctx, err), true
	}
	st.cancelIfClosed(wrote)
	return out, decided
}

// check runs the planner's Check in the slot, within packagesSyncBudget from
// start. late is true when it did not answer in time: the job answers
// planner_busy and the slot stays taken until Check returns.
func (st *PackagesState) check(s *planningSlot, spec pkgrequest.Spec, start time.Time) (late bool, err error) {
	cctx, cancel := context.WithDeadline(s.ctx, start.Add(packagesSyncBudget))
	ch := make(chan error, 1)
	go func() { ch <- st.planner.Check(cctx, spec) }()
	select {
	case err := <-ch:
		cancel()
		return false, err
	case <-cctx.Done():
		go func() {
			<-ch
			cancel()
			st.release(s)
		}()
		return true, nil
	}
}

// checkRefusal maps a Check error to its answer: the check codes of the
// planner contract (unknown_package with its name only when the request
// named it), planner_busy for a context that ended, packages_unavailable for
// anything else.
func checkRefusal(ctx context.Context, err error, spec pkgrequest.Spec) Result {
	var rf *pkgrequest.Refusal
	switch {
	case errors.As(err, &rf):
		switch rf.Code {
		case CodeNoPackageFile, CodeFileInvalid, CodeUnknownGroup, CodeNeedsReview, CodePlanTooLarge, CodePackagesUnavailable:
			return packagesRefusal(rf.Code, nil)
		case CodeUnknownPackage:
			var ans *pkgrequest.Answer
			if pkgid.ValidName(rf.Name) && slices.Contains(spec.Names, rf.Name) {
				ans = &pkgrequest.Answer{Name: rf.Name}
			}
			return packagesRefusal(CodeUnknownPackage, ans)
		}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return packagesRefusal(CodePlannerBusy, nil)
	}
	dotfilesLogf(ctx, "packages request answered %s: the planner could not check it", CodePackagesUnavailable)
	return packagesRefusal(CodePackagesUnavailable, nil)
}

// plan is the planning goroutine (step 5): the planner's Plan under the
// slot's context, then, under the store lock, the outcome when the record is
// still planning for the same binding; a plan for a record a cancel, an
// expiry or a binding change closed meanwhile is dropped. When the outcome
// cannot be stored in packagesPlanStoreAttempts writes (a store lock that
// stays busy, a binding that cannot be read, a store that refuses the
// change), the request is lost (markLost): the report loop makes it failed
// (plan_failed) at its next pass, so it does not hold the machine's one open
// slot, refusing every new request, until it expires. The slot is freed when
// it returns.
func (st *PackagesState) plan(s *planningSlot, spec pkgrequest.Spec, bid string) {
	defer st.release(s)
	p, err := st.planner.Plan(s.ctx, spec)
	o, keep := planOutcome(s.id, p, err, s.ctx.Err())
	if !keep {
		return // cancelled: the record was closed, or the agent stops
	}
	for attempt := 0; ; attempt++ {
		var wrote []pkgrequest.Record
		applied := false
		uerr := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
			wrote = recs
			i := recordIndex(recs, s.id)
			if i < 0 || recs[i].State != pkgrequest.StatePlanning || recs[i].BindingID != bid {
				return recs, nil
			}
			r := &recs[i]
			r.Rev++
			r.State, r.Reason = o.state, o.reason
			if o.plan != nil {
				pl := *o.plan
				r.Plan, r.PlannedRev, r.PlannedAt = &pl, r.Rev, now
			}
			if pkgrequest.IsFinal(o.state) {
				r.FinishedAt = now
			}
			applied = true
			return recs, nil
		})
		if uerr == nil {
			st.cancelIfClosed(wrote)
			if applied {
				st.logff("packages request=%s state=%s reason=%s items=%d", s.id[:8], o.state, dash(o.reason), o.items)
			}
			st.signal()
			return
		}
		if attempt+1 >= packagesPlanStoreAttempts {
			st.logff("packages request=%s: the plan could not be stored: %s; the next report pass makes it failed", s.id[:8], storeTroubleText(uerr))
			st.markLost(s.id)
			return
		}
		time.Sleep(packagesPlanStoreWait)
	}
}

// outcome is what planning decided for a record: its state and reason, the
// plan to store (nil for a failure) and the number of plan items (for the
// log).
type outcome struct {
	state, reason string
	plan          *pkgrequest.Plan
	items         int
}

// planOutcome decides a record from the planner's answer (section 4, step
// 5): a plan with a step waits for approval; a plan with no step is decided
// at once (Plan.ZeroStepDecision); a plan over MaxPlanItems items or
// MaxPlanSteps steps fails plan_too_large and is not stored; one that would
// not make a valid report fails plan_failed. A planner error: the context's
// deadline plan_timeout, its cancellation nothing (keep false), the
// refusals needs_review and plan_too_large as they are, anything else
// plan_failed.
func planOutcome(id string, p pkgrequest.Plan, err, ctxErr error) (outcome, bool) {
	failed := func(reason string) (outcome, bool) {
		return outcome{state: pkgrequest.StateFailed, reason: reason}, true
	}
	if err != nil {
		var rf *pkgrequest.Refusal
		switch {
		case errors.Is(ctxErr, context.Canceled):
			return outcome{}, false
		case errors.Is(ctxErr, context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
			return failed(pkgrequest.ReasonPlanTimeout)
		case errors.Is(err, context.Canceled):
			return outcome{}, false
		case errors.As(err, &rf) && rf.Code == CodeNeedsReview:
			return failed(pkgrequest.ReasonNeedsReview)
		case errors.As(err, &rf) && rf.Code == CodePlanTooLarge:
			return failed(pkgrequest.ReasonPlanTooLarge)
		}
		return failed(pkgrequest.ReasonPlanFailed)
	}
	if len(p.Items) > pkgrequest.MaxPlanItems || planStepCount(p.Steps) > pkgrequest.MaxPlanSteps {
		return failed(pkgrequest.ReasonPlanTooLarge)
	}
	o := outcome{state: pkgrequest.StateAwaitingApproval, plan: &p, items: len(p.Items)}
	if state, reason, ok := p.ZeroStepDecision(); ok {
		o.state, o.reason = state, reason
	}
	// The store refuses a record whose report is not valid: check it here,
	// so a plan that breaks a rule fails plan_failed instead of staying
	// planning.
	if pkgrequest.ValidateReport(pkgrequest.Report{RequestID: id, Rev: 2, State: o.state, Reason: o.reason, Plan: o.plan}, nil) != nil {
		return failed(pkgrequest.ReasonPlanFailed)
	}
	return o, true
}

// planStepCount counts the steps of a plan: its installs and the sudo
// validation, refresh and sudo drop it runs.
func planStepCount(s pkgrequest.PlanSteps) int {
	n := s.Install
	for _, on := range [...]bool{s.SudoValidate, s.Refresh, s.SudoDrop} {
		if on {
			n++
		}
	}
	return n
}

// cancelRequest is packages.cancel: under the store lock, after the sweep, a
// planning or awaiting_approval record of this binding becomes cancelled
// (by_parent) and a planning one's context is cancelled; a running one
// answers running, a final one request_final with its state, and an id this
// binding does not have unknown_request. It needs no grant.
func (st *PackagesState) cancelRequest(ctx context.Context, t Target, j Job) Result {
	if !pkgrequest.ValidBindingID(t.BindingID) {
		return packagesRefusal(CodePackagesUnavailable, nil)
	}
	id := j.Args.RequestID
	var out Result
	var wrote []pkgrequest.Record
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		wrote = recs
		i := recordIndex(recs, id)
		if i < 0 || recs[i].BindingID != t.BindingID {
			out = packagesRefusal(CodeUnknownRequest, nil)
			return recs, nil
		}
		r := &recs[i]
		switch r.State {
		case pkgrequest.StatePlanning, pkgrequest.StateAwaitingApproval:
			r.Rev++
			r.State, r.Reason, r.FinishedAt = pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now
			out = Result{OK: true, Packages: &pkgrequest.Answer{RequestID: id, State: pkgrequest.StateCancelled}}
		case pkgrequest.StateRunning:
			out = packagesRefusal(CodeRunning, nil)
		default:
			out = packagesRefusal(CodeRequestFinal, &pkgrequest.Answer{RequestID: id, State: r.State})
		}
		return recs, nil
	})
	if err != nil {
		return packagesStoreTrouble(ctx, err)
	}
	st.cancelIfClosed(wrote)
	if out.OK {
		st.logff("packages request=%s state=%s reason=%s items=0", id[:8], pkgrequest.StateCancelled, pkgrequest.ReasonByParent)
		st.signal()
	}
	return out
}

// packagesStoreTrouble answers a job whose store write failed: planner_busy
// (try again) when the store lock stayed busy or the binding could not be
// read for a moment, packages_unavailable when the store cannot be used (a
// damaged or newer store, a refused change, a file error). The store's
// error stays in this machine's log, with a fixed text.
func packagesStoreTrouble(ctx context.Context, err error) Result {
	code := CodePackagesUnavailable
	if errors.Is(err, pkgrequest.ErrStoreBusy) || errors.Is(err, pkgrequest.ErrBindingUnreadable) {
		code = CodePlannerBusy
	}
	dotfilesLogf(ctx, "packages job answered %s: %s", code, storeTroubleText(err))
	return packagesRefusal(code, nil)
}

// storeTroubleText is a fixed text for a store error (no path, no content).
func storeTroubleText(err error) string {
	switch {
	case errors.Is(err, pkgrequest.ErrStoreBusy):
		return "the package request store stayed locked"
	case errors.Is(err, pkgrequest.ErrBindingUnreadable):
		return "this machine's parent binding cannot be read"
	case errors.Is(err, pkgrequest.ErrNewerStore):
		return "the package request store was written by a newer envmgr"
	case errors.Is(err, pkgrequest.ErrStoreMalformed):
		return "the package request store is damaged (remove package-requests.json from the agent folder to start over)"
	case errors.Is(err, pkgrequest.ErrInvalidChange):
		return "the package request store refused a change"
	}
	return "the package request store cannot be read or written"
}

// checkPackagesAnswer checks an answer before it is sent: a code of
// pkgrequest's list (or none on success), its fixed text, and a Packages
// block of valid ids, states, names and options within the limits. Anything
// else is replaced by packages_unavailable.
func checkPackagesAnswer(ctx context.Context, res Result) Result {
	ok := true
	switch {
	case res.OK && res.Code != "":
		ok = false
	case !res.OK && (!slices.Contains(pkgrequest.Codes, res.Code) || res.Error != pkgrequest.ErrorText(res.Code)):
		ok = false
	}
	if a := res.Packages; ok && a != nil {
		switch {
		case a.RequestID != "" && !pkgrequest.ValidRequestID(a.RequestID):
			ok = false
		case a.State != "" && !pkgrequest.IsState(a.State):
			ok = false
		case a.Name != "" && !pkgid.ValidName(a.Name):
			ok = false
		case a.Options != nil && checkOptions(*a.Options) != "":
			ok = false
		}
	}
	if ok {
		return res
	}
	dotfilesLogf(ctx, "packages job answered %s: its answer was not valid", CodePackagesUnavailable)
	return packagesRefusal(CodePackagesUnavailable, nil)
}

// packagesJobLine is the agent's log line for a packages job: the op, the
// request id's first 8 hex digits, ok, the state answered and the code; never
// a name, a path or text from the parent or the planner.
func packagesJobLine(job Job, res Result) string {
	op := "unknown"
	switch job.Op {
	case OpPackagesOptions, OpPackagesRequest, OpPackagesCancel:
		op = job.Op
	}
	req, state, code := "-", "-", "-"
	if pkgrequest.ValidRequestID(job.Args.RequestID) {
		req = job.Args.RequestID[:8]
	}
	if res.Packages != nil && pkgrequest.IsState(res.Packages.State) {
		state = res.Packages.State
	}
	if res.Code != "" {
		code = "other"
		if slices.Contains(pkgrequest.Codes, res.Code) {
			code = res.Code
		}
	}
	return fmt.Sprintf("packages request=%s op=%s ok=%v state=%s code=%s", req, op, res.OK, state, code)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
