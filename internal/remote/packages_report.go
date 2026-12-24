package remote

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The agent's report loop for package requests (admin panel phase F,
// section 8 of the design note). Any process may change a record (the agent,
// `envmgr packages pending`, `envmgr agent deny packages`); only the agent
// talks to the parent. Every pass is a store write (pkgrequest.Store.Update),
// so it runs the sweep of section 3 first: lazy expiry, the binding check
// and the run-lock probe (a running record whose run lock is free becomes
// failed, stopped_unknown).

// packagesAtStart is the agent-start rule of section 3: every planning
// record of this agent's binding becomes failed (plan_interrupted), since no
// planning goroutine survives a stop (the one this agent's slot still runs,
// after a second Run of the same agent, excepted), and the sweep runs (a
// running record with a free run lock becomes stopped_unknown; with a held
// one it stays). A planning record of another binding is the sweep's
// (binding_changed when that binding is not the current one); one of the
// current binding is never touched by an agent that still runs with an older
// binding. A store that does not exist yet is left alone. When the write
// fails, the report loop tries again at each pass until it succeeds once.
func (a *Agent) packagesAtStart(st *PackagesState) {
	if st.startDone.Load() {
		return
	}
	if !packagesStoreExists(st.store) {
		st.startDone.Store(true)
		return
	}
	busy := st.slotID()
	var wrote []pkgrequest.Record
	var interrupted []string
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		interrupted = interrupted[:0]
		for i := range recs {
			if r := &recs[i]; r.State == pkgrequest.StatePlanning && r.BindingID == a.packagesBindingID && r.ID != busy {
				r.Rev++
				r.State, r.Reason, r.FinishedAt = pkgrequest.StateFailed, pkgrequest.ReasonPlanInterrupted, now
				interrupted = append(interrupted, r.ID)
			}
		}
		wrote = recs
		return recs, nil
	})
	if err != nil {
		a.log.Printf("packages: the request store was not checked at agent start: %s", storeTroubleText(err))
		return
	}
	for _, id := range interrupted {
		st.logff("packages request=%s state=%s reason=%s items=0", id[:8], pkgrequest.StateFailed, pkgrequest.ReasonPlanInterrupted)
	}
	st.cancelIfClosed(wrote)
	st.startDone.Store(true)
}

// packagesStoreExists reports whether the store file is there (a store
// without one holds no record, so a pass has nothing to sweep or send and
// writes nothing, not even the lock file).
func packagesStoreExists(s *pkgrequest.Store) bool {
	_, err := os.Lstat(filepath.Join(s.Dir, pkgrequest.StoreFile))
	return err == nil
}

// storeStamp is the store file's size and modification time: a pass runs at
// the next scan when it changed (another process wrote).
type storeStamp struct {
	size int64
	mod  time.Time
}

func stampOf(s *pkgrequest.Store) storeStamp {
	fi, err := os.Stat(filepath.Join(s.Dir, pkgrequest.StoreFile))
	if err != nil {
		return storeStamp{}
	}
	return storeStamp{fi.Size(), fi.ModTime()}
}

