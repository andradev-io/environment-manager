package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// coreLogin posts a login body from ip.
func (e *coreEnv) coreLogin(t *testing.T, ip string, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return e.coreServe(coreFrom(coreRequest(http.MethodPost, "/api/v1/login", coreJSON(t, body), nil), ip))
}

// coreWantLoginFailed checks that exactly want admin.login_failed events
// were emitted so far, the last one for ip, each with only user and ip.
func (e *coreEnv) coreWantLoginFailed(t *testing.T, want int, ip, after string) {
	t.Helper()
	events := e.notifier.coreNamed("admin.login_failed")
	if len(events) != want {
		t.Fatalf("after %s: %d admin.login_failed events, want %d", after, len(events), want)
	}
	if want == 0 {
		return
	}
	last := events[len(events)-1].fields
	if len(last) != 2 || last["user"] != admin.DefaultUsername || last["ip"] != ip {
		t.Fatalf("after %s: event fields %v, want only user=%s ip=%s", after, last, admin.DefaultUsername, ip)
	}
}

// admin.login_failed is emitted for a wrong password, a wrong TOTP code, a
// wrong recovery code and missing credentials, and once for each lock that
// refuses attempts; never for a malformed body or a success. The fields are
// the user and the IP only (no password, code or session id).
func TestCoreLoginFailedEmittedForEveryRefusal(t *testing.T) {
	e := coreNewEnv(t)
	secret := e.coreSecret(t)
	steps := []struct {
		name string
		body map[string]string
	}{
		{"wrong password", map[string]string{"username": "admin", "password": "wrong-password", "totpCode": coreWrongTOTP(t, secret)}},
		{"wrong TOTP code", map[string]string{"username": "admin", "password": testPassword, "totpCode": coreWrongTOTP(t, secret)}},
		{"wrong recovery code", map[string]string{"username": "admin", "password": testPassword, "recoveryCode": "not-a-recovery-code"}},
		{"missing second factor", map[string]string{"username": "admin", "password": testPassword}},
	}
	for i, s := range steps {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		rec := e.coreLogin(t, ip, s.body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: got %d, want 401", s.name, rec.Code)
		}
		e.coreWantLoginFailed(t, i+1, ip, s.name)
	}
	// Not counted, not reported: a malformed body and both codes at once.
	if rec := e.coreServe(coreFrom(coreRequest(http.MethodPost, "/api/v1/login", []byte("{not json"), nil), "10.0.1.1")); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d", rec.Code)
	}
	if rec := e.coreLogin(t, "10.0.1.1", map[string]string{"username": "admin", "password": testPassword, "totpCode": "123456", "recoveryCode": "x"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("both codes: %d", rec.Code)
	}
	e.coreWantLoginFailed(t, len(steps), "10.0.0.4", "refused bodies")

	// Six more failures from fresh addresses reach the account limit (10).
	for i := 0; i < 6; i++ {
		ip := fmt.Sprintf("10.0.2.%d", i+1)
		if rec := e.coreLogin(t, ip, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+5, rec.Code)
		}
	}
	e.coreWantLoginFailed(t, 10, "10.0.2.6", "ten failures")
	// The account is locked: the first refused attempt is reported, with
	// Retry-After; further refusals of the same lock are not.
	rec := e.coreLogin(t, "10.0.3.1", map[string]string{"username": "admin", "password": testPassword, "totpCode": "000000"})
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("locked account: %d Retry-After=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
	e.coreWantLoginFailed(t, 11, "10.0.3.1", "the first refusal of the lock")
	if rec := e.coreLogin(t, "10.0.3.2", map[string]string{"username": "admin", "password": testPassword, "totpCode": "000000"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second refusal: %d", rec.Code)
	}
	e.coreWantLoginFailed(t, 11, "10.0.3.1", "a second refusal of the same lock")
	for _, ev := range e.notifier.coreNamed("admin.login_failed") {
		for k, v := range ev.fields {
			if strings.Contains(v, testPassword) || strings.Contains(v, e.sess.ID) || (k != "user" && k != "ip") {
				t.Fatalf("event carries more than the user and ip: %v", ev.fields)
			}
		}
	}
}

// A successful login, by TOTP or by recovery code, emits nothing.
func TestCoreSuccessfulLoginEmitsNothing(t *testing.T) {
	e := coreNewEnv(t)
	code, _ := totpCode(t, e.coreSecret(t))
	if rec := e.coreLogin(t, "10.0.0.1", map[string]string{"username": "admin", "password": testPassword, "totpCode": code}); rec.Code != http.StatusOK {
		t.Fatalf("TOTP login: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.coreLogin(t, "10.0.0.1", map[string]string{"username": "admin", "password": testPassword, "recoveryCode": e.recovery[0]}); rec.Code != http.StatusOK {
		t.Fatalf("recovery login: %d %s", rec.Code, rec.Body.String())
	}
	e.coreWantLoginFailed(t, 0, "", "two successful logins")
}

// A refused locked-out attempt on the IP lock is reported once per lock too.
func TestCoreLoginIPLockReportedOnce(t *testing.T) {
	e := coreNewEnv(t)
	const ip = "10.9.9.9"
	for i := 0; i < 5; i++ {
		if rec := e.coreLogin(t, ip, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+1, rec.Code)
		}
	}
	// The first IP lock lasts one second: both refusals below happen well
	// within it, as in-process requests without any credential check.
	first := e.coreLogin(t, ip, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"})
	second := e.coreLogin(t, ip, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"})
	if first.Code != http.StatusTooManyRequests || second.Code != http.StatusTooManyRequests {
		t.Fatalf("refusals: %d, %d, want 429 twice", first.Code, second.Code)
	}
	if first.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After %q, want 1", first.Header().Get("Retry-After"))
	}
	e.coreWantLoginFailed(t, 6, ip, "five failures and two refusals of one lock")
}

// The TOTP step used to log in is used up in the new session: the first
// re-check cannot take the login code again, the next step's code works.
func TestCoreLoginTOTPCodeRefusedByFirstRecheck(t *testing.T) {
	e := coreNewEnv(t)
	invSecret, _, err := e.hub.State().CreateInvite("m1", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := e.hub.State().Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	const value = "core-login-recheck-value"
	startAgent(t, func(ctx context.Context) { runFakeAgent(ctx, e.hub.PublicHandler(), cred, value) })
	waitOnline(t, e.hub, "m1")
	if err := e.hub.State().SaveInventory("m1", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "p1", VarNames: []string{"V"}}},
	}); err != nil {
		t.Fatal(err)
	}
	secret := e.coreSecret(t)
	code, step := totpCode(t, secret)
	login := e.coreLogin(t, "10.0.0.1", map[string]string{"username": "admin", "password": testPassword, "totpCode": code})
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	var sessionID, csrf string
	for _, c := range login.Result().Cookies() {
		switch c.Name {
		case sessionCookieName:
			sessionID = c.Value
		case csrfCookieName:
			csrf = c.Value
		}
	}
	sess, err := e.sessMgr.Validate(sessionID)
	if err != nil {
		t.Fatalf("login session: %v", err)
	}
	if sess.LastTOTPStep < step {
		t.Fatalf("the login step %d is not used up in the session (last step %d)", step, sess.LastTOTPStep)
	}
	reveal := func(code string) *httptest.ResponseRecorder {
		r := coreRequest(http.MethodPost, "/api/v1/profiles/p1/reveal", coreJSON(t, revealRequest{Machine: "m1", Variable: "V", TOTPCode: code}), nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
		r.Header.Set("X-CSRF-Token", csrf)
		return e.coreServe(coreFrom(r, "10.0.0.1"))
	}
	if rec := reveal(code); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), value) {
		t.Fatalf("re-check with the login code: %d %s, want 401", rec.Code, rec.Body.String())
	}
	next := coreTOTPCodeAt(t, secret, sess.LastTOTPStep+1)
	if rec := reveal(next); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), value) {
		t.Fatalf("re-check with the next step's code: %d %s", rec.Code, rec.Body.String())
	}
}

// A recovery-code login has no TOTP step to use up: the first re-check takes
// the current code.
func TestCoreRecoveryLoginLeavesTOTPFree(t *testing.T) {
	e := coreNewEnv(t)
	login := e.coreLogin(t, "10.0.0.1", map[string]string{"username": "admin", "password": testPassword, "recoveryCode": e.recovery[0]})
	if login.Code != http.StatusOK {
		t.Fatalf("recovery login: %d %s", login.Code, login.Body.String())
	}
	for _, c := range login.Result().Cookies() {
		if c.Name != sessionCookieName {
			continue
		}
		sess, err := e.sessMgr.Validate(c.Value)
		if err != nil {
			t.Fatal(err)
		}
		if sess.LastTOTPStep != 0 {
			t.Fatalf("recovery login used up TOTP step %d", sess.LastTOTPStep)
		}
		return
	}
	t.Fatal("no session cookie")
}
