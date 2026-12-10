package web

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Section 12, groups 2, 3, 6, 9 and 10 on the web side: the six routes of
// section 6 through the real hub and a scripted child.

// Group 9: options answers the options the hub checked, for a session and a
// packages:request token; a read token cannot make the machine read its
// files; options is never audited.
func TestF5OptionsRelaysTheCheckedOptions(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	pkgTok := hdlNewToken(t, e.dir, "pkg", "packages:request")
	readTok := hdlNewToken(t, e.dir, "reader", "read")

	for _, who := range []struct {
		name string
		do   func() *http.Request
	}{
		{"session", func() *http.Request {
			return dfRequest(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil)
		}},
		{"packages:request token", func() *http.Request {
			return dfRequest(t, http.MethodPost, pkgPath("kid", "options"), nil, pkgTok, map[string]any{}, nil)
		}},
	} {
		rec := e.serve(who.do())
		if rec.Code != http.StatusOK {
			t.Fatalf("options (%s): %d %s", who.name, rec.Code, rec.Body.String())
		}
		got := dfDecode[pkgrequest.Options](t, rec)
		if !reflect.DeepEqual(got, *f5Options()) {
			t.Fatalf("options (%s): %+v", who.name, got)
		}
		// The answer has exactly the panel's shape.
		for _, key := range []string{`"file":{"found":true,"invalid":false,"needsReview":false,"groups":[{"name":"base","items":4}`, `"catalog":{"id":"envmgr-builtin","revision":12,"names":["git","ripgrep"]}`} {
			if !strings.Contains(rec.Body.String(), key) {
				t.Fatalf("options (%s): %s lacks %s", who.name, rec.Body.String(), key)
			}
		}
	}
	rec := e.do(t, http.MethodPost, pkgPath("kid", "options"), nil, readTok, map[string]any{}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("options with a read token: %d", rec.Code)
	}
	if n := e.child.count(remote.OpPackagesOptions); n != 2 {
		t.Fatalf("the child got %d options jobs, want 2", n)
	}
	if a := e.audit(t); len(a) != 0 {
		t.Fatalf("options wrote audit entries: %+v", a)
	}

	// An answer that fails the hub's check: 502 invalid_answer, nothing of it
	// passed on.
	e.child.setAnswer(func(job remote.Job) remote.Result {
		o := f5Options()
		o.File.Groups[0].Name = "Bad Name; rm -rf"
		return remote.Result{OK: true, Packages: &pkgrequest.Answer{Options: o}}
	})
	rec = e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil)
	f5WantError(t, "invalid options", rec, http.StatusBadGateway, remote.CodeInvalidAnswer, "the machine sent an invalid answer")
	if strings.Contains(rec.Body.String(), "rm -rf") {
		t.Fatalf("the invalid answer leaked: %s", rec.Body.String())
	}

	// A refusal: its status and fixed text, never the child's.
	e.child.setAnswer(pkgRefuse(remote.CodePrivileged))
	rec = e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil)
	f5WantError(t, "privileged", rec, http.StatusConflict, remote.CodePrivileged, pkgrequest.ErrorText(remote.CodePrivileged))
	e.noChildText(t, rec)
	if a := e.audit(t); len(a) != 0 {
		t.Fatalf("options wrote audit entries: %+v", a)
	}
}

// Group 3: without the hub's mirror of the packages allowance, options and
// create (session and token) answer 403 not_granted, the child receives no
// job and nothing is stored; cancel needs no grant.
func TestF5NoGrantRefusesOnTheHub(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, false)
	pkgTok := hdlNewToken(t, e.dir, "pkg", "packages:request")
	text := pkgrequest.ErrorText(remote.CodeNotGranted)

	f5WantError(t, "options", e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil), http.StatusForbidden, remote.CodeNotGranted, text)
	before := len(e.audit(t))
	f5WantError(t, "session create", e.create(t, "kid", map[string]any{"packageGroups": []string{"base"}}), http.StatusForbidden, remote.CodeNotGranted, text)
	wantAudit(t, "session create", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "groups=base")
	before = len(e.audit(t))
	f5WantError(t, "token create", e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{"git"}}), http.StatusForbidden, remote.CodeNotGranted, text)
	a := wantAudit(t, "token create", e.auditSince(t, before), auditOpPackagesRequest, "error", "token:pkg", "names=git")
	if a.Error != "packages requests were not granted" {
		t.Fatalf("audit error %q", a.Error)
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the child got %d jobs", n)
	}
	if l := e.list(t, "kid"); len(l) != 0 {
		t.Fatalf("records stored: %+v", l)
	}
}

