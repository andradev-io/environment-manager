package remote

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The hub's relay of package requests (phase F, sections 3, 4 and 6; test
// groups 3, 5, 6 and 9, hub side): the grant check, the role, one open
// request per machine, the daily rate, the overdue rule, the two-phase timer
// and what each outcome leaves in the mirror.

// Without the packages mirror the hub refuses options and request before
// anything is queued or stored (403 not_granted at the web layer): the
// child receives no job. A cancel needs no grant.
func TestF4GrantCheckOnTheHub(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true}) // dotfiles only
	d.connect()
	// a refusal is at once: a relay that waited would time out here
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := d.h.Relay(ctx, "kid", Job{Op: OpPackagesOptions}); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("options: %v", err)
	}
	if _, _, err := d.h.SendPackagesRequest(ctx, "kid", groups("base"), nil); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("request: %v", err)
	}
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("send check: %v", err)
	}
	if err := d.h.CheckPackagesDraft("kid", "tok1", nil); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("draft check: %v", err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("draft: %v", err)
	}
	if n := len(d.conn(t).queue); n != 0 || d.pendingJobs() != 0 {
		t.Fatalf("%d jobs queued, %d pending", n, d.pendingJobs())
	}
	if recs := d.mirrorRecords(t); len(recs) != 0 || d.mirrorSends(t) != 0 {
		t.Fatalf("stored: %+v", recs)
	}
	// grantRefusal: options and request need the mirror, cancel never does
	rec, _ := d.st.Agent("kid")
	for op, want := range map[string]error{OpPackagesOptions: ErrAgentNoPackages, OpPackagesRequest: ErrAgentNoPackages, OpPackagesCancel: nil} {
		if err := grantRefusal(rec, pkgJob(op)); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Fatalf("%s: %v, want %v", op, err, want)
		}
	}
	// a cancel is queued without the grant
	ch, _, _ := d.pkgQueued(t, context.Background(), pkgJob(OpPackagesCancel))
	pj := d.take(t)
	if code := d.answer(pj.job.ID, pkgOKAnswer(pj.job)); code != http.StatusNoContent {
		t.Fatalf("cancel answer: %d", code)
	}
	if r := got(t, ch); r.err != nil || !r.res.OK {
		t.Fatalf("cancel: %+v %v", r.res, r.err)
	}
	// with the packages mirror, options goes through
	if err := d.st.SetLocalCap(d.rec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	if r := d.roundTrip(t, Job{Op: OpPackagesOptions}, pkgOKAnswer(Job{Op: OpPackagesOptions})); r.err != nil || !r.res.OK {
		t.Fatalf("options with the grant: %+v %v", r.res, r.err)
	}
}

// A grant removed while a request waits in the queue stops it on the hub:
// the poll refuses it, the relay answers ErrAgentNoPackages, the record is
// deleted and its send taken back; the child never sees it.
func TestF4GrantRemovedWhileQueued(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	d.waitTimer(t, n0, dotfilesQueueWait)
	if recs := d.mirrorRecords(t); len(recs) != 1 || recs[0].State != pkgrequest.StateRequested {
		t.Fatalf("before the poll: %+v", recs)
	}
	if err := d.st.RemoveAgentCap("kid", CapPackages); err != nil {
		t.Fatal(err)
	}
	pj := <-d.conn(t).queue
	cur, _ := d.st.Agent("kid")
	if err := grantRefusal(cur, pj.job); !errors.Is(err, ErrAgentNoPackages) {
		t.Fatalf("poll check: %v", err)
	}
	d.h.refuseQueued(pj, ErrAgentNoPackages) // what poll does
	s := gotSent(t, ch)
	if !errors.Is(s.err, ErrAgentNoPackages) || s.view.ID != "" {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	if recs := d.mirrorRecords(t); len(recs) != 0 || d.mirrorSends(t) != 0 {
		t.Fatalf("the record stayed: %+v", recs)
	}
}

// A read-only binding refuses request on the hub (ErrAgentReadOnly: 403
// read_only) and allows options and cancel.
func TestF4ReadOnlyRole(t *testing.T) {
	d := newPkgHub(t, dfOpts{role: RoleReadOnly})
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, ErrAgentReadOnly) {
		t.Fatalf("request: %v", err)
	}
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrAgentReadOnly) {
		t.Fatalf("send check: %v", err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); !errors.Is(err, ErrAgentReadOnly) {
		t.Fatalf("draft: %v", err)
	}
	if _, _, err := d.h.relayJob(f4Ctx(t), "kid", pkgJob(OpPackagesRequest)); !errors.Is(err, ErrAgentReadOnly) {
		t.Fatalf("relay: %v", err)
	}
	if len(d.mirrorRecords(t)) != 0 {
		t.Fatal("a read-only refusal stored a record")
	}
	for _, op := range []string{OpPackagesOptions, OpPackagesCancel} {
		job := pkgJob(op)
		if r := d.roundTrip(t, job, pkgOKAnswer(job)); r.err != nil || !r.res.OK {
			t.Fatalf("%s on a read-only binding: %+v %v", op, r.res, r.err)
		}
	}
}

