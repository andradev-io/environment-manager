package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The hub's mirror of package requests (phase F, sections 3, 6 and 11; test
// group 5, hub side): held drafts and their limits, the send of a draft, the
// lazy closings, the API view, retention, and the drop on revoke and leave.

// A token's sixth held draft for a machine is drafts_full; its 21st in a
// day is rate_limited, cancelled drafts included. Drafts never take the
// machine's open slot or its rate: a session's send still goes through.
func TestF4DraftLimits(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	var ids []string
	for i := 0; i < pkgrequest.MaxHeldDrafts; i++ {
		v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
		if err != nil {
			t.Fatalf("draft %d: %v", i, err)
		}
		if v.State != pkgrequest.StateHeld || v.RequestedBy != "token:ci" || v.DraftedBy != "token:ci" || v.Overdue || v.Unconfirmed {
			t.Fatalf("draft view %+v", v)
		}
		ids = append(ids, v.ID)
	}
	if err := d.h.CheckPackagesDraft("kid", "tok1", nil); !errors.Is(err, ErrPackagesDraftsFull) || PackagesErrorCode(err) != pkgrequest.CodeDraftsFull {
		t.Fatalf("sixth draft check: %v", err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); !errors.Is(err, ErrPackagesDraftsFull) {
		t.Fatalf("sixth draft: %v", err)
	}
	// held drafts do not hold the machine: a session request goes through
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("send check with five drafts: %v", err)
	}
	sid := d.sendPlanning(t, groups("base"))
	if d.mirrorSends(t) != 1 {
		t.Fatalf("sends %d", d.mirrorSends(t))
	}
	// create and cancel up to the token's daily limit
	for _, id := range ids {
		if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", id, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := pkgrequest.MaxHeldDrafts; i < pkgrequest.MaxDraftsPerToken; i++ {
		v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
		if err != nil {
			t.Fatalf("draft %d: %v", i, err)
		}
		if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", v.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); !errors.Is(err, ErrPackagesRateLimited) {
		t.Fatalf("21st draft: %v", err)
	}
	// another token is not limited by the first one's drafts
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "other", "tok2", nil); err != nil {
		t.Fatalf("another token's draft: %v", err)
	}
	// the loop never touched the machine's rate
	if d.mirrorSends(t) != 1 {
		t.Fatalf("sends %d after the draft loop", d.mirrorSends(t))
	}
	// with the session's request ended, a session create after the loop is
	// neither request_open nor rate_limited, and goes through
	d.mustReport(t, rep(sid, 1, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, false, nil, nil), http.StatusNoContent)
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("send check after the draft loop: %v", err)
	}
	d.sendPlanning(t, groups("base"))
	if d.mirrorSends(t) != 2 {
		t.Fatalf("sends %d after the session's second request", d.mirrorSends(t))
	}
	// a day later the token drafts again
	d.clock.add(pkgrequest.RateWindow)
	if err := d.h.CheckPackagesDraft("kid", "tok1", nil); err != nil {
		t.Fatalf("after a day: %v", err)
	}
}

