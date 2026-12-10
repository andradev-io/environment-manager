package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Section 12, groups 5 and 10 on the web side: the hub's limits through the
// routes, idempotency, CSRF, grant removal and the relay's 504s.

// closeRequest makes the machine report id cancelled, so the next request
// may go.
func (e *pkgEnv) closeRequest(t *testing.T, id string) {
	t.Helper()
	if st := e.report(t, pkgrequest.Report{RequestID: id, Rev: 1, State: pkgrequest.StateCancelled, Reason: pkgrequest.ReasonByParent}); st != http.StatusNoContent {
		t.Fatalf("report cancelled: %d", st)
	}
}

// Group 5: a held draft takes no open slot and its creation is not a send;
// its send counts once in the machine's daily rate: one sent draft and 19
// session requests fill the rate, the next is 429 rate_limited before the
// TOTP re-check.
func TestF5SendRateCountsADraftOnce(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	// The held draft does not block a session's request.
	v := f5Request(t, "create beside a draft", e.create(t, "kid", map[string]any{"packageNames": []string{"jq"}}), http.StatusAccepted)
	e.closeRequest(t, v.ID)
	e.closeRequest(t, f5Request(t, "send the draft", e.send(t, "kid", d.ID), http.StatusAccepted).ID)
	for i := 2; i < pkgrequest.MaxPerDay; i++ {
		e.closeRequest(t, f5Request(t, "create", e.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted).ID)
	}
	code := e.code(t)
	before := len(e.audit(t))
	rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": code}, nil)
	f5WantError(t, "over the rate", rec, http.StatusTooManyRequests, remote.CodeRateLimited, remote.ErrPackagesRateLimited.Error())
	wantAudit(t, "over the rate", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	if n := e.child.count(remote.OpPackagesRequest); n != pkgrequest.MaxPerDay {
		t.Fatalf("the child got %d requests, want %d", n, pkgrequest.MaxPerDay)
	}
	// The refusal came before the code: it is still good (on a machine
	// under its rate).
	e.enroll(t, "other", remote.RoleReadWrite, true)
	if rec := e.do(t, http.MethodPost, pkgPath("other", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": code}, nil); rec.Code != http.StatusConflict || dfDecode[f5Error](t, rec).Code != "offline" {
		t.Fatalf("other machine: %d %s", rec.Code, rec.Body.String())
	}
	// A draft still goes (drafts are not sends), but its send is refused.
	d2 := f5Request(t, "draft over the rate", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	f5WantError(t, "send over the rate", e.send(t, "kid", d2.ID), http.StatusTooManyRequests, remote.CodeRateLimited, remote.ErrPackagesRateLimited.Error())
}

// Group 5: a machine holds at most MaxHeldDrafts drafts (409 drafts_full);
// a token makes at most MaxDraftsPerToken drafts a day (429 rate_limited),
// even when it cancels them.
func TestF5DraftLimits(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	var held []string
	for i := 0; i < pkgrequest.MaxHeldDrafts; i++ {
		held = append(held, f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted).ID)
	}
	before := len(e.audit(t))
	f5WantError(t, "sixth held draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusConflict, pkgrequest.CodeDraftsFull, remote.ErrPackagesDraftsFull.Error())
	wantAudit(t, "drafts_full", e.auditSince(t, before), auditOpPackagesRequest, "error", "token:ci", "names=git")
	made := pkgrequest.MaxHeldDrafts
	for made < pkgrequest.MaxDraftsPerToken {
		for _, id := range held {
			if rec := e.do(t, http.MethodPost, pkgPath("kid", "requests", id, "cancel"), nil, tok, map[string]any{}, nil); rec.Code != http.StatusOK {
				t.Fatalf("cancel draft: %d %s", rec.Code, rec.Body.String())
			}
		}
		held = held[:0]
		for i := 0; i < pkgrequest.MaxHeldDrafts && made < pkgrequest.MaxDraftsPerToken; i++ {
			held = append(held, f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted).ID)
			made++
		}
	}
	for _, id := range held {
		e.do(t, http.MethodPost, pkgPath("kid", "requests", id, "cancel"), nil, tok, map[string]any{}, nil)
	}
	f5WantError(t, "token over its daily drafts", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusTooManyRequests, remote.CodeRateLimited, remote.ErrPackagesRateLimited.Error())
	// Another token still drafts.
	tok2 := hdlNewToken(t, e.dir, "ci2", "packages:request")
	f5Request(t, "draft by another token", e.draft(t, "kid", tok2, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("drafts reached the machine: %d jobs", n)
	}
}

// Section 6, Idempotency-Key: a repeated create is answered from the cache
// (no second relay, no second TOTP check); another body with the key is
// 409; a refusal (request_open) is not stored, so the same request later
// runs; a cancel's 200 is replayed.
func TestF5Idempotency(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	sess := e.newSession(t)
	code := e.code(t)
	body := map[string]any{"packageNames": []string{"git"}, "totpCode": code}
	key := map[string]string{idempotencyKeyHeader: "create-1"}
	first := e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body, key)
	v := f5Request(t, "first", first, http.StatusAccepted)
	again := e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body, key)
	if again.Code != http.StatusAccepted || again.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", again.Code, again.Body.String())
	}
	if n := e.child.count(remote.OpPackagesRequest); n != 1 {
		t.Fatalf("the child got %d requests", n)
	}
	if n := len(e.audit(t)); n != 1 {
		t.Fatalf("%d audit entries, want 1", n)
	}
	other := map[string]any{"packageNames": []string{"jq"}, "totpCode": code}
	if rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", other, key); rec.Code != http.StatusConflict {
		t.Fatalf("another body with the key: %d %s", rec.Code, rec.Body.String())
	}

	// request_open with a new key and a new code: not stored, the code not
	// spent; once the machine is free the same request runs.
	code2 := e.code(t)
	key2 := map[string]string{idempotencyKeyHeader: "create-2"}
	body2 := map[string]any{"packageGroups": []string{"base"}, "totpCode": code2}
	f5WantError(t, "request_open", e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body2, key2), http.StatusConflict, remote.CodeRequestOpen, pkgrequest.ErrorText(remote.CodeRequestOpen))

	// Cancel with a key: 200 replayed, one relayed cancel.
	key3 := map[string]string{idempotencyKeyHeader: "cancel-1"}
	c1 := e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "cancel"), sess, "", map[string]any{}, key3)
	c2 := e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "cancel"), sess, "", map[string]any{}, key3)
	if c1.Code != http.StatusOK || c2.Code != http.StatusOK || c1.Body.String() != c2.Body.String() {
		t.Fatalf("cancel replay: %d %d", c1.Code, c2.Code)
	}
	if n := e.child.count(remote.OpPackagesCancel); n != 1 {
		t.Fatalf("the child got %d cancels", n)
	}
	e.closeRequest(t, v.ID)
	f5Request(t, "the refused request, again", e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body2, key2), http.StatusAccepted)

	// A token's draft with a key is replayed too.
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	key4 := map[string]string{idempotencyKeyHeader: "draft-1"}
	d1 := e.do(t, http.MethodPost, pkgPath("kid", "requests"), nil, tok, map[string]any{"packageNames": []string{"git"}}, key4)
	d2 := e.do(t, http.MethodPost, pkgPath("kid", "requests"), nil, tok, map[string]any{"packageNames": []string{"git"}}, key4)
	if d1.Code != http.StatusAccepted || d1.Body.String() != d2.Body.String() {
		t.Fatalf("draft replay: %d %d", d1.Code, d2.Code)
	}
	held := 0
	for _, r := range e.list(t, "kid") {
		if r.State == pkgrequest.StateHeld {
			held++
		}
	}
	if held != 1 {
		t.Fatalf("%d held drafts, want 1", held)
	}
}