// Group 9: a session's create is sent after the TOTP re-check: 202 with the
// request (planning once the machine took it), the job carries names and
// "admin" only, and one packages.request line names the id and the groups.
func TestF5SessionCreateSendsTheRequest(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	rec := e.create(t, "kid", map[string]any{"packageGroups": []string{"base", "dev"}})
	v := f5Request(t, "create", rec, http.StatusAccepted)
	if v.State != pkgrequest.StatePlanning || v.Machine != "kid" || v.RequestedBy != "admin" || v.DraftedBy != "" ||
		!reflect.DeepEqual(v.Spec.Groups, []string{"base", "dev"}) || v.Message != pkgrequest.Message(pkgrequest.StatePlanning, "") {
		t.Fatalf("request object %+v", v)
	}
	jobs := e.child.received()
	if len(jobs) != 1 {
		t.Fatalf("jobs %+v", jobs)
	}
	j := jobs[0]
	want := remote.JobArgs{RequestID: v.ID, PackageGroups: []string{"base", "dev"}, RequestedBy: "admin"}
	if j.Op != remote.OpPackagesRequest || !reflect.DeepEqual(j.Args, want) {
		t.Fatalf("job %+v", j)
	}
	wantAudit(t, "create", e.audit(t), auditOpPackagesRequest, "ok", "admin", "request="+v.ID+" groups=base,dev")
	// The list and get show it.
	l := e.list(t, "kid")
	if len(l) != 1 || l[0].ID != v.ID {
		t.Fatalf("list %+v", l)
	}
	got := f5Request(t, "get", e.do(t, http.MethodGet, pkgPath("kid", "requests", v.ID), e.sess, "", nil, nil), http.StatusOK)
	if got.State != pkgrequest.StatePlanning {
		t.Fatalf("get %+v", got)
	}
	// A report moves it; the API shows the hub's times and message only.
	if st := e.report(t, pkgrequest.Report{RequestID: v.ID, Rev: 1, State: pkgrequest.StateAwaitingApproval, Plan: f5Plan()}); st != http.StatusNoContent {
		t.Fatalf("report: %d", st)
	}
	got = f5Request(t, "get", e.do(t, http.MethodGet, pkgPath("kid", "requests", v.ID), e.sess, "", nil, nil), http.StatusOK)
	if got.State != pkgrequest.StateAwaitingApproval || got.Plan == nil || got.Plan.PlanID != f5PlanID || got.Message != pkgrequest.Message(pkgrequest.StateAwaitingApproval, "") {
		t.Fatalf("get after the report %+v", got)
	}
}