// runPackagesReports is the report loop, a goroutine of Agent.Run until ctx
// ends. A pass (packagesReportPass) runs at start, on connect and after this
// agent's own writes (the state's kick), and at every scan
// (packagesReportEvery, default pkgrequest.ReportEvery) when the store file's
// size or modification time changed, while the last pass saw a running
// record (so an approval whose process died becomes stopped_unknown within
// one scan), or when a report is still to be sent and its retry time came
// (network errors and passing answers back off as the agent does, from one
// scan up to MaxBackoff).
func (a *Agent) runPackagesReports(ctx context.Context) {
	st := a.packagesState()
	if st == nil || st.store == nil {
		return
	}
	every := a.packagesReportEvery
	if every <= 0 {
		every = pkgrequest.ReportEvery
	}
	maxBackoff := a.MaxBackoff
	if maxBackoff < every {
		maxBackoff = every
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var (
		stamp    storeStamp
		running  bool
		pending  bool
		backoff  time.Duration
		retryAt  time.Time
		lastFail string
	)
	pass := func() {
		p := a.packagesReportPass(ctx, st)
		stamp, running, pending = p.stamp, p.running, p.pending
		if p.failure != "" && p.failure != lastFail {
			a.log.Printf("packages: %s", p.failure)
		}
		lastFail = p.failure
		if p.retry {
			if backoff = 2 * backoff; backoff < every {
				backoff = every
			} else if backoff > maxBackoff {
				backoff = maxBackoff
			}
			retryAt = time.Now().Add(backoff)
		} else {
			backoff, retryAt = 0, time.Time{}
		}
	}
	pass()
	for {
		select {
		case <-ctx.Done():
			return
		case <-st.kick:
			pass()
		case <-tick.C:
			if running || stampOf(st.store) != stamp || !st.startDone.Load() || pending && !time.Now().Before(retryAt) {
				pass()
			}
		}
	}
}

// reportPass is what one pass found: a running record, a report still to
// send, whether to back off, a store failure to log (a fixed text), and the
// store file as the pass collected from it: a write after that, by another
// process or by the pass itself, makes the next scan run a pass.
type reportPass struct {
	stamp                   storeStamp
	running, pending, retry bool
	failure                 string
}

// packagesReportPass is one pass of the report loop: the agent-start rule
// while it has not run, then a store write that sweeps and collects the
// reports of this agent's binding above their reportedRev, oldest first;
// then one POST per report to PathPackagesReport, each validated first
// (pkgrequest.ValidateReport). In the same write, a record whose report is
// unsent and whose binding is neither this agent's nor the current one (the
// binding the sweep saw in parent.json) is marked reportRefused, with no
// network call: a new parent never receives another parent's requests. A
// record of the current binding, when this agent still runs with an older
// one (an agent left running after `join --force`), is left alone: the
// current binding's agent reports it. A 204 raises reportedRev to the sent
// rev and, for a final state after a run, marks the inventory dirty (only a
// 204: any other 2xx is retried like a 503); a 400,
// 404 or 409 marks the record reportRefused (logged with the status) and
// stops resending it; a 401 (the poll loop checks for a revocation), a 503,
// any other answer or a network error ends the pass, to be retried.
//
// The same write first makes failed (plan_failed) the requests whose plan
// outcome the planning goroutine could not store (PackagesState.lost) while
// they are still planning; their reports go out in this pass.
func (a *Agent) packagesReportPass(ctx context.Context, st *PackagesState) reportPass {
	var p reportPass
	a.packagesAtStart(st)
	p.stamp = stampOf(st.store)
	if !packagesStoreExists(st.store) {
		return p
	}
	// the store as it is, but keeping the binding id its sweep used (read
	// with no lock held, as Update does)
	cur := ""
	swept := *st.store
	if inner := st.store.BindingID; inner != nil {
		swept.BindingID = func() (string, error) {
			id, err := inner()
			cur = id
			return id, err
		}
	}
	var send []pkgrequest.Report
	var wrote []pkgrequest.Record
	var failed []string
	lost := st.lostIDs()
	err := swept.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		p.stamp = stampOf(st.store) // under the store lock: nobody writes now
		send = send[:0]
		failed = failLost(recs, lost, a.packagesBindingID, now)
		for i := range recs {
			r := &recs[i]
			if r.State == pkgrequest.StateRunning {
				p.running = true
			}
			switch {
			case r.ReportRefused || r.Rev <= r.ReportedRev:
			case r.BindingID == a.packagesBindingID:
				send = append(send, r.Report())
			case r.BindingID != cur:
				r.ReportRefused = true
			}
		}
		wrote = recs
		return recs, nil
	})
	if err != nil {
		p.failure = "the request store was not checked: " + storeTroubleText(err)
		p.pending, p.retry = true, true
		return p
	}
	st.forgetLost(lost)
	for _, id := range failed {
		st.logff("packages request=%s state=%s reason=%s items=0", id[:8], pkgrequest.StateFailed, pkgrequest.ReasonPlanFailed)
	}
	st.cancelIfClosed(wrote)
	for _, rep := range send {
		if ctx.Err() != nil {
			p.pending = true
			return p
		}
		if pkgrequest.ValidateReport(rep, nil) != nil {
			if !a.packagesReportRefused(st, rep.RequestID, "not valid") {
				p.pending, p.retry = true, true
			}
			continue
		}
		code, err := doJSON(ctx, a.http, http.MethodPost, a.url(PathPackagesReport), a.b.Credential, rep, nil)
		switch status := StatusOf(err); {
		case err == nil && code == http.StatusNoContent:
			if !a.packagesReported(st, rep) {
				p.pending, p.retry = true, true
			}
		case err == nil:
			// Another 2xx than the route's 204 (something else between this
			// machine and its parent answered): not taken, sent again later.
			p.failure = "the parent did not confirm a package request report"
			p.pending, p.retry = true, true
			return p
		case status == http.StatusBadRequest, status == http.StatusNotFound, status == http.StatusConflict:
			if !a.packagesReportRefused(st, rep.RequestID, http.StatusText(status)) {
				p.pending, p.retry = true, true
			}
		default:
			p.pending, p.retry = true, true
			return p
		}
	}
	return p
}