// Sending a held draft: it is not counted against itself, it counts once in
// the machine's rate, its overdue clock starts at the send, requestedBy stays
// the token, and the child receives the token's name.
func TestF4SendDraft(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	v, err := d.h.CreatePackagesDraft("kid", groups("base", "dev"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.clock.add(time.Hour)
	if err := d.h.CheckPackagesDraftSend("kid", v.ID, nil); err != nil {
		t.Fatalf("check: %v", err)
	}
	n0 := d.timerCount()
	ch := make(chan sentRequest, 1)
	go func() {
		view, res, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", v.ID, nil)
		ch <- sentRequest{view, res, err}
	}()
	d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	if pj.job.Op != OpPackagesRequest || pj.job.Args.RequestID != v.ID || pj.job.Args.RequestedBy != "token:ci" || !slices.Equal(pj.job.Args.PackageGroups, []string{"base", "dev"}) {
		t.Fatalf("job %+v", pj.job)
	}
	d.answer(pj.job.ID, pkgOKAnswer(pj.job))
	s := gotSent(t, ch)
	now := d.clock.Now().UTC()
	if s.err != nil || s.view.State != pkgrequest.StatePlanning || s.view.RequestedBy != "token:ci" || !s.view.LastHeardAt.Equal(now) || !s.view.CreatedAt.Equal(v.CreatedAt) {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	if d.mirrorSends(t) != 1 {
		t.Fatalf("sends %d", d.mirrorSends(t))
	}
	// a second send of it: not held any more
	if err := d.h.CheckPackagesDraftSend("kid", v.ID, nil); !errors.Is(err, ErrPackagesNotHeld) || PackagesErrorCode(err) != pkgrequest.CodeNotHeld {
		t.Fatalf("second send: %v", err)
	}
	if _, _, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", v.ID, nil); !errors.Is(err, ErrPackagesNotHeld) {
		t.Fatalf("second send: %v", err)
	}
	// another draft while this one is open: request_open on send
	w, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.h.CheckPackagesDraftSend("kid", w.ID, nil); !errors.Is(err, ErrPackagesRequestOpen) {
		t.Fatalf("send while open: %v", err)
	}
	if _, err := d.h.PackagesRequest("kid", strings.Repeat("c", 32), nil); !errors.Is(err, ErrPackagesRequestNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if err := d.h.CheckPackagesDraftSend("kid", strings.Repeat("c", 32), nil); !errors.Is(err, ErrPackagesRequestNotFound) {
		t.Fatalf("unknown send: %v", err)
	}
	if err := d.h.CheckPackagesDraftSend("ghost", w.ID, nil); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("unknown machine: %v", err)
	}
}

// A draft whose send never reaches the machine is held again with its send
// taken back (a session's request is deleted), and can be sent again.
func TestF4SendDraftNotDelivered(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	n0 := d.timerCount()
	ch := make(chan sentRequest, 1)
	go func() {
		view, res, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", v.ID, nil)
		ch <- sentRequest{view, res, err}
	}()
	queue, _ := d.waitTimer(t, n0, dotfilesQueueWait)
	d.ft.fire(queue)
	if s := gotSent(t, ch); !errors.Is(s.err, ErrNotDelivered) {
		t.Fatalf("send: %v", s.err)
	}
	f4WantHeldAgain(t, d, v, 0)
	if err := d.h.CheckPackagesDraftSend("kid", v.ID, nil); err != nil {
		t.Fatalf("a second send: %v", err)
	}
}

// f4WantHeldAgain checks that draft v is held as it was made, with sends
// counted sends of its machine.
func f4WantHeldAgain(t *testing.T, d *dfHub, v PackagesRequest, sends int) {
	t.Helper()
	got := d.view(t, v.ID)
	if got.State != pkgrequest.StateHeld || got.Unconfirmed || !got.LastHeardAt.IsZero() || !got.CreatedAt.Equal(v.CreatedAt) || got.DraftedBy != v.DraftedBy {
		t.Fatalf("draft after the send: %+v", got)
	}
	recs := d.mirrorRecords(t)
	if len(recs) != 1 || !recs[0].SentAt.IsZero() || d.mirrorSends(t) != sends {
		t.Fatalf("records %+v, sends %d, want %d", recs, d.mirrorSends(t), sends)
	}
	if _, ok := recs[0].StateTimes[pkgrequest.StateRequested]; ok {
		t.Fatal("the undone send kept its time")
	}
}

// f4SendDraft sends draft v and answers its job with res.
func f4SendDraft(t *testing.T, d *dfHub, v PackagesRequest, res Result) sentRequest {
	t.Helper()
	n0 := d.timerCount()
	ch := make(chan sentRequest, 1)
	go func() {
		view, res, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", v.ID, nil)
		ch <- sentRequest{view, res, err}
	}()
	d.waitTimer(t, n0, dotfilesQueueWait)
	d.answer(d.take(t).job.ID, res)
	return gotSent(t, ch)
}

// A draft sent while a dotfiles job runs on the machine (409 busy, "try again
// in a moment") is held again and not counted; so is one whose machine
// lost the grant, but as cancelled (grant_removed).
func TestF4SendDraftBusy(t *testing.T) {
	d := newPkgHub(t, dfOpts{mirror: true})
	v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	dch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	dpj := d.take(t)
	if _, _, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", v.ID, nil); !errors.Is(err, ErrDotfilesBusy) {
		t.Fatalf("send: %v", err)
	}
	f4WantHeldAgain(t, d, v, 0)
	d.answer(dpj.job.ID, goodAnswer(OpDotfilesStatus))
	<-dch
}

// A machine's refusal holds the draft again (the send still counts), except
// request_final: the machine knows the id as ended.
func TestF4SendDraftRefused(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := f4SendDraft(t, d, v, Result{Code: CodePlannerBusy}); s.err != nil || s.res.Code != CodePlannerBusy || s.view.State != pkgrequest.StateHeld {
		t.Fatalf("send: %+v", s)
	}
	f4WantHeldAgain(t, d, v, 1)
	final := Result{Code: CodeRequestFinal, Packages: &pkgrequest.Answer{RequestID: v.ID, State: pkgrequest.StateExpired}}
	if s := f4SendDraft(t, d, v, final); s.err != nil || s.res.Code != CodeRequestFinal || s.view.ID != "" {
		t.Fatalf("second send: %+v", s)
	}
	if len(d.mirrorRecords(t)) != 0 || d.mirrorSends(t) != 2 {
		t.Fatal("a draft the machine knows as ended stayed")
	}
}

// A draft in relay when its machine loses the packages grant is not held
// again: nothing could close it with the others.
func TestF4NotTakenWithoutTheGrant(t *testing.T) {
	now := time.Now().UTC()
	r := &pkgRecord{ID: strings.Repeat("a", 32), DraftToken: "tok1", State: pkgrequest.StateRequested, SentAt: now, LastHeardAt: now}
	pm := &pkgMachine{Records: []*pkgRecord{r}, Sends: []pkgSend{{Request: r.ID, At: now}}}
	pm.notTaken(AgentRecord{Name: "kid"}, r, true, now)
	if r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonGrantRemoved || len(pm.Records) != 1 || len(pm.Sends) != 0 {
		t.Fatalf("record %+v, sends %v", r, pm.Sends)
	}
}

// A draft of a token that is gone becomes cancelled (token_revoked) on the
// next read, and its send is request_final; a draft held for 24 hours
// expires; neither fires an event.
func TestF4DraftClosings(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	dead, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "dead", nil)
	if err != nil {
		t.Fatal(err)
	}
	old, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "live", nil)
	if err != nil {
		t.Fatal(err)
	}
	alive := func(id string) bool { return id == "live" }
	if err := d.h.CheckPackagesDraftSend("kid", dead.ID, alive); !errors.Is(err, ErrPackagesRequestFinal) {
		t.Fatalf("send of a revoked token's draft: %v", err)
	}
	v, err := d.h.PackagesRequest("kid", dead.ID, nil)
	if err != nil || v.State != pkgrequest.StateCancelled || v.Reason != pkgrequest.ReasonTokenRevoked || v.Message != pkgrequest.Message(pkgrequest.StateCancelled, pkgrequest.ReasonTokenRevoked) {
		t.Fatalf("revoked token's draft: %+v %v", v, err)
	}
	d.clock.add(pkgrequest.Expiry - time.Second)
	if v := d.view(t, old.ID); v.State != pkgrequest.StateHeld {
		t.Fatalf("before 24 h: %+v", v)
	}
	d.clock.add(time.Second)
	if _, _, err := d.h.SendPackagesDraft(f4Ctx(t), "kid", old.ID, alive); !errors.Is(err, ErrPackagesRequestFinal) {
		t.Fatalf("send of an expired draft: %v", err)
	}
	if v := d.view(t, old.ID); v.State != pkgrequest.StateExpired || v.Reason != "" {
		t.Fatalf("after 24 h: %+v", v)
	}
	// a cancel of either is request_final
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", old.ID, nil); !errors.Is(err, ErrPackagesRequestFinal) {
		t.Fatalf("cancel of an expired draft: %v", err)
	}
	wantPkgEvents(t, d.n)
}