// Group 9 and C10 #16: the code is required first; then the hub's own
// refusals come before the code is verified, so they do not spend it; a
// wrong code is 401 with the session kept, the same code twice is 401, and
// the limiter answers 429. Each failed re-check is audited.
func TestF5CreateTOTPOrder(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	e.enroll(t, "ro", remote.RoleReadOnly, true)
	e.enroll(t, "bare", remote.RoleReadWrite, false)
	e.enroll(t, "sleepy", remote.RoleReadWrite, true)
	body := func(code string) map[string]any {
		b := map[string]any{"packageNames": []string{"git"}}
		if code != "" {
			b["totpCode"] = code
		}
		return b
	}

	before := len(e.audit(t))
	rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body(""), nil)
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != "totpCode is required" {
		t.Fatalf("no code: %d %s", rec.Code, rec.Body.String())
	}
	a := wantAudit(t, "no code", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	if a.Error != packagesTOTPFailed {
		t.Fatalf("audit %+v", a)
	}

	// One code, kept for the cheap refusals: none of them spends it.
	code := e.code(t)
	for _, c := range []struct {
		machine, code string
		status        int
	}{
		{"ghost", "not_found", http.StatusNotFound},
		{"bare", remote.CodeNotGranted, http.StatusForbidden},
		{"ro", remote.CodeReadOnly, http.StatusForbidden},
		{"sleepy", "offline", http.StatusConflict},
	} {
		before := len(e.audit(t))
		rec := e.do(t, http.MethodPost, pkgPath(c.machine, "requests"), e.newSession(t), "", body(code), nil)
		if rec.Code != c.status || dfDecode[f5Error](t, rec).Code != c.code {
			t.Fatalf("%s: %d %s, want %d %s", c.machine, rec.Code, rec.Body.String(), c.status, c.code)
		}
		wantAudit(t, c.machine, e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the child got %d jobs", n)
	}
	// The same code still works: the refusals did not claim its step.
	f5Request(t, "create with the kept code", e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body(code), nil), http.StatusAccepted)
	// request_open, also before the code: the code is not spent either.
	code2 := e.code(t)
	before = len(e.audit(t))
	f5WantError(t, "second open request", e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body(code2), nil),
		http.StatusConflict, remote.CodeRequestOpen, pkgrequest.ErrorText(remote.CodeRequestOpen))
	wantAudit(t, "request_open", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	id := e.list(t, "kid")[0].ID
	if rec := e.cancel(t, "kid", id); rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	// The machine's report closes it; then the kept code2 is accepted.
	if st := e.report(t, pkgrequest.Report{RequestID: id, Rev: 1, State: pkgrequest.StateCancelled, Reason: pkgrequest.ReasonByParent}); st != http.StatusNoContent {
		t.Fatalf("report: %d", st)
	}
	v := f5Request(t, "create with code2", e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body(code2), nil), http.StatusAccepted)
	if st := e.report(t, pkgrequest.Report{RequestID: v.ID, Rev: 1, State: pkgrequest.StateCancelled, Reason: pkgrequest.ReasonByParent}); st != http.StatusNoContent {
		t.Fatalf("report: %d", st)
	}

	// The same code twice: 401, audited.
	sess := e.newSession(t)
	before = len(e.audit(t))
	rec = e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body(code2), nil)
	if rec.Code != http.StatusUnauthorized || hdlErrorText(t, rec) != "invalid TOTP code" {
		t.Fatalf("replayed code: %d %s", rec.Code, rec.Body.String())
	}
	a = wantAudit(t, "replayed code", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "names=git")
	if a.Error != packagesTOTPFailed {
		t.Fatalf("audit %+v", a)
	}
	// A wrong code: 401, the session is kept.
	rec = e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", body(coreWrongTOTP(t, e.secret)), nil)
	if rec.Code != http.StatusUnauthorized || hdlErrorText(t, rec) != "invalid TOTP code" {
		t.Fatalf("wrong code: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests"), sess, "", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("the session after a wrong code: %d", rec.Code)
	}
	// The limiter: wrong codes until 429.
	locked := false
	for i := 0; i < 10 && !locked; i++ {
		rec = e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body(coreWrongTOTP(t, e.secret)), nil)
		locked = rec.Code == http.StatusTooManyRequests
	}
	if !locked {
		t.Fatalf("no lockout after wrong codes: %d", rec.Code)
	}
	if n := e.child.count(remote.OpPackagesRequest); n != 2 {
		t.Fatalf("the child got %d requests, want 2", n)
	}
}

// Group 9 and decision 3: a packages:request token only drafts: 202 held,
// nothing reaches the machine; a TOTP code from a token is 400; the token
// cannot send (403), may cancel its draft (200, audited as the token); a
// read token and tokens of other scopes get 403 on every POST.
func TestF5TokenDraftsOnly(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	pkgTok := hdlNewToken(t, e.dir, "ci", "packages:request")
	readTok := hdlNewToken(t, e.dir, "reader", "read")
	otherTok := hdlNewToken(t, e.dir, "other", "profiles:write", "hosts:write", "dotfiles:write", "webhooks:admin")

	rec := e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{"git"}, "totpCode": "123456"})
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != packagesTokenTOTP {
		t.Fatalf("token with a code: %d %s", rec.Code, rec.Body.String())
	}
	if a := e.audit(t); len(a) != 0 {
		t.Fatalf("a malformed request was audited: %+v", a)
	}
	v := f5Request(t, "draft", e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{"git", "ripgrep"}}), http.StatusAccepted)
	if v.State != pkgrequest.StateHeld || v.RequestedBy != "token:ci" || v.DraftedBy != "token:ci" {
		t.Fatalf("draft %+v", v)
	}
	if strings.Contains(e.do(t, http.MethodGet, pkgPath("kid", "requests", v.ID), e.sess, "", nil, nil).Body.String(), "Token") {
		t.Fatal("the draft's token id is shown")
	}
	wantAudit(t, "draft", e.audit(t), auditOpPackagesRequest, "ok", "token:ci", "request="+v.ID+" names=git,ripgrep")
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("a draft reached the machine: %d jobs", n)
	}
	// Send by a token: refused before any handler.
	rec = e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "send"), nil, pkgTok, map[string]any{}, nil)
	if rec.Code != http.StatusForbidden || hdlErrorText(t, rec) != hdlNotForTokens {
		t.Fatalf("token send: %d %s", rec.Code, rec.Body.String())
	}
	for _, tok := range []string{readTok, otherTok} {
		for _, p := range []string{pkgPath("kid", "options"), pkgPath("kid", "requests"), pkgPath("kid", "requests", v.ID, "cancel"), pkgPath("kid", "requests", v.ID, "send")} {
			if rec := e.do(t, http.MethodPost, p, nil, tok, map[string]any{}, nil); rec.Code != http.StatusForbidden {
				t.Fatalf("POST %s with a token of other scopes: %d", p, rec.Code)
			}
		}
	}
	// The read token lists and gets; the packages:request token does not.
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests"), nil, readTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("list with a read token: %d", rec.Code)
	}
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests", v.ID), nil, readTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("get with a read token: %d", rec.Code)
	}
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests"), nil, pkgTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("list with a packages:request token: %d", rec.Code)
	}
	before := len(e.audit(t))
	got := f5Request(t, "token cancel", e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "cancel"), nil, pkgTok, map[string]any{}, nil), http.StatusOK)
	if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonByParent {
		t.Fatalf("cancelled draft %+v", got)
	}
	wantAudit(t, "token cancel", e.auditSince(t, before), auditOpPackagesCancel, "ok", "token:ci", "request="+v.ID+" names=git,ripgrep")
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("a draft's cancel reached the machine: %d jobs", n)
	}
}