// Relay never sends packages.request: only the request methods do, with
// their mirror record.
func TestF4RelayRefusesARawRequest(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	if _, err := d.h.Relay(f4Ctx(t), "kid", pkgJob(OpPackagesRequest)); !errors.Is(err, errPackagesRequestRelay) {
		t.Fatalf("raw request: %v", err)
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 {
		t.Fatal("a raw request was queued")
	}
}

// A request the machine takes moves to planning; its id is the hub's, 32
// hex; requestedBy is admin; the child is sent names only.
func TestF4SendMovesToPlanning(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	s, job := d.sendAnswered(t, pkgrequest.Spec{Names: []string{"git"}}, pkgOKAnswer)
	if s.err != nil || !s.res.OK {
		t.Fatalf("send: %+v %v", s.res, s.err)
	}
	v := s.view
	if !pkgrequest.ValidRequestID(v.ID) || v.ID != job.Args.RequestID || v.State != pkgrequest.StatePlanning || v.Machine != "kid" ||
		v.RequestedBy != pkgrequest.RequestedByAdmin || v.DraftedBy != "" || v.Unconfirmed || v.Overdue || v.Message != pkgrequest.Message(pkgrequest.StatePlanning, "") {
		t.Fatalf("view: %+v", v)
	}
	if job.Args.RequestedBy != pkgrequest.RequestedByAdmin || len(job.Args.PackageNames) != 1 || job.Args.PackageGroups != nil {
		t.Fatalf("job: %+v", job.Args)
	}
	if d.mirrorSends(t) != 1 {
		t.Fatal("the send was not counted")
	}
	wantPkgEvents(t, d.n) // an answer fires nothing
}

// A child refusal deletes the record (the machine stored nothing); the send
// still counts. The fixed text replaces the child's.
func TestF4ChildRefusalDeletesTheRecord(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	s, _ := d.sendAnswered(t, groups("base"), func(Job) Result { return Result{Code: CodeUnknownGroup, Error: f4Sentinel} })
	if s.err != nil || s.res.OK || s.res.Code != CodeUnknownGroup || s.res.Error != pkgrequest.ErrorText(CodeUnknownGroup) || s.view.ID != "" {
		t.Fatalf("send: %+v %+v %v", s.view, s.res, s.err)
	}
	if len(d.mirrorRecords(t)) != 0 || d.mirrorSends(t) != 1 {
		t.Fatalf("records %d, sends %d", len(d.mirrorRecords(t)), d.mirrorSends(t))
	}
	// an older child: unknown operation, the record goes too
	s, _ = d.sendAnswered(t, groups("base"), func(Job) Result { return Result{Error: `unknown operation "packages.request"`} })
	if s.err != nil || s.res.Code != CodeUnknownOperation || len(d.mirrorRecords(t)) != 0 {
		t.Fatalf("older child: %+v %v", s.res, s.err)
	}
	d.noPkgChildText(t, f4Sentinel)
}

// One open request per machine: requested (unconfirmed included), planning,
// awaiting_approval and running count; a final record does not; an overdue
// one (25 hours without news) does not.
func TestF4OneOpenRequestPerMachine(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("check while planning: %v", err)
	}
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, ErrPackagesRequestOpen) || PackagesErrorCode(err) != pkgrequest.CodeRequestOpen {
		t.Fatalf("second send: %v", err)
	}
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusNoContent)
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("check while running: %v", err)
	}
	// 24 h 59 min after the last report: still open; 25 h and a bit: overdue
	d.clock.add(pkgrequest.OverdueAfter - time.Minute)
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("check before overdue: %v", err)
	}
	d.clock.add(2 * time.Minute)
	if v := d.view(t, id); !v.Overdue || v.State != pkgrequest.StateRunning {
		t.Fatalf("not overdue: %+v", v)
	}
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("check after overdue: %v", err)
	}
	// a late report clears the overdue display
	d.mustReport(t, rep(id, 3, pkgrequest.StateFinished, "", true, f4Plan(), f4Result(0)), http.StatusNoContent)
	if v := d.view(t, id); v.Overdue || v.State != pkgrequest.StateFinished {
		t.Fatalf("after the report: %+v", v)
	}
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("check after the end: %v", err)
	}
}