// packagesReported records that the parent took rep (204): reportedRev is
// raised to rep.Rev (never lowered); a final state after a run (approved)
// marks the inventory dirty, so the parent's copy of this machine follows
// what was installed. Nothing else (a reject, an expiry, a cancel, a changed
// plan, a plan with no step, a job's answer) marks it. false means the store
// did not record it: the report is sent again (the parent answers an exact
// repeat 204), or an approval here would keep waiting for it.
func (a *Agent) packagesReported(st *PackagesState, rep pkgrequest.Report) bool {
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		if i := recordIndex(recs, rep.RequestID); i >= 0 && recs[i].ReportedRev < rep.Rev && rep.Rev <= recs[i].Rev {
			recs[i].ReportedRev = rep.Rev
		}
		return recs, nil
	})
	if err != nil {
		a.log.Printf("packages request=%s: the parent took the report, but the store did not record it: %s", rep.RequestID[:8], storeTroubleText(err))
	}
	if pkgrequest.IsFinal(rep.State) && rep.Approved && HasCap(a.b.Caps, CapInventory) {
		a.MarkInventoryDirty()
	}
	return err == nil
}

// packagesReportRefused marks the record id reportRefused: the parent
// refused its report (why: a status text, or "not valid" when this machine
// did not send it), so it is never sent again. false means the store did not
// record that.
func (a *Agent) packagesReportRefused(st *PackagesState, id, why string) bool {
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		if i := recordIndex(recs, id); i >= 0 {
			recs[i].ReportRefused = true
		}
		return recs, nil
	})
	a.log.Printf("packages request=%s: report refused (%s); not sent again", id[:8], why)
	if err != nil {
		a.log.Printf("packages request=%s: the refusal was not recorded: %s", id[:8], storeTroubleText(err))
	}
	return err == nil
}

// packagesCancelOpen cancels, with reason (grant_removed or revoked), every
// open request of this agent's binding that is not running, in one store
// write (under the store lock, after the sweep; the binding lock is never
// held here), stops the planning of one it closed and wakes the report loop.
// It returns how many it cancelled. Records of another binding are never
// touched: an agent left running with an older binding after `join --force`
// (revoked by its parent, or narrowing its allowances) cancels nothing of the
// current binding, and its own binding's open records were already closed
// (binding_changed) by the sweep.
func (a *Agent) packagesCancelOpen(reason string) int {
	st := a.packagesState()
	if st == nil || st.store == nil || !packagesStoreExists(st.store) {
		return 0
	}
	n, err := cancelOpenOf(st.store, a.packagesBindingID, reason)
	if err != nil {
		a.log.Printf("packages: open requests were not cancelled (%s): %s", reason, storeTroubleText(err))
		return 0
	}
	st.afterWrite()
	if n > 0 {
		a.log.Printf("packages: cancelled %d open request(s) (%s)", n, reason)
	}
	return n
}

// cancelOpenOf cancels, with reason (grant_removed, revoked or left), the
// open records of binding bid that are not running, in one Update of s
// (after its sweep), and returns how many. A running record is never stopped
// from here.
func cancelOpenOf(s *pkgrequest.Store, bid, reason string) (int, error) {
	switch reason {
	case pkgrequest.ReasonGrantRemoved, pkgrequest.ReasonRevoked, pkgrequest.ReasonLeft:
	default:
		return 0, errors.New("remote: open requests are cancelled for grant_removed, revoked or left only")
	}
	n := 0
	err := s.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		n = 0
		for i := range recs {
			r := &recs[i]
			if r.BindingID == bid && (r.State == pkgrequest.StatePlanning || r.State == pkgrequest.StateAwaitingApproval) {
				r.State, r.Reason, r.FinishedAt = pkgrequest.StateCancelled, reason, now
				r.Rev++
				n++
			}
		}
		return recs, nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// cancelLeft cancels (left) the open requests that are not running of the
// binding bid that RemoveBinding just removed from the agent folder dir. It
// runs after the binding lock was released, and only when the removal
// happened. Its store sweeps as if bid were still bound while parent.json is
// absent, so those records end as left rather than binding_changed; when a
// new binding appeared meanwhile (a join right after the leave), the sweep
// uses that one and closes them binding_changed, and nothing of the new
// binding is touched. A folder without a store has nothing to cancel.
func cancelLeft(dir, bid string) (int, error) {
	if bid == "" {
		return 0, nil
	}
	s := PackagesStore(dir)
	if !packagesStoreExists(s) {
		return 0, nil
	}
	s.BindingID = func() (string, error) {
		cur, err := CurrentBindingID(dir)
		if err != nil || cur != "" {
			return cur, err
		}
		return bid, nil
	}
	return cancelOpenOf(s, bid, pkgrequest.ReasonLeft)
}
