package remote

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Fix round FX-R of phase F, the hub side (section 3, 8 and 11; test groups
// 5 and 7): a relay answer never moves a record back, the list keeps every
// open request, the per-machine report budget, and the hub-start rule run
// only once the listeners are bound. The child is played by hand on a dfHub;
// nothing plans or installs.

// Section 3: a report that arrived before the relay's answer wins, and the
// answer never moves the record back. An OK answer (planning) leaves a record
// the machine already reported awaiting_approval as it is, and the send
// returns that view; a refusal answer does not delete a reported record.
func TestFXRelayAnswerNeverMovesARecordBack(t *testing.T) {
	for _, c := range []struct {
		name string
		ans  func(Job) Result
	}{
		{"planning", pkgOKAnswer},
		{"a refusal", func(Job) Result { return packagesRefusal(CodePlannerBusy, nil) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newPkgHub(t, dfOpts{})
			n0 := d.timerCount()
			ch := d.sendAsync(context.Background(), groups("base"))
			d.waitTimer(t, n0, dotfilesQueueWait)
			pj := d.take(t)
			id := pj.job.Args.RequestID
			// the machine stored it, planned it and reported the plan before
			// its answer reached the hub
			d.mustReport(t, rep(id, 2, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
			mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
			before, _ := os.ReadFile(mirror)
			if code := d.answer(pj.job.ID, c.ans(pj.job)); code != http.StatusNoContent {
				t.Fatalf("answer: HTTP %d", code)
			}
			s := gotSent(t, ch)
			if s.view.ID != id || s.view.State != pkgrequest.StateAwaitingApproval || s.view.Plan == nil {
				t.Fatalf("the send's view: %+v (%v)", s.view, s.err)
			}
			v := d.view(t, id)
			if v.State != pkgrequest.StateAwaitingApproval || v.Plan == nil || v.Plan.PlanID != f4PlanID || v.Unconfirmed {
				t.Fatalf("the answer moved the reported record: %+v", v)
			}
			if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
				t.Fatal("the late answer rewrote the mirror")
			}
			wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")
		})
	}
}

// Section 11 and the panel's Cancel: the list holds every record that has
// not ended (an open request, a held draft), however many newer records
// ended after it, and fills the slots left of MaxListed with the newest
// final ones, newest first.
func TestFXListKeepsEveryOpenRequest(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	open := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(open, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.clock.add(time.Second)
	held, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok-held", nil)
	if err != nil {
		t.Fatal(err)
	}
	var cancelled []string
	for i := 0; i < pkgrequest.MaxFinalRecords+3; i++ {
		d.clock.add(time.Second)
		v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok"+strconv.Itoa(i/10), nil)
		if err != nil {
			t.Fatalf("draft %d: %v", i, err)
		}
		if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", v.ID, nil); err != nil {
			t.Fatal(err)
		}
		cancelled = append(cancelled, v.ID)
	}
	out, err := d.h.PackagesRequests("kid", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != pkgrequest.MaxListed {
		t.Fatalf("listed %d, want %d", len(out), pkgrequest.MaxListed)
	}
	ids := make([]string, 0, len(out))
	for i, v := range out {
		ids = append(ids, v.ID)
		if i > 0 && v.CreatedAt.After(out[i-1].CreatedAt) {
			t.Fatal("not newest first")
		}
	}
	if !slices.Contains(ids, open) || !slices.Contains(ids, held.ID) {
		t.Fatalf("the open request (%v) or the held draft (%v) is not listed", slices.Contains(ids, open), slices.Contains(ids, held.ID))
	}
	// the finals listed are the newest ones
	want := cancelled[len(cancelled)-(pkgrequest.MaxListed-2):]
	for _, id := range want {
		if !slices.Contains(ids, id) {
			t.Fatalf("a newer final record %s is not listed", id[:8])
		}
	}
	if out[len(out)-1].ID != open {
		t.Fatalf("the oldest record listed is %s, want the open request", out[len(out)-1].ID[:8])
	}
}

// The list is capped at pkgrequest.MaxListed even when a child that never
// reports leaves more overdue requests than that: the current records (the
// request in the open slot and the held drafts) are listed first, however
// many overdue or final records are newer, then the newest overdue ones, and
// the final ones only in the slots left.
func TestFXListIsCappedWithTheCurrentRecordsFirst(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	open := d.sendPlanning(t, groups("base"))
	d.clock.add(time.Second)
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	pm := m.Machines["kid"]
	tmpl := *pm.Records[0]
	n := 0
	add := func(state string, at time.Time) string {
		n++
		r := tmpl
		r.ID = fmt.Sprintf("%032x", 0xf0000+n)
		r.State, r.Reason, r.StateTimes, r.Unconfirmed = state, "", nil, false
		r.CreatedAt, r.UpdatedAt, r.SentAt, r.LastHeardAt = at, at, at, at
		pm.Records = append(pm.Records, &r)
		return r.ID
	}
	var overdue []string
	for i := 0; i < pkgrequest.MaxListed+5; i++ {
		overdue = append(overdue, add(pkgrequest.StateRequested, d.clock.Now().Add(time.Duration(i)*time.Second)))
	}
	if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
		t.Fatal(err)
	}
	// the open request is heard now, so it keeps the open slot while the
	// newer ones went overdue
	d.clock.add(pkgrequest.OverdueAfter + time.Hour)
	d.mustReport(t, rep(open, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	held, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok-held", nil)
	if err != nil {
		t.Fatal(err)
	}
	// finals newer than everything else
	m, err = d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	pm = m.Machines["kid"]
	for i := 0; i < 3; i++ {
		add(pkgrequest.StateCancelled, d.clock.Now().Add(time.Duration(i+1)*time.Second))
	}
	if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
		t.Fatal(err)
	}

	out, err := d.h.PackagesRequests("kid", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != pkgrequest.MaxListed {
		t.Fatalf("listed %d, want %d", len(out), pkgrequest.MaxListed)
	}
	ids := make([]string, 0, len(out))
	for i, v := range out {
		ids = append(ids, v.ID)
		if i > 0 && v.CreatedAt.After(out[i-1].CreatedAt) {
			t.Fatal("not newest first")
		}
		if pkgrequest.IsFinal(v.State) {
			t.Fatalf("a final record %s is listed while overdue ones were cut", v.ID[:8])
		}
	}
	if !slices.Contains(ids, open) || !slices.Contains(ids, held.ID) {
		t.Fatalf("the open request (%v) or the held draft (%v) is not listed", slices.Contains(ids, open), slices.Contains(ids, held.ID))
	}
	for _, id := range overdue[len(overdue)-(pkgrequest.MaxListed-2):] {
		if !slices.Contains(ids, id) {
			t.Fatalf("a newer overdue record %s is not listed", id[:8])
		}
	}
	if out[len(out)-1].ID != open {
		t.Fatalf("the oldest record listed is %s, want the open request", out[len(out)-1].ID[:8])
	}
}

// The report budget: an authenticated child cannot make the hub rewrite its
// state without bound. packagesReportBurst reports go through at once (any
// report spends one: an exact repeat, a refused one); the next is 429 with
// Retry-After before its body is read, with nothing written; one more
// report is earned every packagesReportEvery.
func TestFXReportBudget(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	r1 := rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)
	for i := 0; i < packagesReportBurst; i++ {
		d.mustReport(t, r1, http.StatusNoContent)
	}
	mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
	before, _ := os.ReadFile(mirror)
	r2 := rep(id, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil)
	rr := d.pkgReportWith(d.cred, r2)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("a report over the budget: HTTP %d", rr.Code)
	}
	if ra, err := strconv.Atoi(rr.Header().Get("Retry-After")); err != nil || ra < 1 || ra > int(packagesReportEvery/time.Second)+1 {
		t.Fatalf("Retry-After %q", rr.Header().Get("Retry-After"))
	}
	// refused before the body is read: a malformed one is 429 too, not 400
	if code := d.pkgReport("nope"); code != http.StatusTooManyRequests {
		t.Fatalf("a malformed report over the budget: HTTP %d", code)
	}
	if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
		t.Fatal("a report over the budget changed the mirror")
	}
	if v := d.view(t, id); v.State != pkgrequest.StateAwaitingApproval || v.Approved {
		t.Fatalf("a report over the budget moved the record: %+v", v)
	}
	// one more is earned after packagesReportEvery, not before
	d.clock.add(packagesReportEvery / 2)
	d.mustReport(t, r2, http.StatusTooManyRequests)
	d.clock.add(packagesReportEvery / 2)
	d.mustReport(t, r2, http.StatusNoContent)
	d.mustReport(t, rep(id, 3, pkgrequest.StateFinished, "", true, f4Plan(), f4Result(0)), http.StatusTooManyRequests)
	// the budget refills up to the burst, no further
	d.clock.add(10 * packagesReportBurst * packagesReportEvery)
	for i := 0; i < packagesReportBurst; i++ {
		d.mustReport(t, r2, http.StatusNoContent)
	}
	d.mustReport(t, r2, http.StatusTooManyRequests)
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval", "packages.approved:running")
}

// The budget is per machine enrollment and per hub: another hub on the same
// state has its own, another machine name has its own, and a machine
// enrolled anew under the name (after a revoke or an agent leave) starts
// with a full one instead of the drained budget of the enrollment before.
func TestFXReportBudgetIsPerHubAndMachine(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	kid := AgentRecord{Name: "kid", CredentialHash: "first-enrollment"}
	for i := 0; i < packagesReportBurst; i++ {
		if wait := d.h.takePackagesReport(kid); wait != 0 {
			t.Fatalf("report %d waits %v", i, wait)
		}
	}
	if wait := d.h.takePackagesReport(kid); wait <= 0 || wait > packagesReportEvery {
		t.Fatalf("over the budget: wait %v", wait)
	}
	if wait := d.h.takePackagesReport(AgentRecord{Name: "other", CredentialHash: "first-enrollment"}); wait != 0 {
		t.Fatalf("another machine waits %v", wait)
	}
	h2, err := NewHub(HubConfig{State: d.st, now: d.clock.Now, afterFunc: d.ft.afterFunc})
	if err != nil {
		t.Fatal(err)
	}
	if wait := h2.takePackagesReport(kid); wait != 0 {
		t.Fatalf("another hub's budget: wait %v", wait)
	}
	again := AgentRecord{Name: "kid", CredentialHash: "second-enrollment"}
	for i := 0; i < packagesReportBurst; i++ {
		if wait := d.h.takePackagesReport(again); wait != 0 {
			t.Fatalf("re-enrolled, report %d waits %v", i, wait)
		}
	}
	if wait := d.h.takePackagesReport(again); wait <= 0 {
		t.Fatal("the re-enrolled machine's budget has no end")
	}
}

// fxRequestedRecord leaves kid with one requested record whose relay ended
// without an answer, without the unconfirmed flag (as a hub that stopped
// while relaying it would), and returns its id.
func fxRequestedRecord(t *testing.T, d *dfHub) string {
	t.Helper()
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), groups("base"))
	_, qi := d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(OpPackagesRequest))
	d.ft.fire(run)
	gotSent(t, ch)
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
	return pj.job.Args.RequestID
}