// A request whose relay never answered (a timeout after delivery) counts
// from its creation: it stays open for 25 hours, then frees the machine.
func TestF4OverdueFromCreatedAtWithoutAnswer(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	_, qi := d.waitTimer(t, n0, dotfilesQueueWait)
	d.take(t)
	run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(OpPackagesRequest))
	d.clock.add(time.Hour) // the relay's answer never came
	d.ft.fire(run)
	s := gotSent(t, ch)
	if !errors.Is(s.err, ErrRelayTimeout) || errors.Is(s.err, ErrRelayNoAnswer) {
		t.Fatalf("send: %v", s.err)
	}
	created := s.view.CreatedAt
	if !s.view.Unconfirmed || s.view.State != pkgrequest.StateRequested || !s.view.LastHeardAt.Equal(created) {
		t.Fatalf("view: %+v", s.view)
	}
	d.clock.add(pkgrequest.OverdueAfter - time.Hour - time.Second) // 25 h - 1 s after creation
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("before 25 h: %v", err)
	}
	d.clock.add(2 * time.Second)
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("after 25 h: %v", err)
	}
}

// The overdue clock counts from lastHeardAt, the later of the send, the
// machine's answer and its last report, not from the creation: an answer an
// hour after the send and a later report each restart the 25 hours.
func TestF4OverdueCountsFromTheLastNews(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	created := d.clock.Now().UTC()
	d.clock.add(time.Hour) // the answer comes an hour after the send
	if code := d.answer(pj.job.ID, pkgOKAnswer(pj.job)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	s := gotSent(t, ch)
	if s.err != nil || s.view.State != pkgrequest.StatePlanning || !s.view.CreatedAt.Equal(created) {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	id := s.view.ID
	open := func(when string, want bool) {
		t.Helper()
		err := d.h.CheckPackagesSend("kid", nil)
		if v := d.view(t, id); v.Overdue == want {
			t.Fatalf("%s: overdue %v, want %v (%+v)", when, v.Overdue, !want, v)
		}
		if want && !errors.Is(err, ErrPackagesRequestOpen) || !want && err != nil {
			t.Fatalf("%s: check %v", when, err)
		}
	}
	// 25 h and 30 min after the creation, 24 h 30 min after the answer
	d.clock.add(pkgrequest.OverdueAfter - time.Hour + 30*time.Minute)
	if d.clock.Now().UTC().Sub(created) != pkgrequest.OverdueAfter+30*time.Minute {
		t.Fatal("clock arithmetic")
	}
	open("25 h 30 min after the creation", true)

	// a report restarts the clock: 49 h 30 min after the creation the
	// request is still open, overdue only 25 h after the report
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	reported := d.clock.Now().UTC()
	d.clock.add(pkgrequest.OverdueAfter - time.Minute)
	open("24 h 59 min after the report", true)
	d.clock.add(2 * time.Minute)
	open("25 h 1 min after the report", false)
	if v := d.view(t, id); !v.LastHeardAt.Equal(reported) || v.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("view: %+v", v)
	}
}

// At most pkgrequest.MaxPerDay requests are sent to a machine in any 24
// hours, refused ones included; a request that never reached the machine
// does not count. After the window, the machine takes requests again.
func TestF4DailyRate(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	refuse := func(Job) Result { return Result{Code: CodeUnknownGroup} }
	for i := 0; i < pkgrequest.MaxPerDay; i++ {
		if s, _ := d.sendAnswered(t, groups("base"), refuse); s.err != nil || s.res.Code != CodeUnknownGroup {
			t.Fatalf("send %d: %+v %v", i, s.res, s.err)
		}
		d.clock.add(time.Minute)
	}
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRateLimited) {
		t.Fatalf("check at the rate: %v", err)
	}
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, ErrPackagesRateLimited) || PackagesErrorCode(err) != pkgrequest.CodeRateLimited {
		t.Fatalf("send at the rate: %v", err)
	}
	// the first send leaves the window
	d.clock.add(pkgrequest.RateWindow - time.Duration(pkgrequest.MaxPerDay-1)*time.Minute)
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