// CancelPackagesDrafts closes every held draft (grant_removed) and returns
// them; other records stay.
func TestF4CancelPackagesDrafts(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	a, _ := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	b, _ := d.h.CreatePackagesDraft("kid", groups("dev"), "ci", "tok1", nil)
	out, err := d.h.CancelPackagesDrafts("kid", nil)
	if err != nil || len(out) != 2 {
		t.Fatalf("CancelPackagesDrafts: %+v %v", out, err)
	}
	for _, v := range out {
		if (v.ID != a.ID && v.ID != b.ID) || v.State != pkgrequest.StateCancelled || v.Reason != pkgrequest.ReasonGrantRemoved {
			t.Fatalf("closed %+v", v)
		}
	}
	if v := d.view(t, id); v.State != pkgrequest.StatePlanning {
		t.Fatalf("the open request moved: %+v", v)
	}
	if out, err := d.h.CancelPackagesDrafts("kid", nil); err != nil || len(out) != 0 {
		t.Fatalf("second call: %+v %v", out, err)
	}
	wantPkgEvents(t, d.n)
}

// CancelPackagesDrafts applies the lazy closings first: a draft over 24 h
// old is expired and a draft of a revoked token token_revoked, and neither
// is returned (no grant_removed audit entry for them); only a draft still
// held after that is closed by the grant removal. Without alive the token
// check is skipped but the expiry still applies. An unknown machine is
// ErrAgentNotFound.
func TestF4CancelPackagesDraftsSweepsFirst(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	old, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "live", nil)
	if err != nil {
		t.Fatal(err)
	}
	// no read sweeps between the last create and the grant removal
	d.clock.add(pkgrequest.Expiry - time.Second)
	dead, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "dead", nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := d.h.CreatePackagesDraft("kid", groups("dev"), "ci", "live", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.clock.add(time.Second)
	alive := func(id string) bool { return id == "live" }
	out, err := d.h.CancelPackagesDrafts("kid", alive)
	if err != nil || len(out) != 1 || out[0].ID != fresh.ID || out[0].State != pkgrequest.StateCancelled || out[0].Reason != pkgrequest.ReasonGrantRemoved {
		t.Fatalf("CancelPackagesDrafts: %+v %v", out, err)
	}
	if v := d.view(t, old.ID); v.State != pkgrequest.StateExpired || v.Reason != "" {
		t.Fatalf("the old draft: %+v", v)
	}
	if v := d.view(t, dead.ID); v.State != pkgrequest.StateCancelled || v.Reason != pkgrequest.ReasonTokenRevoked {
		t.Fatalf("the revoked token's draft: %+v", v)
	}
	if v := d.view(t, fresh.ID); v.State != pkgrequest.StateCancelled || v.Reason != pkgrequest.ReasonGrantRemoved {
		t.Fatalf("the held draft: %+v", v)
	}

	// without alive: the expiry still applies, the token check is skipped
	stale, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "dead", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.clock.add(pkgrequest.Expiry - time.Second)
	held, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "dead", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.clock.add(time.Second)
	out, err = d.h.CancelPackagesDrafts("kid", nil)
	if err != nil || len(out) != 1 || out[0].ID != held.ID || out[0].Reason != pkgrequest.ReasonGrantRemoved {
		t.Fatalf("CancelPackagesDrafts without alive: %+v %v", out, err)
	}
	if v := d.view(t, stale.ID); v.State != pkgrequest.StateExpired {
		t.Fatalf("the stale draft: %+v", v)
	}
	if _, err := d.h.CancelPackagesDrafts("ghost", alive); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("unknown machine: %v", err)
	}
	wantPkgEvents(t, d.n)
}