func fxUnconfirmed(t *testing.T, d *dfHub, id string) bool {
	t.Helper()
	for _, r := range d.mirrorRecords(t) {
		if r.ID == id {
			if r.State != pkgrequest.StateRequested {
				t.Fatalf("record %s is %s", id[:8], r.State)
			}
			return r.Unconfirmed
		}
	}
	t.Fatalf("no record %s", id[:8])
	return false
}

// Section 3, "Hub start": the requested records become unconfirmed only
// when a hub has bound its listeners. Making a hub (NewHub) changes nothing,
// and neither does a second `parent serve` on the same home whose bind
// fails because another hub holds the address; a hub that starts marks them.
func TestFXHubStartMarksOnlyAfterTheListenersBind(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := fxRequestedRecord(t, d)
	mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
	before, _ := os.ReadFile(mirror)

	if _, err := NewHub(HubConfig{State: d.st, now: d.clock.Now, afterFunc: d.ft.afterFunc}); err != nil {
		t.Fatal(err)
	}
	if fxUnconfirmed(t, d, id) {
		t.Fatal("NewHub marked the request unconfirmed")
	}

	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if rh, err := StartHub(HubConfig{State: d.st}, taken.Addr().String(), WebConfig{}); err == nil {
		_ = rh.Close()
		t.Fatal("StartHub bound an address another listener holds")
	}
	if fxUnconfirmed(t, d, id) {
		t.Fatal("a hub that could not bind marked the running hub's request unconfirmed")
	}
	if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
		t.Fatal("a hub that could not bind wrote the mirror")
	}

	// Every listener binds but admin.json cannot be written (a non-empty
	// folder holds its name): the start fails and still changes nothing.
	blocker := filepath.Join(d.st.Dir(), adminFile)
	if err := os.MkdirAll(filepath.Join(blocker, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	if rh, err := StartHub(HubConfig{State: d.st}, "127.0.0.1:0", WebConfig{}); err == nil {
		_ = rh.Close()
		t.Fatal("StartHub started although admin.json could not be written")
	}
	if fxUnconfirmed(t, d, id) {
		t.Fatal("a hub that could not write admin.json marked the request unconfirmed")
	}
	if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
		t.Fatal("a hub that could not write admin.json wrote the mirror")
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}

	rh, err := StartHub(HubConfig{State: d.st}, "127.0.0.1:0", WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	if !fxUnconfirmed(t, d, id) {
		t.Fatal("a hub that started did not mark the request unconfirmed")
	}
}