// An undelivered request is not counted: offline, busy and not delivered
// give the send back.
func TestF4UndeliveredSendIsNotCounted(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	queue, _ := d.waitTimer(t, n0, dotfilesQueueWait)
	d.ft.fire(queue)
	if s := gotSent(t, ch); !errors.Is(s.err, ErrNotDelivered) {
		t.Fatalf("send: %v", s.err)
	}
	if len(d.mirrorRecords(t)) != 0 || d.mirrorSends(t) != 0 {
		t.Fatal("an undelivered request stayed counted")
	}
	// offline: nothing queued, nothing kept
	d2 := newDotfilesHub(t, dfOpts{})
	if err := d2.st.SetLocalCap(d2.rec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d2.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("offline: %v", err)
	}
	if len(d2.mirrorRecords(t)) != 0 || d2.mirrorSends(t) != 0 {
		t.Fatal("an offline send stayed")
	}
}

// Test group 9, timers: a request no poll takes within the queue wait
// answers ErrNotDelivered (504 not_delivered), the record is deleted, and the
// child's next poll finds nothing.
func TestF4NotDeliveredDeletesTheRecord(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	queue, _ := d.waitTimer(t, n0, dotfilesQueueWait)
	d.ft.fire(queue)
	s := gotSent(t, ch)
	if !errors.Is(s.err, ErrNotDelivered) || s.view.ID != "" {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	pj := <-d.conn(t).queue
	if d.h.stillPending(pj) || d.h.markDelivered(pj) {
		t.Fatal("the withdrawn request was handed to the child")
	}
	if len(d.mirrorRecords(t)) != 0 {
		t.Fatal("the record of an undelivered request stayed")
	}
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("the machine is not free: %v", err)
	}
	wantPkgEvents(t, d.n)
	wantEvents(t, d.n, "kid", "machine.online")
}