// A session POST without the CSRF header is 403 before any handler; a
// request without a session or token is 401.
func TestF5CSRFAndAuthentication(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	for _, p := range []string{pkgPath("kid", "options"), pkgPath("kid", "requests"), pkgPath("kid", "requests", strings.Repeat("a", 32), "send"), pkgPath("kid", "requests", strings.Repeat("a", 32), "cancel")} {
		r := coreRequest(http.MethodPost, p, []byte(`{}`), nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
		if rec := e.serve(coreFrom(r, "127.0.0.1")); rec.Code != http.StatusForbidden {
			t.Fatalf("%s without CSRF: %d", p, rec.Code)
		}
		if rec := e.serve(coreFrom(coreRequest(http.MethodPost, p, []byte(`{}`), nil), "127.0.0.1")); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a session: %d", p, rec.Code)
		}
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the child got %d jobs", n)
	}
	if a := e.audit(t); len(a) != 0 {
		t.Fatalf("audit entries %+v", a)
	}
}

// grantRemoval is the answer of a packages grant removal.
type grantRemoval struct {
	OK              bool   `json:"ok"`
	CancelledDrafts *int   `json:"cancelledDrafts"`
	OpenRequest     string `json:"openRequest"`
}

// removePackages removes kid's packages grant as a new session.
func (e *pkgEnv) removePackages(t *testing.T, machine string) grantRemoval {
	t.Helper()
	rec := e.do(t, http.MethodDelete, "/api/v1/machines/"+machine+"/grants/packages", e.newSession(t), "", map[string]any{"totpCode": e.code(t)}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove the packages grant: %d %s", rec.Code, rec.Body.String())
	}
	return dfDecode[grantRemoval](t, rec)
}