// The list is newest first and at most MaxListed; final records beyond
// MaxFinalRecords go, oldest first.
func TestF4ListAndRetention(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	if out, err := d.h.PackagesRequests("kid", nil); err != nil || out == nil || len(out) != 0 {
		t.Fatalf("empty list: %#v %v", out, err)
	}
	if _, err := d.h.PackagesRequests("ghost", nil); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("unknown machine: %v", err)
	}
	var first string
	for i := 0; i < pkgrequest.MaxFinalRecords+2; i++ {
		v, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok"+string(rune('a'+i%26))+string(rune('a'+i/26)), nil)
		if err != nil {
			t.Fatalf("draft %d: %v", i, err)
		}
		if i == 0 {
			first = v.ID
		}
		if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", v.ID, nil); err != nil {
			t.Fatal(err)
		}
		d.clock.add(time.Second)
	}
	open, _ := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tokz", nil)
	out, err := d.h.PackagesRequests("kid", nil)
	if err != nil || len(out) != pkgrequest.MaxListed || out[0].ID != open.ID {
		t.Fatalf("list: %d %v", len(out), err)
	}
	for i := 1; i < len(out); i++ {
		if out[i].CreatedAt.After(out[i-1].CreatedAt) {
			t.Fatal("not newest first")
		}
	}
	recs := d.mirrorRecords(t)
	if len(recs) != pkgrequest.MaxFinalRecords+1 {
		t.Fatalf("records kept %d", len(recs))
	}
	if _, err := d.h.PackagesRequest("kid", first, nil); !errors.Is(err, ErrPackagesRequestNotFound) {
		t.Fatalf("the oldest final record stayed: %v", err)
	}
}