// Test group 9, timers: a request the child takes and never answers gives
// ErrRelayTimeout (504 timeout) after the run timeout counted from delivery;
// the record stays requested and unconfirmed, no event fires, and a later
// report completes it.
func TestF4TimeoutAfterDeliveryLeavesUnconfirmed(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	_, qi := d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(OpPackagesRequest))
	stillWaitingSent(t, ch)
	d.ft.fire(run)
	s := gotSent(t, ch)
	if !errors.Is(s.err, ErrRelayTimeout) || s.view.State != pkgrequest.StateRequested || !s.view.Unconfirmed {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	id := pj.job.Args.RequestID
	if code := d.answer(pj.job.ID, pkgOKAnswer(pj.job)); code != http.StatusNotFound {
		t.Fatalf("late answer: %d", code)
	}
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("an unconfirmed request does not hold the machine: %v", err)
	}
	wantPkgEvents(t, d.n)
	wantEvents(t, d.n, "kid", "machine.online")

	d.mustReport(t, rep(id, 1, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 2, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	if v := d.view(t, id); v.Unconfirmed || v.State != pkgrequest.StateAwaitingApproval || v.Plan == nil || v.Plan.PlanID != f4PlanID {
		t.Fatalf("after the reports: %+v", v)
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")
}

func stillWaitingSent(t *testing.T, ch <-chan sentRequest) {
	t.Helper()
	select {
	case s := <-ch:
		t.Fatalf("the send returned early: %+v %v", s.view, s.err)
	case <-time.After(50 * time.Millisecond):
	}
}

// A caller that leaves after delivery leaves the record unconfirmed; one
// that leaves before delivery leaves nothing.
func TestF4CallerLeaves(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	ctx, cancel := context.WithCancel(context.Background())
	n0 := d.timerCount()
	ch := d.sendAsync(ctx, groups("base"))
	d.waitTimer(t, n0, dotfilesQueueWait)
	cancel()
	if s := gotSent(t, ch); !errors.Is(s.err, context.Canceled) {
		t.Fatalf("before delivery: %v", s.err)
	}
	if len(d.mirrorRecords(t)) != 0 || d.mirrorSends(t) != 0 {
		t.Fatal("a request withdrawn before delivery stayed")
	}
	<-d.conn(t).queue // the withdrawn job

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	n0 = d.timerCount()
	ch = d.sendAsync(ctx, groups("base"))
	_, qi := d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	d.waitTimer(t, qi+1, packagesRunTimeout(OpPackagesRequest))
	cancel()
	s := gotSent(t, ch)
	if !errors.Is(s.err, context.Canceled) || s.view.State != pkgrequest.StateRequested || !s.view.Unconfirmed {
		t.Fatalf("after delivery: %+v %v", s.view, s.err)
	}
	// the answer that comes later still settles it
	if code := d.answer(pj.job.ID, pkgOKAnswer(pj.job)); code != http.StatusNoContent {
		t.Fatalf("answer after the caller left: %d", code)
	}
	if v := d.view(t, pj.job.Args.RequestID); v.State != pkgrequest.StatePlanning || v.Unconfirmed {
		t.Fatalf("after the late answer: %+v", v)
	}
}

// Test group 9, busy: while a dotfiles job runs on the machine, a request
// is refused at once (409 busy) and nothing is kept; so are options and
// cancel.
func TestF4BusyBehindADotfilesJob(t *testing.T) {
	d := newPkgHub(t, dfOpts{mirror: true})
	dch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	dpj := d.take(t)
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, ErrDotfilesBusy) || !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("request: %v", err)
	}
	if len(d.mirrorRecords(t)) != 0 || d.mirrorSends(t) != 0 {
		t.Fatal("a busy refusal kept a record")
	}
	d.pkgBusyNow(t, Job{Op: OpPackagesOptions})
	d.pkgBusyNow(t, pkgJob(OpPackagesCancel))
	if code := d.answer(dpj.job.ID, goodAnswer(OpDotfilesStatus)); code != http.StatusNoContent {
		t.Fatalf("dotfiles answer: %d", code)
	}
	got(t, dch)
	d.sendPlanning(t, groups("base"))
}