// Group 9 and 5: a session sends a held draft after the TOTP re-check: the
// job carries the drafting token as requestedBy; a second send is 409
// not_held; a draft of a revoked token becomes cancelled (token_revoked) on
// the next read, with no audit line of its own, and its send is 409
// request_final.
func TestF5SendHeldDraft(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	pkgTok := hdlNewToken(t, e.dir, "ci", "packages:request")
	v := f5Request(t, "draft", e.draft(t, "kid", pkgTok, map[string]any{"packageGroups": []string{"base"}}), http.StatusAccepted)

	before := len(e.audit(t))
	rec := e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "send"), e.newSession(t), "", map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != "totpCode is required" {
		t.Fatalf("send without a code: %d %s", rec.Code, rec.Body.String())
	}
	wantAudit(t, "send without a code", e.auditSince(t, before), auditOpPackagesSend, "error", "admin", "request="+v.ID)
	before = len(e.audit(t))
	rec = e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "send"), e.newSession(t), "", map[string]any{"totpCode": coreWrongTOTP(t, e.secret)}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("send with a wrong code: %d", rec.Code)
	}
	wantAudit(t, "send with a wrong code", e.auditSince(t, before), auditOpPackagesSend, "error", "admin", "request="+v.ID+" groups=base")

	before = len(e.audit(t))
	sent := f5Request(t, "send", e.send(t, "kid", v.ID), http.StatusAccepted)
	if sent.ID != v.ID || sent.State != pkgrequest.StatePlanning || sent.RequestedBy != "token:ci" || sent.DraftedBy != "token:ci" {
		t.Fatalf("sent %+v", sent)
	}
	wantAudit(t, "send", e.auditSince(t, before), auditOpPackagesSend, "ok", "admin", "request="+v.ID+" groups=base")
	jobs := e.child.received()
	if len(jobs) != 1 || jobs[0].Args.RequestedBy != "token:ci" || jobs[0].Args.RequestID != v.ID || !reflect.DeepEqual(jobs[0].Args.PackageGroups, []string{"base"}) {
		t.Fatalf("jobs %+v", jobs)
	}
	// Not held any more; the code is not spent (the refusal comes first).
	code := e.code(t)
	f5WantError(t, "second send", e.do(t, http.MethodPost, pkgPath("kid", "requests", v.ID, "send"), e.newSession(t), "", map[string]any{"totpCode": code}, nil),
		http.StatusConflict, pkgrequest.CodeNotHeld, pkgrequest.ErrorText(pkgrequest.CodeNotHeld))
	if st := e.report(t, pkgrequest.Report{RequestID: v.ID, Rev: 1, State: pkgrequest.StateCancelled, Reason: pkgrequest.ReasonByParent}); st != http.StatusNoContent {
		t.Fatalf("report: %d", st)
	}
	f5Request(t, "create with the kept code", e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": code}, nil), http.StatusAccepted)

	// A draft of a token that is revoked meanwhile.
	tmp := hdlNewToken(t, e.dir, "tmp", "packages:request")
	d := f5Request(t, "draft by tmp", e.draft(t, "kid", tmp, map[string]any{"packageNames": []string{"ripgrep"}}), http.StatusAccepted)
	revoke := e.do(t, http.MethodDelete, "/api/v1/tokens/tmp", e.sess, "", nil, nil)
	if revoke.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", revoke.Code, revoke.Body.String())
	}
	before = len(e.audit(t))
	got := f5Request(t, "get the revoked token's draft", e.do(t, http.MethodGet, pkgPath("kid", "requests", d.ID), e.sess, "", nil, nil), http.StatusOK)
	if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonTokenRevoked {
		t.Fatalf("draft of a revoked token %+v", got)
	}
	if a := e.auditSince(t, before); len(a) != 0 {
		t.Fatalf("the lazy cancel wrote audit lines: %+v", a)
	}
	f5WantError(t, "send the revoked token's draft", e.send(t, "kid", d.ID), http.StatusConflict, remote.CodeRequestFinal, pkgrequest.ErrorText(remote.CodeRequestFinal))
	// Unknown request and invalid id.
	f5WantError(t, "send an unknown request", e.send(t, "kid", strings.Repeat("e", 32)), http.StatusNotFound, "not_found", packagesRequestNotFound)
	if rec := e.send(t, "kid", "nothex"); rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != "invalid request id" {
		t.Fatalf("invalid id: %d %s", rec.Code, rec.Body.String())
	}
}