// The API view: the keys of the panel's PackageRequest, never the drafting
// token's store id; message the fixed text.
func TestF4ViewJSON(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	v, err := d.h.CreatePackagesDraft("kid", pkgrequest.Spec{Names: []string{"git"}}, "ci", "store-id-of-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"approved", "createdAt", "draftedBy", "id", "machine", "message", "overdue", "reason", "requestedBy", "spec", "state", "unconfirmed", "updatedAt"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys %v, want %v", keys, want)
	}
	if strings.Contains(string(b), "store-id-of-token") {
		t.Fatal("the view holds the token's store id")
	}
	id := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 2, pkgrequest.StateFinished, "", true, f4Plan(), f4Result(0)), http.StatusNoContent)
	b, _ = json.Marshal(d.view(t, id))
	m = map[string]any{}
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"plan", "result", "lastHeardAt"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("finished view lacks %s: %s", k, b)
		}
	}
	if _, ok := m["draftedBy"]; ok {
		t.Fatalf("a session request shows draftedBy: %s", b)
	}
}

// Revoke and leave drop the machine's records; a new enrollment of the name
// starts empty.
func TestF4RevokeAndLeaveDropRecords(t *testing.T) {
	for _, how := range []string{"revoke", "leave"} {
		d := newPkgHub(t, dfOpts{})
		d.sendPlanning(t, groups("base"))
		if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); err != nil {
			t.Fatal(err)
		}
		switch how {
		case "revoke":
			if err := d.st.Revoke("kid"); err != nil {
				t.Fatal(err)
			}
		case "leave":
			req := httptest.NewRequest(http.MethodPost, "/v1/agent/leave", nil)
			req.RemoteAddr = "192.0.2.77:4444"
			req.Header.Set("Authorization", "Bearer "+d.cred)
			rr := httptest.NewRecorder()
			d.h.PublicHandler().ServeHTTP(rr, req)
			if rr.Code != http.StatusNoContent {
				t.Fatalf("leave: %d", rr.Code)
			}
		}
		m, err := d.st.readPackagesMirror()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.Machines["kid"]; ok {
			t.Fatalf("%s kept the records", how)
		}
		secret, _, _ := d.st.CreateInvite("kid", RoleReadWrite, time.Hour, CapInventory)
		rec, _, err := d.st.Enroll(secret, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := d.st.SetLocalCap(rec, CapPackages, true); err != nil {
			t.Fatal(err)
		}
		if out, err := d.h.PackagesRequests("kid", nil); err != nil || len(out) != 0 {
			t.Fatalf("%s: the new enrollment sees %d records %v", how, len(out), err)
		}
	}
}

// The mirror file: a newer version is refused (the hub does not overwrite
// it), and a request refused on a machine with an unreadable mirror stores
// nothing.
func TestF4MirrorFileVersion(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	path := filepath.Join(d.st.Dir(), packagesMirrorFile)
	newer := []byte(`{"version":99,"machines":{}}`)
	if err := os.WriteFile(path, newer, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil); !errors.Is(err, errPackagesMirrorNewer) {
		t.Fatalf("draft on a newer mirror: %v", err)
	}
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", groups("base"), nil); !errors.Is(err, errPackagesMirrorNewer) {
		t.Fatalf("send on a newer mirror: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(newer) {
		t.Fatal("the newer mirror was overwritten")
	}
	if len(d.conn(t).queue) != 0 {
		t.Fatal("a request was queued")
	}
	// an invalid spec is refused before anything
	if _, _, err := d.h.SendPackagesRequest(f4Ctx(t), "kid", pkgrequest.Spec{}, nil); err == nil {
		t.Fatal("an empty spec was accepted")
	}
}

// A damaged mirror with null entries (a null machine, a null record) still
// decodes and never panics: hub start, the report route and a send read it
// as empty parts.
func TestF4MirrorNullEntries(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	path := filepath.Join(d.st.Dir(), packagesMirrorFile)
	if err := os.WriteFile(path, []byte(`{"version":1,"machines":{"kid":{"records":[null]},"other":null}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.st.packagesHubStart(); err != nil {
		t.Fatalf("hub start: %v", err)
	}
	d.mustReport(t, rep(f4ReqID, 1, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusNotFound)
	if err := d.h.CheckPackagesSend("kid", nil); err != nil {
		t.Fatalf("send check: %v", err)
	}
	id := d.sendPlanning(t, groups("base"))
	if recs := d.mirrorRecords(t); len(recs) != 1 || recs[0] == nil || recs[0].ID != id {
		t.Fatalf("records after the send: %+v", recs)
	}
}