// Hub start: every requested record becomes unconfirmed; others are left
// alone. A cancel answered unknown_request then closes it (not_at_machine)
// and frees the machine at once, with no event.
func TestF4HubStartAndNotAtMachine(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	planning := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(planning, 1, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, false, nil, nil), http.StatusNoContent)
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	_, qi := d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	id := pj.job.Args.RequestID
	run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(OpPackagesRequest))
	d.ft.fire(run)
	gotSent(t, ch)
	// a hub that stopped before its relay ended left the record requested
	// without the flag: put it back that way
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range m.Machines["kid"].Records {
		r.Unconfirmed = false
	}
	if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
		t.Fatal(err)
	}

	h2, err := NewHub(HubConfig{State: d.st, Notifier: d.n, afterFunc: d.ft.afterFunc, now: d.clock.Now, OfflineAfter: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	// StartHub marks them once its listeners are bound
	// (TestFXHubStartMarksOnlyAfterTheListenersBind); this hub is made
	// without listeners, so the test runs that step itself.
	if err := d.st.packagesHubStart(); err != nil {
		t.Fatal(err)
	}
	for _, r := range d.mirrorRecords(t) {
		want := r.ID == id
		if r.Unconfirmed != want {
			t.Fatalf("after the restart %s %s unconfirmed=%v", r.ID, r.State, r.Unconfirmed)
		}
	}
	d.h = h2
	d.connect()
	if err := d.h.CheckPackagesSend("kid", nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("an unconfirmed request does not hold the machine: %v", err)
	}
	evs := len(d.n.all())
	cch := make(chan sentRequest, 1)
	go func() {
		v, res, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", id, nil)
		cch <- sentRequest{v, res, err}
	}()
	cpj := d.take(t)
	if cpj.job.Op != OpPackagesCancel || cpj.job.Args.RequestID != id {
		t.Fatalf("relayed %+v", cpj.job)
	}
	if code := d.answer(cpj.job.ID, Result{Code: CodeUnknownRequest, Error: f4Sentinel}); code != http.StatusNoContent {
		t.Fatalf("cancel answer: %d", code)
	}
	c := gotSent(t, cch)
	if c.err != nil || c.res.Code != CodeUnknownRequest || c.view.State != pkgrequest.StateCancelled || c.view.Reason != pkgrequest.ReasonNotAtMachine || c.view.Unconfirmed {
		t.Fatalf("cancel: %+v %+v %v", c.view, c.res, c.err)
	}
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("the machine is not free: %v", err)
	}
	if got := d.n.all()[evs:]; len(got) != 0 {
		t.Fatalf("not_at_machine fired %+v", got)
	}
	// a late report of it is refused: the record has ended on the hub
	d.mustReport(t, rep(id, 1, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusConflict)
	d.noPkgChildText(t, f4Sentinel)
}

// Cancel on the hub: held becomes cancelled at once with nothing relayed;
// planning relays and answers the child's state; running and final are
// refused with nothing relayed; an unknown id is not found.
func TestF4Cancel(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	cch := make(chan sentRequest, 1)
	go func() {
		v, res, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", id, nil)
		cch <- sentRequest{v, res, err}
	}()
	pj := d.take(t)
	if code := d.answer(pj.job.ID, pkgOKAnswer(pj.job)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	c := gotSent(t, cch)
	if c.err != nil || !c.res.OK || c.res.Packages.State != pkgrequest.StateCancelled || c.view.State != pkgrequest.StatePlanning {
		t.Fatalf("cancel: %+v %+v %v", c.view, c.res, c.err)
	}
	wantPkgEvents(t, d.n) // the mirror follows the report, not the answer
	d.mustReport(t, rep(id, 1, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, false, nil, nil), http.StatusNoContent)
	wantPkgEvents(t, d.n, "packages.failed:cancelled")
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", id, nil); !errors.Is(err, ErrPackagesRequestFinal) {
		t.Fatalf("cancel of a final request: %v", err)
	}
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", "ffffffffffffffffffffffffffffffff", nil); !errors.Is(err, ErrPackagesRequestNotFound) {
		t.Fatalf("cancel of an unknown request: %v", err)
	}
	run := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(run, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, rep(run, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusNoContent)
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", run, nil); !errors.Is(err, ErrPackagesRunning) || PackagesErrorCode(err) != pkgrequest.CodeRunning {
		t.Fatalf("cancel of a running request: %v", err)
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 {
		t.Fatal("a refused cancel was relayed")
	}
	// an offline machine: the relay's own error, the record unchanged
	d.mustReport(t, rep(run, 3, pkgrequest.StateFinished, "", true, f4Plan(), f4Result(0)), http.StatusNoContent)
	open := d.sendPlanning(t, groups("base"))
	d.h.pollEnds("kid", d.conn(t))
	d.clock.add(time.Minute)
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", open, nil); !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("cancel on an offline machine: %v", err)
	}
	if v := d.view(t, open); v.State != pkgrequest.StatePlanning {
		t.Fatalf("after the offline cancel: %+v", v)
	}
}
