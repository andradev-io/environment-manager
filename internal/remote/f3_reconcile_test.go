package remote

// Phase F, work package F-3: the narrowing reconcile over LocalCaps (section
// 2 of the design note; section 12 group 3, the reconcile's half of "deny,
// the reconcile and the panel removal each cancel open, non-running
// requests").

import (
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// When the parent no longer lists packages, the reconcile drops the
// packages allowance and then cancels the open requests that are not
// running (grant_removed), with the binding lock released before the store
// is written; a running one is left, and so is everything when only the
// dotfiles allowance was dropped or when the packages allowance is fresh.
func TestF3ReconcileCancelsOpenRequests(t *testing.T) {
	_, x := f3Bound(t)
	start := time.Now()
	writeAllowance(t, x.dir, CapPackages, start.Add(-time.Hour))
	writeAllowance(t, x.dir, CapDotfiles, start.Add(-time.Hour))
	now := time.Now()
	planning, waiting, running := f3NewID(), f3NewID(), f3NewID()
	x.add(t,
		f3Rec(planning, x.bid(), pkgrequest.StatePlanning, "", now),
		f3Rec(waiting, x.bid(), pkgrequest.StateAwaitingApproval, "", now),
		f3Rec(running, x.bid(), pkgrequest.StateRunning, "", now),
	)
	holdRunLock(t, x.dir)
	// the binding lock must be free whenever the agent writes the store
	locked := false
	x.st.store.BindingID = func() (string, error) {
		unlock, err := lockBinding(x.dir, 0, false)
		if err != nil {
			locked = true
		} else {
			unlock()
		}
		return CurrentBindingID(x.dir)
	}

	// only dotfiles dropped: no request changes
	x.a.reconcileAllowances(start, AgentInfo{Caps: []string{CapPackages}})
	b := loadBound(t, x.dir)
	if b.Allows(CapDotfiles) || !b.Allows(CapPackages) {
		t.Fatalf("allowances after dropping dotfiles: %+v", b.Allowed)
	}
	for _, id := range []string{planning, waiting} {
		if r := x.rec(t, id); r.State == pkgrequest.StateCancelled {
			t.Fatal("dropping dotfiles cancelled a package request")
		}
	}

	// packages dropped: the open ones that are not running are cancelled
	x.a.reconcileAllowances(start, AgentInfo{})
	if loadBound(t, x.dir).Allows(CapPackages) {
		t.Fatal("the packages allowance was kept")
	}
	for _, id := range []string{planning, waiting} {
		if r := x.rec(t, id); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonGrantRemoved {
			t.Fatalf("after the reconcile: %s/%s", r.State, r.Reason)
		}
	}
	if r := x.rec(t, running); r.State != pkgrequest.StateRunning {
		t.Fatalf("the reconcile stopped a running request: %s", r.State)
	}
	if locked {
		t.Fatal("the request store was written while the binding lock was held")
	}

	// a fresh allowance (its 204 after the ping began) is kept: nothing cancelled
	_, y := f3Bound(t)
	start = time.Now()
	writeAllowance(t, y.dir, CapPackages, start.Add(time.Second))
	id := f3NewID()
	y.add(t, f3Rec(id, y.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	y.a.reconcileAllowances(start, AgentInfo{})
	if r := y.rec(t, id); r.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("a fresh allowance's request was cancelled: %s", r.State)
	}
}

// The running agent narrows on connect: a parent that dropped packages makes
// the agent drop the allowance and cancel its waiting request, which it then
// reports (cancelled, grant_removed) to that parent.
func TestF3ReconcileOnConnectReportsTheCancel(t *testing.T) {
	h, x := f3Bound(t)
	writeAllowance(t, x.dir, CapPackages, time.Now().Add(-time.Hour))
	id := f3NewID()
	r := f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now())
	r.ReportedRev = r.Rev
	x.add(t, r)
	h.set(func(h *f3Hub) { h.caps = nil })
	x.run(t)
	waitFor(t, func() bool {
		reps, _ := h.got()
		return len(reps) == 1
	})
	reps, _ := h.got()
	if reps[0].RequestID != id || reps[0].State != pkgrequest.StateCancelled || reps[0].Reason != pkgrequest.ReasonGrantRemoved || reps[0].Approved {
		t.Fatalf("report %+v", reps[0])
	}
}