// Group 9: cancel. A held draft is cancelled on the hub; planning and
// awaiting_approval relay packages.cancel and answer the machine's state; a
// machine that does not have the request makes it cancelled
// (not_at_machine) and frees the machine; running and final answer 409; an
// offline machine 409; an unknown request 404.
func TestF5Cancel(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	v := f5Request(t, "create", e.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	before := len(e.audit(t))
	got := f5Request(t, "cancel planning", e.cancel(t, "kid", v.ID), http.StatusOK)
	if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonByParent || got.Message != pkgrequest.ErrorText(pkgrequest.ReasonByParent) {
		t.Fatalf("cancel answer %+v", got)
	}
	wantAudit(t, "cancel", e.auditSince(t, before), auditOpPackagesCancel, "ok", "admin", "request="+v.ID+" names=git")
	if n := e.child.count(remote.OpPackagesCancel); n != 1 {
		t.Fatalf("cancel jobs %d", n)
	}
	// The machine does not have it.
	e.child.setAnswer(func(job remote.Job) remote.Result {
		if job.Op == remote.OpPackagesCancel {
			return remote.Result{Code: remote.CodeUnknownRequest, Error: f5ChildText}
		}
		return pkgAnswer(job)
	})
	got = f5Request(t, "cancel unknown at the machine", e.cancel(t, "kid", v.ID), http.StatusOK)
	if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonNotAtMachine {
		t.Fatalf("not_at_machine %+v", got)
	}
	// Freed at once: a new request goes.
	v2 := f5Request(t, "create after not_at_machine", e.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	// Final: 409 request_final, nothing relayed.
	n := e.child.count(remote.OpPackagesCancel)
	f5WantError(t, "cancel final", e.cancel(t, "kid", v.ID), http.StatusConflict, remote.CodeRequestFinal, pkgrequest.ErrorText(remote.CodeRequestFinal))
	// Running: 409 running, nothing relayed.
	e.toRunning(t, v2.ID)
	before = len(e.audit(t))
	f5WantError(t, "cancel running", e.cancel(t, "kid", v2.ID), http.StatusConflict, remote.CodeRunning, pkgrequest.ErrorText(remote.CodeRunning))
	wantAudit(t, "cancel running", e.auditSince(t, before), auditOpPackagesCancel, "error", "admin", "request="+v2.ID+" names=git")
	if e.child.count(remote.OpPackagesCancel) != n {
		t.Fatal("a cancel of a final or running request was relayed")
	}
	// The machine answers running or request_final itself.
	for _, c := range []struct{ code, state string }{{remote.CodeRunning, ""}, {remote.CodeRequestFinal, pkgrequest.StateRejected}} {
		e2 := newPkgEnv(t, remote.RoleReadWrite, true)
		r := f5Request(t, "create", e2.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
		code, state := c.code, c.state
		e2.child.setAnswer(func(job remote.Job) remote.Result {
			if job.Op != remote.OpPackagesCancel {
				return pkgAnswer(job)
			}
			res := remote.Result{Code: code, Error: f5ChildText}
			if state != "" {
				res.Packages = &pkgrequest.Answer{RequestID: job.Args.RequestID, State: state}
			}
			return res
		})
		rec := e2.cancel(t, "kid", r.ID)
		f5WantError(t, "machine answers "+code, rec, http.StatusConflict, code, pkgrequest.ErrorText(code))
		e2.noChildText(t, rec)
	}
	// Unknown request, invalid id, offline machine.
	f5WantError(t, "cancel unknown", e.cancel(t, "kid", strings.Repeat("d", 32)), http.StatusNotFound, "not_found", packagesRequestNotFound)
	f5WantError(t, "cancel on an unknown machine", e.cancel(t, "ghost", strings.Repeat("d", 32)), http.StatusNotFound, "not_found", "machine not found")
	if rec := e.cancel(t, "kid", strings.Repeat("D", 32)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid id: %d", rec.Code)
	}
	e3 := newPkgEnv(t, remote.RoleReadWrite, true)
	r := f5Request(t, "create", e3.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	e3.enroll(t, "sleepy", remote.RoleReadWrite, true)
	if err := e3.state.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	_ = r
	// a revoked machine is unknown (404), its records gone with it
	f5WantError(t, "cancel on a revoked machine", e3.cancel(t, "kid", r.ID), http.StatusNotFound, "not_found", "machine not found")
}

// Group 10 and section 6, Errors: every code a machine may refuse a request
// with answers its status and the hub's fixed text, never the child's;
// unknown_package carries the name only when the request named it; an
// older child answers 409 unknown_operation with the update text and the
// hub record is deleted.
func TestF5ChildCodesAnswerFixedTexts(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	cases := []struct {
		code   string
		status int
	}{
		{remote.CodeRequestOpen, http.StatusConflict},
		{remote.CodeRateLimited, http.StatusTooManyRequests},
		{remote.CodePlannerBusy, http.StatusConflict},
		{remote.CodeRequestFinal, http.StatusConflict},
		{remote.CodeUnknownGroup, http.StatusConflict},
		{remote.CodeUnknownPackage, http.StatusConflict},
		{remote.CodeNoPackageFile, http.StatusConflict},
		{remote.CodeFileInvalid, http.StatusConflict},
		{remote.CodeNeedsReview, http.StatusConflict},
		{remote.CodePlanTooLarge, http.StatusConflict},
		{remote.CodePackagesUnavailable, http.StatusConflict},
		{remote.CodeNotGranted, http.StatusForbidden},
		{remote.CodeUnknownOperation, http.StatusConflict},
		{remote.CodeReadOnly, http.StatusForbidden},
		{remote.CodePrivileged, http.StatusConflict},
	}
	for _, c := range cases {
		e.child.setAnswer(pkgRefuse(c.code))
		before := len(e.audit(t))
		rec := e.create(t, "kid", map[string]any{"packageNames": []string{"git"}})
		f5WantError(t, c.code, rec, c.status, c.code, pkgrequest.ErrorText(c.code))
		a := wantAudit(t, c.code, e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "")
		if a.Error != pkgrequest.ErrorText(c.code) {
			t.Fatalf("%s: audit error %q", c.code, a.Error)
		}
		e.noChildText(t, rec)
		// The machine stored nothing, so neither does the hub.
		for _, r := range e.list(t, "kid") {
			if r.State == pkgrequest.StateRequested || r.State == pkgrequest.StatePlanning {
				t.Fatalf("%s: a refused request is still open: %+v", c.code, r)
			}
		}
		if c.code == remote.CodeNotGranted {
			// The hub drops its mirror on a not_granted answer: allow again.
			rec, err := e.state.Agent("kid")
			if err != nil {
				t.Fatal(err)
			}
			if err := e.state.SetLocalCap(rec, remote.CapPackages, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if l := e.list(t, "kid"); len(l) != 0 {
		t.Fatalf("refused requests kept: %+v", l)
	}
	// A code the hub does not let through, then an OK answer that names
	// another request: 502 invalid_answer, never the child's text; the
	// record stays requested and unconfirmed (the machine may have stored
	// it) until a cancel the machine does not know frees it.
	for _, bad := range []func(remote.Job) remote.Result{
		pkgRefuse("git_failed"),
		func(job remote.Job) remote.Result {
			return remote.Result{OK: true, Error: f5ChildText, Packages: &pkgrequest.Answer{RequestID: strings.Repeat("f", 32), State: pkgrequest.StatePlanning}}
		},
	} {
		e.child.setAnswer(bad)
		before := len(e.audit(t))
		rec := e.create(t, "kid", map[string]any{"packageNames": []string{"git"}})
		f5WantError(t, "invalid answer", rec, http.StatusBadGateway, remote.CodeInvalidAnswer, "the machine sent an invalid answer")
		wantAudit(t, "invalid answer", e.auditSince(t, before), auditOpPackagesRequest, "error", "admin", "")
		e.noChildText(t, rec)
		l := e.list(t, "kid") // newest first
		if len(l) == 0 || l[0].State != pkgrequest.StateRequested || !l[0].Unconfirmed {
			t.Fatalf("after an invalid answer %+v", l)
		}
		e.child.setAnswer(func(job remote.Job) remote.Result { return remote.Result{Code: remote.CodeUnknownRequest} })
		got := f5Request(t, "cancel after an invalid answer", e.cancel(t, "kid", l[0].ID), http.StatusOK)
		if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonNotAtMachine {
			t.Fatalf("cancel after an invalid answer %+v", got)
		}
	}
	// Each env below replaces the TOTP clock, so they come last.
	// unknown_package with a name: kept when the request named it.
	for _, c := range []struct {
		name string
		want bool
	}{{"ripgrep", true}, {"other", false}} {
		e2 := newPkgEnv(t, remote.RoleReadWrite, true)
		name := c.name
		e2.child.setAnswer(func(job remote.Job) remote.Result {
			return remote.Result{Code: remote.CodeUnknownPackage, Error: f5ChildText, Packages: &pkgrequest.Answer{Name: name}}
		})
		rec := e2.create(t, "kid", map[string]any{"packageNames": []string{"git", "ripgrep"}})
		got := f5WantError(t, "unknown_package "+c.name, rec, http.StatusConflict, remote.CodeUnknownPackage, pkgrequest.ErrorText(remote.CodeUnknownPackage))
		if c.want && (got.Name == nil || *got.Name != c.name) || !c.want && got.Name != nil {
			t.Fatalf("unknown_package %s: body %s", c.name, rec.Body.String())
		}
	}
}

// Group 6: a read-only binding refuses create on the hub (403 read_only,
// before the TOTP code) and allows options and cancel.
func TestF5ReadOnlyBinding(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadOnly, true)
	rec := e.do(t, http.MethodPost, pkgPath("kid", "options"), e.sess, "", map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("options on a read-only binding: %d %s", rec.Code, rec.Body.String())
	}
	code := e.code(t)
	f5WantError(t, "create", e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", map[string]any{"packageNames": []string{"git"}, "totpCode": code}, nil),
		http.StatusForbidden, remote.CodeReadOnly, pkgrequest.ErrorText(remote.CodeReadOnly))
	pkgTok := hdlNewToken(t, e.dir, "ci", "packages:request")
	f5WantError(t, "draft", e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{"git"}}),
		http.StatusForbidden, remote.CodeReadOnly, pkgrequest.ErrorText(remote.CodeReadOnly))
	if n := e.child.count(remote.OpPackagesRequest); n != 0 {
		t.Fatalf("the child got %d requests", n)
	}
	// The child's own read_only answer (a hostile or stale hub record) maps
	// the same way.
	e2 := newPkgEnv(t, remote.RoleReadWrite, true)
	e2.child.setAnswer(pkgRefuse(remote.CodeReadOnly))
	f5WantError(t, "child read_only", e2.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusForbidden, remote.CodeReadOnly, pkgrequest.ErrorText(remote.CodeReadOnly))
	// A cancel works on a read-only binding (the hub does not refuse it).
	e2.child.setAnswer(pkgAnswer)
	v := f5Request(t, "create", e2.create(t, "kid", map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	f5Request(t, "cancel", e2.cancel(t, "kid", v.ID), http.StatusOK)
}

// Group 2: no body may name a command, a manager, a file, a catalog, a
// repository, a path, a URL or an engine flag: 400 before anything is
// relayed, stored or audited.
func TestF5BodiesNameNothingElse(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	pkgTok := hdlNewToken(t, e.dir, "ci", "packages:request")
	d := f5Request(t, "draft", e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{"git"}}), http.StatusAccepted)
	before := len(e.audit(t))
	for _, key := range []string{"via", "file", "catalog", "manager", "command", "repo", "url", "path", "options", "yes", "all", "refresh"} {
		for _, c := range []struct {
			path string
			body map[string]any
		}{
			{pkgPath("kid", "options"), map[string]any{}},
			{pkgPath("kid", "requests"), map[string]any{"packageNames": []string{"git"}, "totpCode": e.code(t)}},
			{pkgPath("kid", "requests", d.ID, "send"), map[string]any{"totpCode": e.code(t)}},
			{pkgPath("kid", "requests", d.ID, "cancel"), map[string]any{}},
		} {
			c.body[key] = "x"
			if rec := e.do(t, http.MethodPost, c.path, e.newSession(t), "", c.body, nil); rec.Code != http.StatusBadRequest {
				t.Fatalf("%s with %q: %d %s", c.path, key, rec.Code, rec.Body.String())
			}
		}
	}
	// Sizes, duplicates, invalid names and both lists.
	for _, body := range []map[string]any{
		{},
		{"packageGroups": []string{}},
		{"packageGroups": []string{"base"}, "packageNames": []string{"git"}},
		{"packageNames": []string{"git", "git"}},
		{"packageNames": []string{"Git"}},
		{"packageNames": []string{"../etc"}},
		{"packageGroups": make([]string, 17)},
		{"packageNames": make([]string, 33)},
	} {
		body["totpCode"] = e.code(t)
		if rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.newSession(t), "", body, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("create %v: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if rec := e.do(t, http.MethodPost, pkgPath("-bad", "options"), e.sess, "", map[string]any{}, nil); rec.Code != http.StatusBadRequest || hdlErrorText(t, rec) != "invalid machine name" {
		t.Fatalf("invalid machine: %d %s", rec.Code, rec.Body.String())
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the child got %d jobs", n)
	}
	if a := e.auditSince(t, before); len(a) != 0 {
		t.Fatalf("malformed requests were audited: %+v", a)
	}
	// Over 1 MiB: 413.
	big := `{"packageNames":["git"],"totpCode":"` + strings.Repeat("1", 1<<20) + `"}`
	if rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), e.sess, "", big, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body over 1 MiB: %d", rec.Code)
	}
}

// Group 9: list newest first, get, 404 for an unknown machine or request,
// 400 for an invalid id; reads are never audited.
func TestF5ListAndGet(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	pkgTok := hdlNewToken(t, e.dir, "ci", "packages:request")
	var ids []string
	for _, n := range []string{"git", "ripgrep", "jq"} {
		ids = append(ids, f5Request(t, "draft", e.draft(t, "kid", pkgTok, map[string]any{"packageNames": []string{n}}), http.StatusAccepted).ID)
		time.Sleep(5 * time.Millisecond) // distinct creation times
	}
	before := len(e.audit(t))
	l := e.list(t, "kid")
	if len(l) != 3 {
		t.Fatalf("list %+v", l)
	}
	for i := range l {
		if l[i].ID != ids[len(ids)-1-i] {
			t.Fatalf("list order: %v, created %v", l, ids)
		}
	}
	rec := e.do(t, http.MethodGet, pkgPath("ghost", "requests"), e.sess, "", nil, nil)
	f5WantError(t, "list unknown machine", rec, http.StatusNotFound, "not_found", "machine not found")
	f5WantError(t, "get unknown request", e.do(t, http.MethodGet, pkgPath("kid", "requests", strings.Repeat("a", 32)), e.sess, "", nil, nil), http.StatusNotFound, "not_found", packagesRequestNotFound)
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests", "zz"), e.sess, "", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid id: %d", rec.Code)
	}
	if rec := e.do(t, http.MethodGet, pkgPath("kid", "requests"), nil, "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("list without a session: %d", rec.Code)
	}
	if a := e.auditSince(t, before); len(a) != 0 {
		t.Fatalf("reads were audited: %+v", a)
	}
	// An empty machine lists [] (never null).
	e.enroll(t, "fresh", remote.RoleReadWrite, true)
	rec = e.do(t, http.MethodGet, pkgPath("fresh", "requests"), e.sess, "", nil, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"requests":[]}` {
		t.Fatalf("empty list: %d %s", rec.Code, rec.Body.String())
	}
}

// Section 6, "Not served": the web listener never serves the child's report
// route (404, not the panel's page).
func TestF5WebListenerServesNoReportRoute(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	for _, auth := range []string{"", "Bearer " + e.cred} {
		r := coreRequest(http.MethodPost, "/v1/agent/packages/report", []byte(`{}`), nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		rec := e.serve(r)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("report on the web listener: %d %s", rec.Code, rec.Body.String())
		}
	}
}
