package remote

import (
	"context"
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
// record becomes failed (plan_interrupted), since no planning goroutine
// survives a stop (the one this agent's slot still runs, after a second Run
// of the same agent, excepted), and the sweep runs (a running record with a
// free run lock becomes stopped_unknown; with a held one it stays). A store
// that does not exist yet is left alone. When the write fails, the report
// loop tries again at each pass until it succeeds once.
func (a *Agent) packagesAtStart(st *PackagesState) {
	if st.startDone {
		return
	}
	if !packagesStoreExists(st.store) {
		st.startDone = true
		return
	}
	busy := st.slotID()
	var wrote []pkgrequest.Record
	var interrupted []string
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		interrupted = interrupted[:0]
		for i := range recs {
			if r := &recs[i]; r.State == pkgrequest.StatePlanning && r.ID != busy {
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
	st.startDone = true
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
		stamp, running, pending = stampOf(st.store), p.running, p.pending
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
			if running || stampOf(st.store) != stamp || !st.startDone || pending && !time.Now().Before(retryAt) {
				pass()
			}
		}
	}
}

// reportPass is what one pass found: a running record, a report still to
// send, whether to back off, and a store failure to log (a fixed text).
type reportPass struct {
	running, pending, retry bool
	failure                 string
}

// packagesReportPass is one pass of the report loop: the agent-start rule
// while it has not run, then a store write that sweeps, marks every record
// of another binding whose report is unsent reportRefused (no network call:
// a new parent never receives another parent's requests) and collects the
// reports of this agent's binding above their reportedRev, oldest first; then
// one POST per report to PathPackagesReport, each validated first
// (pkgrequest.ValidateReport). A 204 raises reportedRev to the sent rev and,
// for a final state after a run, marks the inventory dirty; a 400, 404 or
// 409 marks the record reportRefused (logged with the status) and stops
// resending it; a 401 (the poll loop checks for a revocation), a 503, any
// other answer or a network error ends the pass, to be retried.
func (a *Agent) packagesReportPass(ctx context.Context, st *PackagesState) reportPass {
	var p reportPass
	a.packagesAtStart(st)
	if !packagesStoreExists(st.store) {
		return p
	}
	var send []pkgrequest.Report
	var wrote []pkgrequest.Record
	err := st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		send = send[:0]
		for i := range recs {
			r := &recs[i]
			if r.State == pkgrequest.StateRunning {
				p.running = true
			}
			if r.ReportRefused || r.Rev <= r.ReportedRev {
				continue
			}
			if r.BindingID != a.packagesBindingID {
				r.ReportRefused = true
				continue
			}
			send = append(send, r.Report())
		}
		wrote = recs
		return recs, nil
	})
	if err != nil {
		p.failure = "the request store was not checked: " + storeTroubleText(err)
		p.pending, p.retry = true, true
		return p
	}
	st.cancelIfClosed(wrote)
	for _, rep := range send {
		if ctx.Err() != nil {
			p.pending = true
			return p
		}
		if pkgrequest.ValidateReport(rep, nil) != nil {
			a.packagesReportRefused(st, rep.RequestID, "not valid")
			continue
		}
		_, err := doJSON(ctx, a.http, http.MethodPost, a.url(PathPackagesReport), a.b.Credential, rep, nil)
		switch status := StatusOf(err); {
		case err == nil:
			a.packagesReported(st, rep)
		case status == http.StatusBadRequest, status == http.StatusNotFound, status == http.StatusConflict:
			a.packagesReportRefused(st, rep.RequestID, http.StatusText(status))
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
// plan, a plan with no step, a job's answer) marks it.
func (a *Agent) packagesReported(st *PackagesState, rep pkgrequest.Report) {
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
}

// packagesReportRefused marks the record id reportRefused: the parent
// refused its report (why: a status text, or "not valid" when this machine
// did not send it), so it is never sent again.
func (a *Agent) packagesReportRefused(st *PackagesState, id, why string) {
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
}

// packagesCancelOpen cancels, with reason (grant_removed, revoked or left),
// every open request of this machine that is not running, through
// Store.CancelOpen (under the store lock, after the sweep; the binding lock
// is never held here), stops the planning of one it closed and wakes the
// report loop. It returns how many it cancelled.
func (a *Agent) packagesCancelOpen(reason string) int {
	st := a.packagesState()
	if st == nil || st.store == nil || !packagesStoreExists(st.store) {
		return 0
	}
	n, err := st.store.CancelOpen(reason)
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

// cancelOpenIn cancels the open requests that are not running in the agent
// folder dir with reason, as packagesCancelOpen does, for a caller without a
// running agent (RemoveBinding). It never holds the binding lock. A folder
// without a store has nothing to cancel.
func cancelOpenIn(dir, reason string) (int, error) {
	s := PackagesStore(dir)
	if !packagesStoreExists(s) {
		return 0, nil
	}
	return s.CancelOpen(reason)
}