// Group 3 and section 6, grant removal: removing packages (session, TOTP)
// drops the hub's mirror, cancels every held draft (grant_removed, one
// packages.cancel line each) and relays a cancel of the open request; a
// running request is left to the person at the machine; tokens never
// remove grants.
func TestF5PackagesGrantRemoval(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "ci", "packages:request", "read", "profiles:write", "hosts:write", "webhooks:admin")
	d1 := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	d2 := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageGroups": []string{"base"}}), http.StatusAccepted)
	open := f5Request(t, "create", e.create(t, "kid", map[string]any{"packageNames": []string{"jq"}}), http.StatusAccepted)

	if rec := e.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/packages", nil, tok, map[string]any{"totpCode": e.code(t)}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("a token removed a grant: %d", rec.Code)
	}
	// A wrong code removes nothing.
	if rec := e.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/packages", e.newSession(t), "", map[string]any{"totpCode": coreWrongTOTP(t, e.secret)}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong code: %d", rec.Code)
	}
	if a, err := e.state.Agent("kid"); err != nil || !remote.HasCap(a.Caps, remote.CapPackages) {
		t.Fatalf("caps after a wrong code: %v %v", a.Caps, err)
	}

	before := len(e.audit(t))
	got := e.removePackages(t, "kid")
	if !got.OK || got.CancelledDrafts == nil || *got.CancelledDrafts != 2 || got.OpenRequest != grantRequestCancelled {
		t.Fatalf("removal answer %+v", got)
	}
	if a, err := e.state.Agent("kid"); err != nil || remote.HasCap(a.Caps, remote.CapPackages) {
		t.Fatalf("caps after removal: %v %v", a.Caps, err)
	}
	entries := e.auditSince(t, before)
	if len(entries) != 4 || entries[0].Op != "grants.remove" || entries[0].Target != remote.CapPackages || entries[0].Result != "ok" {
		t.Fatalf("audit entries %+v", entries)
	}
	targets := map[string]bool{}
	for _, a := range entries[1:] {
		if a.Op != auditOpPackagesCancel || a.Result != "ok" || a.Who != "admin" || a.Machine != "kid" {
			t.Fatalf("cancel entry %+v", a)
		}
		targets[a.Target] = true
	}
	for _, id := range []string{d1.ID, d2.ID, open.ID} {
		if !targets["request="+id+" reason="+pkgrequest.ReasonGrantRemoved] {
			t.Fatalf("no cancel entry for %s: %+v", id, entries)
		}
	}
	jobs := e.child.received()
	if last := jobs[len(jobs)-1]; last.Op != remote.OpPackagesCancel || last.Args.RequestID != open.ID {
		t.Fatalf("last job %+v", last)
	}
	for _, id := range []string{d1.ID, d2.ID} {
		r := f5Request(t, "get draft", e.do(t, http.MethodGet, pkgPath("kid", "requests", id), e.sess, "", nil, nil), http.StatusOK)
		if r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonGrantRemoved {
			t.Fatalf("draft after the removal %+v", r)
		}
	}
	// The hub refuses at once now; cancel still needs no grant.
	f5WantError(t, "create after removal", e.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusForbidden, remote.CodeNotGranted, pkgrequest.ErrorText(remote.CodeNotGranted))
	f5WantError(t, "options after removal", e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil), http.StatusForbidden, remote.CodeNotGranted, pkgrequest.ErrorText(remote.CodeNotGranted))

	// No draft, no open request.
	e2 := newPkgEnv(t, remote.RoleReadWrite, true)
	got = e2.removePackages(t, "kid")
	if got.CancelledDrafts == nil || *got.CancelledDrafts != 0 || got.OpenRequest != grantRequestNone {
		t.Fatalf("removal with nothing open %+v", got)
	}
	if n := len(e2.audit(t)); n != 1 {
		t.Fatalf("%d audit entries, want the removal alone", n)
	}
	// A running request is left alone: nothing relayed.
	e3 := newPkgEnv(t, remote.RoleReadWrite, true)
	r := f5Request(t, "create", e3.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	e3.toRunning(t, r.ID)
	got = e3.removePackages(t, "kid")
	if got.OpenRequest != grantRequestRunning || e3.child.count(remote.OpPackagesCancel) != 0 {
		t.Fatalf("removal with a running request %+v", got)
	}
	// The other grants answer {ok} alone.
	e4 := newPkgEnv(t, remote.RoleReadWrite, true)
	rec := e4.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/inventory", e4.newSession(t), "", map[string]any{"totpCode": e4.code(t)}, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("inventory removal: %d %s", rec.Code, rec.Body.String())
	}
}

