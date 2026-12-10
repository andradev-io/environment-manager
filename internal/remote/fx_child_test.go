package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Fix round FX-R of phase F, the child side (sections 3, 4 and 8; test
// groups 5 and 7): reportedRev only on a 204, a plan outcome that could not
// be stored ends failed instead of holding the machine's open slot, the
// grant_removed and revoked cancels stop the planning at once, and a report
// the parent took while this machine lost its 204 is recorded on the resend.
// Every parent is an httptest server on 127.0.0.1:0; nothing plans or
// installs.

// Section 8 and group 7: reportedRev advances only on a 204. Any other 2xx
// (something that is not the report route answered) is not taken: the
// report stays pending, is retried, and is neither recorded nor refused.
func TestFXReportedRevOnlyOn204(t *testing.T) {
	for _, code := range []int{http.StatusOK, http.StatusCreated, http.StatusAccepted} {
		h, x := f3Bound(t, CapInventory)
		id := f3NewID()
		x.add(t, f3Rec(id, x.bid(), pkgrequest.StateFinished, "", time.Now()))
		h.set(func(h *f3Hub) { h.status = func(pkgrequest.Report) int { return code } })
		if p := x.pass(t); !p.pending || !p.retry {
			t.Fatalf("%d: pass %+v, want the report pending and retried", code, p)
		}
		if r := x.rec(t, id); r.ReportedRev != 0 || r.ReportRefused {
			t.Fatalf("%d: reportedRev %d refused %v", code, r.ReportedRev, r.ReportRefused)
		}
		if x.a.inventoryDirty.Load() {
			t.Fatalf("%d: an untaken report marked the inventory dirty", code)
		}
		h.set(func(h *f3Hub) { h.status = nil })
		if p := x.pass(t); p.pending || p.retry {
			t.Fatalf("%d then 204: pass %+v", code, p)
		}
		if r := x.rec(t, id); r.ReportedRev != r.Rev {
			t.Fatalf("%d then 204: reportedRev %d, rev %d", code, r.ReportedRev, r.Rev)
		}
		if reps, _ := h.got(); len(reps) != 2 || reps[0].Rev != reps[1].Rev {
			t.Fatalf("%d: reports %+v, want the same report twice", code, reps)
		}
		if !x.a.inventoryDirty.Load() {
			t.Fatalf("%d then 204: a reported run did not mark the inventory dirty", code)
		}
	}
}

// fxBrokenBinding makes x's store unable to read the binding while broken
// is set: every Update fails (ErrBindingUnreadable) and writes nothing.
func fxBrokenBinding(x *f3Agent) *atomic.Bool {
	var broken atomic.Bool
	inner := x.st.store.BindingID
	x.st.store.BindingID = func() (string, error) {
		if broken.Load() {
			return "", errors.New("parent.json is being replaced")
		}
		return inner()
	}
	return &broken
}

// Section 3 ("one open request per machine") and group 5: a plan whose
// outcome could not be stored after its writes does not leave the record
// planning, holding the machine's open slot until it expires. The next
// report pass makes it failed (plan_failed), reports it, and a new request
// is accepted.
func TestFXPlanNotStoredEndsFailed(t *testing.T) {
	attempts, wait := packagesPlanStoreAttempts, packagesPlanStoreWait
	packagesPlanStoreAttempts, packagesPlanStoreWait = 2, 10*time.Millisecond
	t.Cleanup(func() { packagesPlanStoreAttempts, packagesPlanStoreWait = attempts, wait })

	h, x := f3Bound(t)
	x.pass(t) // the agent started (its start rule ran) before the request came
	broken := fxBrokenBinding(x)
	planned := make(chan struct{})
	x.planner.plan = func(ctx context.Context, _ pkgrequest.Spec) (pkgrequest.Plan, error) {
		<-planned
		return f3Plan(), nil
	}
	ctx := withDotfilesLog(context.Background(), log.New(x.log, "", 0))
	id := f3NewID()
	wantState(t, "request", ExecuteJobContext(ctx, x.a.target(), f3Request(id)), id, pkgrequest.StatePlanning)
	broken.Store(true)
	close(planned)
	waitFor(t, func() bool { return x.st.slotID() == "" })
	if r := x.rec(t, id); r.State != pkgrequest.StatePlanning {
		t.Fatalf("control: the plan was stored (%s) with the binding unreadable", r.State)
	}
	if !strings.Contains(x.log.String(), "the plan could not be stored") {
		t.Fatalf("log %q", x.log.String())
	}
	broken.Store(false)
	x.planner.plan = nil

	if p := x.pass(t); p.pending || p.retry {
		t.Fatalf("pass %+v", p)
	}
	r := x.rec(t, id)
	if r.State != pkgrequest.StateFailed || r.Reason != pkgrequest.ReasonPlanFailed || r.Plan != nil || r.FinishedAt.IsZero() || r.Rev != 2 || r.ReportedRev != 2 {
		t.Fatalf("the lost plan's record: %s/%s plan=%v rev %d reported %d", r.State, r.Reason, r.Plan != nil, r.Rev, r.ReportedRev)
	}
	reps, _ := h.got()
	if len(reps) == 0 || reps[len(reps)-1].State != pkgrequest.StateFailed || reps[len(reps)-1].Reason != pkgrequest.ReasonPlanFailed {
		t.Fatalf("reports %+v", reps)
	}
	if !strings.Contains(x.log.String(), "packages request="+id[:8]+" state=failed reason=plan_failed items=0") {
		t.Fatalf("log %q", x.log.String())
	}
	other := f3NewID()
	wantState(t, "a new request", ExecuteJobContext(ctx, x.a.target(), f3Request(other)), other, pkgrequest.StatePlanning)
	waitFor(t, func() bool { return x.rec(t, other).State == pkgrequest.StateAwaitingApproval })

	// a lost request a cancel closed meanwhile stays as the cancel left it
	if err := x.st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := recordIndex(recs, other)
		recs[i].Rev++
		recs[i].State, recs[i].Reason, recs[i].FinishedAt = pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	x.st.markLost(other)
	x.pass(t)
	if r := x.rec(t, other); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonByParent {
		t.Fatalf("a closed lost request: %s/%s", r.State, r.Reason)
	}
	if ids := x.st.lostIDs(); len(ids) != 0 {
		t.Fatalf("lost ids kept after the pass: %d", len(ids))
	}
}

// Decision 20 and group 3: a grant_removed (agent deny, the reconcile) or a
// revoked cancel stops the planning of the request it closed at once, before
// any report pass runs (the agent is not running here, so no pass can), and
// frees the slot for a new request once the planner returns.
func TestFXCancelOpenStopsPlanningAtOnce(t *testing.T) {
	for _, reason := range []string{pkgrequest.ReasonGrantRemoved, pkgrequest.ReasonRevoked} {
		t.Run(reason, func(t *testing.T) {
			_, x := f3Bound(t)
			ctxs := make(chan context.Context, 1)
			x.planner.plan = func(ctx context.Context, _ pkgrequest.Spec) (pkgrequest.Plan, error) {
				ctxs <- ctx
				<-ctx.Done()
				return pkgrequest.Plan{}, ctx.Err()
			}
			jctx := withDotfilesLog(context.Background(), log.New(x.log, "", 0))
			id := f3NewID()
			wantState(t, "request", ExecuteJobContext(jctx, x.a.target(), f3Request(id)), id, pkgrequest.StatePlanning)
			var pctx context.Context
			select {
			case pctx = <-ctxs:
			case <-time.After(5 * time.Second):
				t.Fatal("the planner was not called")
			}
			if n := x.a.packagesCancelOpen(reason); n != 1 {
				t.Fatalf("cancelled %d", n)
			}
			select {
			case <-pctx.Done():
			default:
				t.Fatal("the cancel left the planning running")
			}
			if r := x.rec(t, id); r.State != pkgrequest.StateCancelled || r.Reason != reason {
				t.Fatalf("record %s/%s", r.State, r.Reason)
			}
			waitFor(t, func() bool { return x.st.slotID() == "" })
			if r := x.rec(t, id); r.Plan != nil || r.State != pkgrequest.StateCancelled {
				t.Fatalf("the planning wrote after the cancel: %s plan=%v", r.State, r.Plan != nil)
			}
			if reason == pkgrequest.ReasonRevoked {
				return // a revoked binding asks for nothing more
			}
			x.planner.plan = nil
			other := f3NewID()
			wantState(t, "a new request", ExecuteJobContext(jctx, x.a.target(), f3Request(other)), other, pkgrequest.StatePlanning)
			// its planning writes into the agent folder: let it end before
			// the test's folders go
			waitFor(t, func() bool { return x.st.slotID() == "" })
		})
	}
}

// fxAgentOf is an agent of kid on the dfHub d, reached over pinned TLS on
// 127.0.0.1:0, with a packages allowance and a fake planner.
func fxAgentOf(t *testing.T, d *dfHub) *f3Agent {
	t.Helper()
	srv := httptest.NewTLSServer(d.h.PublicHandler())
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	b := &Binding{Parent: "fake", Addr: srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: d.cred,
		Name: "kid", Role: RoleReadWrite, Caps: slices.Clone(d.rec.Caps), EnrolledAt: time.Now().UTC()}
	dir := fiAgentDir(t, b)
	writeAllowance(t, dir, CapPackages, time.Now())
	return newF3Agent(t, b, dir)
}

// Section 8 with a real hub: the parent took a report (204) but this machine
// did not record it (the agent stopped right after, or the store stayed
// locked), so the next pass sends the same report again. The hub answers an
// exact repeat 204 with nothing written and no event, and the child then
// records reportedRev instead of marking the record refused, so the plan
// counts as acknowledged and `pending approve` may run it.
func TestFXResentReportIsRecorded(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	x := fxAgentOf(t, d)
	id := d.sendPlanning(t, groups("base"))
	rec := f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now())
	x.add(t, rec)
	// the first send: the parent took it, its 204 was lost here
	d.mustReport(t, rec.Report(), http.StatusNoContent)
	if r := x.rec(t, id); r.ReportedRev != 0 {
		t.Fatalf("control: reportedRev %d", r.ReportedRev)
	}
	events := len(d.n.all())
	if p := x.pass(t); p.pending || p.retry {
		t.Fatalf("pass %+v", p)
	}
	r := x.rec(t, id)
	if r.ReportRefused || r.ReportedRev != r.Rev || r.ReportedRev < r.PlannedRev {
		t.Fatalf("after the resend: refused %v reportedRev %d rev %d plannedRev %d", r.ReportRefused, r.ReportedRev, r.Rev, r.PlannedRev)
	}
	if got := d.n.all(); len(got) != events {
		t.Fatalf("the resend fired %d events", len(got)-events)
	}
	if v := d.view(t, id); v.State != pkgrequest.StateAwaitingApproval || v.Plan == nil {
		t.Fatalf("hub view %+v", v)
	}
	// the record's next change still reaches the parent
	if err := x.st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := recordIndex(recs, id)
		recs[i].Rev++
		recs[i].State, recs[i].Reason, recs[i].FinishedAt = pkgrequest.StateRejected, "", now
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	x.pass(t)
	if r := x.rec(t, id); r.ReportRefused || r.ReportedRev != r.Rev {
		t.Fatalf("the reject: refused %v reportedRev %d rev %d", r.ReportRefused, r.ReportedRev, r.Rev)
	}
	if v := d.view(t, id); v.State != pkgrequest.StateRejected {
		t.Fatalf("hub view after the reject: %+v", v)
	}
}
