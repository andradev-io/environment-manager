package remote

// Phase F, work package F-3, fix round 1: two agents on one agent folder
// (section 8's binding filter and section 3's revoked cancel), and the report
// loop's backoff. After `join --force`, an agent may keep running with the
// old credential (a service `agent run` the person forgot): it must neither
// mark the new binding's records refused nor cancel them when its own parent
// revokes it.

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

func TestF3StaleAgentLeavesTheNewBindingAlone(t *testing.T) {
	h1, old := f3Bound(t)
	now := time.Now()
	oldWaiting := f3NewID()
	old.add(t, f3Rec(oldWaiting, old.bid(), pkgrequest.StateAwaitingApproval, "", now))
	// join --force to a second parent in the same folder; the old agent runs on
	h2 := newF3Hub(t)
	b2 := h2.binding()
	fiSaveBinding(t, old.dir, b2)
	writeAllowance(t, old.dir, CapPackages, time.Now())
	cur := newF3Agent(t, b2, old.dir)
	cur.st.startDone.Store(true) // the current agent runs already: its start rule is behind it
	fresh := f3NewID()
	cur.add(t, f3Rec(fresh, cur.bid(), pkgrequest.StateAwaitingApproval, "", now.Add(time.Second)))
	// a third binding's unsent record (an even older parent) is refused by either agent
	other := f3NewID()
	cur.add(t, f3Rec(other, "fedcba9876543210", pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, now.Add(-time.Hour)))

	// planning in the current agent's slot: the stale agent's start does not
	// interrupt it
	planning := f3NewID()
	pr := f3Rec(planning, cur.bid(), pkgrequest.StatePlanning, "", now.Add(-time.Minute))
	pr.ReportedRev = pr.Rev // the new parent heard it
	cur.add(t, pr)

	// the stale agent's first pass (its start rule, then the reports): the
	// current binding's records are not its own to interrupt, refuse or send
	old.pass(t)
	if r := cur.rec(t, planning); r.State != pkgrequest.StatePlanning {
		t.Fatalf("the stale agent's start interrupted the current binding's planning: %s/%s", r.State, r.Reason)
	}
	if r := cur.rec(t, fresh); r.ReportRefused || r.ReportedRev != 0 || r.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("the stale agent touched the current binding's record: %+v", r)
	}
	if !cur.rec(t, other).ReportRefused {
		t.Fatal("a third binding's record was not refused")
	}
	reps, _ := h1.got()
	if slices.ContainsFunc(reps, func(r pkgrequest.Report) bool { return r.RequestID == fresh || r.RequestID == other }) {
		t.Fatalf("the old parent received another binding's request: %+v", reps)
	}
	// the current agent reports it
	cur.pass(t)
	reps, _ = h2.got()
	if len(reps) != 1 || reps[0].RequestID != fresh {
		t.Fatalf("the new parent received %+v", reps)
	}
	if r := cur.rec(t, fresh); r.ReportedRev != r.Rev {
		t.Fatalf("reportedRev %d rev %d", r.ReportedRev, r.Rev)
	}
	if r := cur.rec(t, oldWaiting); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonBindingChanged {
		t.Fatalf("the old binding's open request: %s/%s", r.State, r.Reason)
	}

	// a later change of the current record, then the stale agent passes
	// first: the current agent still reports it
	if err := cur.st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := recordIndex(recs, fresh)
		recs[i].Rev++
		recs[i].State, recs[i].Reason, recs[i].FinishedAt = pkgrequest.StateRejected, "", now
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	old.pass(t)
	cur.pass(t)
	if reps, _ := h2.got(); len(reps) != 2 || reps[1].State != pkgrequest.StateRejected {
		t.Fatalf("the new parent did not hear the reject: %+v", reps)
	}

}

// The old parent revokes the stale agent: Run returns ErrRevoked, and the
// current binding's open request stays (the agent cancels only its own
// binding's records).
func TestF3StaleAgentRevokedCancelsNothingOfTheNewBinding(t *testing.T) {
	h1, old := f3Bound(t)
	h2 := newF3Hub(t)
	b2 := h2.binding()
	fiSaveBinding(t, old.dir, b2)
	writeAllowance(t, old.dir, CapPackages, time.Now())
	cur := newF3Agent(t, b2, old.dir)
	waiting := f3NewID()
	cur.add(t, f3Rec(waiting, cur.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	h1.set(func(h *f3Hub) { h.pingCode = http.StatusUnauthorized })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- old.a.Run(ctx) }()
	select {
	case err := <-done:
		if err != ErrRevoked {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the revoked agent did not stop")
	}
	if r := cur.rec(t, waiting); r.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("the stale agent's revocation cancelled the current binding's request: %s/%s", r.State, r.Reason)
	}
}

// The report loop backs off: a parent that keeps answering 503 is asked
// again after one scan, then after gaps that double up to MaxBackoff, not at
// every scan.
func TestF3ReportBackoff(t *testing.T) {
	h, x := f3Bound(t)
	const every, maxBackoff = 20 * time.Millisecond, 160 * time.Millisecond
	x.a.packagesReportEvery, x.a.MaxBackoff = every, maxBackoff
	x.add(t, f3Rec(f3NewID(), x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	var mu sync.Mutex
	var at []time.Time
	h.set(func(h *f3Hub) {
		h.status = func(pkgrequest.Report) int { return http.StatusServiceUnavailable }
		h.onReport = func(pkgrequest.Report) {
			mu.Lock()
			at = append(at, time.Now())
			mu.Unlock()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		x.a.runPackagesReports(ctx)
	}()
	// Each retry waits its whole backoff after the last answer, so a gap is
	// never shorter than 20, 40, 80, then 160 ms, however slow the machine
	// is. Ten reports take about 1.1 s; gaps that kept doubling past
	// MaxBackoff would take over 10 s.
	const want, limit = 10, 8 * time.Second
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(at)
	}
	for end := time.Now().Add(limit); count() < want && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(at) < want {
		t.Fatalf("%d reports in %v with a parent answering 503, want %d: the backoff passed MaxBackoff", len(at), limit, want)
	}
	backoff := every
	for i := 1; i < len(at); i++ {
		// 1 ms for the clock's resolution
		if gap := at[i].Sub(at[i-1]); gap < backoff-time.Millisecond {
			t.Fatalf("report %d came %v after the one before, want at least %v", i+1, gap, backoff)
		}
		backoff = min(2*backoff, maxBackoff)
	}
}