// Section 6, Errors: hdlRelayErr maps the hub's ErrAgentNoPackages to 403
// not_granted with the packages text, and relayAuditMessage names the hub's
// packages refusals with their fixed texts.
func TestF5RelayErrorMapping(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	h := e.stack.h
	out := h.hdlRelayErr("kid", remote.Job{Op: remote.OpPackagesOptions}, remote.ErrAgentNoPackages)
	if out.Status != http.StatusForbidden || out.Code != remote.CodeNotGranted || out.Message != pkgrequest.ErrorText(remote.CodeNotGranted) || out.Audit != "packages requests were not granted" {
		t.Fatalf("hdlRelayErr(ErrAgentNoPackages) = %+v", out)
	}
	for err, want := range map[error]string{
		remote.ErrPackagesRequestOpen:     remote.ErrPackagesRequestOpen.Error(),
		remote.ErrPackagesRateLimited:     remote.ErrPackagesRateLimited.Error(),
		remote.ErrPackagesDraftsFull:      remote.ErrPackagesDraftsFull.Error(),
		remote.ErrPackagesInvalidAnswer:   "the machine sent an invalid answer",
		remote.ErrPackagesRequestNotFound: "package request not found",
		remote.ErrAgentNoPackages:         "packages requests were not granted",
	} {
		if got := relayAuditMessage(err); got != want {
			t.Fatalf("relayAuditMessage(%v) = %q, want %q", err, got, want)
		}
	}
	// An error the routes do not know: 503 hub_unavailable with a fixed
	// text, nothing of the error in the answer or the log.
	f := h.packagesRelayErr("kid", remote.Job{Op: remote.OpPackagesRequest}, errors.New("open C:/secret/path: denied"))
	if f.status != http.StatusServiceUnavailable || f.code != packagesCodeHubUnavailable || strings.Contains(f.msg+f.audit, "secret") {
		t.Fatalf("unknown error %+v", f)
	}
	if strings.Contains(e.webLog.String(), "secret") {
		t.Fatal("the error's text reached the log")
	}
}

// Section 6, Errors: through the real relay, a request no poll takes in
// time is 504 not_delivered (nothing stored, the send taken back) and a
// delivered one with no answer is 504 timeout (the record stays requested
// and unconfirmed). Slow: the hub's waits are 30 seconds.
func TestF5Relay504ThroughTheRealRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the hub's 30-second queue and run timeouts")
	}
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	cred := e.enroll(t, "brief", remote.RoleReadWrite, true)
	// One poll makes "brief" online; it never polls again.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://local/v1/agent/poll", nil)
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := (&http.Client{Transport: &localTransport{handler: e.hub.PublicHandler()}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	waitOnline(t, e.hub, "brief")
	e.child.setMute(true)

	var wg sync.WaitGroup
	var brief, kid *httptest.ResponseRecorder
	briefReq := dfRequest(t, http.MethodPost, pkgPath("brief", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": e.code(t)}, nil)
	kidReq := dfRequest(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": e.code(t)}, nil)
	start := time.Now()
	wg.Add(2)
	go func() { defer wg.Done(); brief = e.serve(briefReq) }()
	// The admin account takes each TOTP step once and never an older one
	// after a newer: kid's (later) code is checked only once brief's record
	// exists, that is after brief's code was accepted.
	waitFor(t, "brief's record", func() bool {
		l, err := e.hub.PackagesRequests("brief", nil)
		return err == nil && len(l) == 1
	})
	go func() { defer wg.Done(); kid = e.serve(kidReq) }()
	wg.Wait()
	if took := time.Since(start); took < 25*time.Second {
		t.Fatalf("answered after %v, before the hub's waits", took)
	}
	f5WantError(t, "never taken", brief, http.StatusGatewayTimeout, packagesCodeNotDelivered, packagesNotDeliveredText(remote.OpPackagesRequest))
	f5WantError(t, "never answered", kid, http.StatusGatewayTimeout, packagesCodeTimeout, packagesTimeoutText(remote.OpPackagesRequest))
	if l := e.list(t, "brief"); len(l) != 0 {
		t.Fatalf("an undelivered request was kept: %+v", l)
	}
	l := e.list(t, "kid")
	if len(l) != 1 || l[0].State != pkgrequest.StateRequested || !l[0].Unconfirmed {
		t.Fatalf("an unanswered request %+v", l)
	}
	entries := e.audit(t)
	if len(entries) != 2 {
		t.Fatalf("audit entries %+v", entries)
	}
	// Group 9: the machine's later report completes the unconfirmed record.
	if st := e.report(t, pkgrequest.Report{RequestID: l[0].ID, Rev: 1, State: pkgrequest.StateAwaitingApproval, Plan: f5Plan()}); st != http.StatusNoContent {
		t.Fatalf("late report: %d", st)
	}
	got := f5Request(t, "get after the late report", e.do(t, http.MethodGet, pkgPath("kid", "requests", l[0].ID), e.sess, "", nil, nil), http.StatusOK)
	if got.State != pkgrequest.StateAwaitingApproval || got.Unconfirmed || got.Plan == nil {
		t.Fatalf("after the late report %+v", got)
	}
	for _, a := range entries {
		if a.Op != auditOpPackagesRequest || a.Result != "error" {
			t.Fatalf("audit entry %+v", a)
		}
		want := relayAuditMessage(remote.ErrRelayTimeout)
		if a.Machine == "brief" {
			want = relayAuditMessage(remote.ErrNotDelivered)
		}
		if a.Error != want {
			t.Fatalf("audit entry %+v, want error %q", a, want)
		}
	}
}
