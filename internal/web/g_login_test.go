package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase G test group 1 (G1 login): username, the same refusal for every
// wrong part, the counting, the recovery-code scan, the event's user field
// and the credential-check slots.

const gUser = "vini"

// gLoginEnv is coreNewEnv with the admin renamed to gUser (the admin id is
// kept). It returns the env, the TOTP secret and fresh recovery codes.
func gLoginEnv(t *testing.T) (*coreEnv, string, []string) {
	t.Helper()
	e := coreNewEnv(t)
	codes, creds, err := admin.ReinitCreds(e.dir, gUser, testPassword, true)
	if err != nil {
		t.Fatal(err)
	}
	return e, creds.TOTPSecret, codes
}

// gCountChecks counts the argon2id verifications and the recovery-code
// bcrypt comparisons the login makes (one per stored hash for a scan or a
// consume; admin's own tests show both visit every hash).
type gCounts struct{ verify, compares atomic.Int64 }

func gCountChecks(t *testing.T) *gCounts {
	t.Helper()
	c := &gCounts{}
	pv, ps, pc := loginVerifyPassword, loginScanRecovery, loginConsumeRecovery
	loginVerifyPassword = func(hash, pw string) (bool, error) { c.verify.Add(1); return pv(hash, pw) }
	loginScanRecovery = func(creds *admin.AdminCreds, code string) bool {
		c.compares.Add(int64(len(creds.RecoveryCodes)))
		return ps(creds, code)
	}
	loginConsumeRecovery = func(dir, code string) (bool, error) {
		if cr, err := admin.LoadCreds(dir); err == nil {
			c.compares.Add(int64(len(cr.RecoveryCodes)))
		}
		return pc(dir, code)
	}
	t.Cleanup(func() { loginVerifyPassword, loginScanRecovery, loginConsumeRecovery = pv, ps, pc })
	return c
}

// gWrongParts are login bodies that are each wrong in one part.
func gWrongParts(t *testing.T, secret string, codes []string) []struct {
	name string
	body map[string]string
} {
	good := func() string { return coreWrongTOTP(t, secret) }
	return []struct {
		name string
		body map[string]string
	}{
		{"wrong username", map[string]string{"username": "admin", "password": testPassword, "totpCode": good()}},
		{"empty username", map[string]string{"username": "", "password": testPassword, "totpCode": good()}},
		{"missing username key", map[string]string{"password": testPassword, "totpCode": good()}},
		{"wrong password", map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": good()}},
		{"wrong TOTP code", map[string]string{"username": gUser, "password": testPassword, "totpCode": coreWrongTOTP(t, secret)}},
		{"wrong recovery code", map[string]string{"username": gUser, "password": testPassword, "recoveryCode": "zzzzzzzzzzzzzzzz"}},
		{"missing second factor", map[string]string{"username": gUser, "password": testPassword}},
	}
}

func TestGLoginEveryWrongPartIsTheSameFailure(t *testing.T) {
	e, secret, codes := gLoginEnv(t)
	var body string
	for i, s := range gWrongParts(t, secret, codes) {
		ip := fmt.Sprintf("10.7.0.%d", i+1)
		// Four failures leave the IP open, the fifth locks it: each failure
		// counts exactly once against the IP.
		for n := 1; n <= 5; n++ {
			rec := e.coreLogin(t, ip, s.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s #%d: %d %s", s.name, n, rec.Code, rec.Body.String())
			}
			if body == "" {
				body = rec.Body.String()
			}
			if rec.Body.String() != body || body != "{\"error\":\"invalid credentials\"}\n" {
				t.Fatalf("%s: body %q differs from %q", s.name, rec.Body.String(), body)
			}
		}
		if rec := e.coreLogin(t, ip, s.body); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: the IP was not locked after 5 failures: %d", s.name, rec.Code)
		}
		e.stack.h.limiter.SuccessAccount(admin.AccountKey) // keep the account open for the next case
	}
}

// Ten failures of any mix lock the one account, for every username.
func TestGLoginAccountLockAnyMix(t *testing.T) {
	e, secret, codes := gLoginEnv(t)
	parts := gWrongParts(t, secret, codes)
	for i := 0; i < 10; i++ {
		s := parts[i%len(parts)]
		if rec := e.coreLogin(t, fmt.Sprintf("10.8.0.%d", i+1), s.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d (%s): %d", i+1, s.name, rec.Code)
		}
	}
	code := coreTOTPCodeAt(t, secret, time.Now().Unix()/30)
	for _, user := range []string{gUser, "admin", "someone"} {
		rec := e.coreLogin(t, "10.8.1.1", map[string]string{"username": user, "password": testPassword, "totpCode": code})
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("%s after 10 failures: %d", user, rec.Code)
		}
	}
	// The lock refusal names the stored username.
	ev := e.notifier.coreNamed("admin.login_failed")
	if last := ev[len(ev)-1].fields; last["user"] != gUser || last["ip"] != "10.8.1.1" {
		t.Fatalf("lock refusal event %v", last)
	}
}

func TestGLoginArgonRunsForEveryCompleteRequest(t *testing.T) {
	e, secret, codes := gLoginEnv(t)
	c := gCountChecks(t)
	for i, s := range gWrongParts(t, secret, codes) {
		c.verify.Store(0)
		e.coreLogin(t, fmt.Sprintf("10.9.0.%d", i+1), s.body)
		if c.verify.Load() != 1 {
			t.Fatalf("%s: %d argon2id verifications, want 1", s.name, c.verify.Load())
		}
	}
}

func TestGLoginSuccess(t *testing.T) {
	e, secret, codes := gLoginEnv(t)
	code := coreTOTPCodeAt(t, secret, time.Now().Unix()/30)
	rec := e.coreLogin(t, "10.1.0.1", map[string]string{"username": gUser, "password": testPassword, "totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"username":"vini"`) {
		t.Fatalf("answer %s has no username", rec.Body.String())
	}
	sess := gSessionOf(t, e, rec)
	creds, _ := admin.LoadCreds(e.dir)
	if sess.User != gUser || sess.AdminID != creds.AdminID || sess.AdminID == "" {
		t.Fatalf("session %+v", sess)
	}
	// The probe names the username.
	probe := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	probe.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	if r := e.coreServe(probe); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"username":"vini"`) {
		t.Fatalf("probe: %d %s", r.Code, r.Body.String())
	}
	// A recovery login with the username works and consumes one code.
	rec = e.coreLogin(t, "10.1.0.2", map[string]string{"username": gUser, "password": testPassword, "recoveryCode": codes[0]})
	if rec.Code != http.StatusOK {
		t.Fatalf("recovery login: %d %s", rec.Code, rec.Body.String())
	}
	if c, _ := admin.LoadCreds(e.dir); len(c.RecoveryCodes) != 9 {
		t.Fatalf("%d codes left, want 9", len(c.RecoveryCodes))
	}
	// With a wrong username it consumes none.
	if rec := e.coreLogin(t, "10.1.0.3", map[string]string{"username": "admin", "password": testPassword, "recoveryCode": codes[1]}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("recovery with a wrong username: %d", rec.Code)
	}
	if c, _ := admin.LoadCreds(e.dir); len(c.RecoveryCodes) != 9 {
		t.Fatalf("%d codes left after a wrong username, want 9", len(c.RecoveryCodes))
	}
}

// gSessionOf returns the session a login answer set.
func gSessionOf(t *testing.T, e *coreEnv, rec *httptest.ResponseRecorder) *admin.Session {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			s, err := e.sessMgr.Validate(c.Value)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
	}
	t.Fatal("no session cookie")
	return nil
}

// A request with a recovery code costs one bcrypt comparison per stored
// hash whichever part was wrong; a TOTP request costs none.
func TestGLoginRecoveryTiming(t *testing.T) {
	e, secret, codes := gLoginEnv(t)
	c := gCountChecks(t)
	cases := []struct {
		name string
		body map[string]string
	}{
		{"wrong username", map[string]string{"username": "admin", "password": testPassword, "recoveryCode": codes[0]}},
		{"wrong password", map[string]string{"username": gUser, "password": "wrong-password!", "recoveryCode": codes[0]}},
		{"wrong code", map[string]string{"username": gUser, "password": testPassword, "recoveryCode": "zzzzzzzzzzzzzzzz"}},
		{"right code", map[string]string{"username": gUser, "password": testPassword, "recoveryCode": codes[0]}},
	}
	for i, tc := range cases {
		cr, _ := admin.LoadCreds(e.dir)
		c.compares.Store(0)
		e.coreLogin(t, fmt.Sprintf("10.2.0.%d", i+1), tc.body)
		if c.compares.Load() != int64(len(cr.RecoveryCodes)) {
			t.Fatalf("%s: %d comparisons, want %d", tc.name, c.compares.Load(), len(cr.RecoveryCodes))
		}
	}
	c.compares.Store(0)
	e.coreLogin(t, "10.2.1.1", map[string]string{"username": "admin", "password": testPassword, "totpCode": coreWrongTOTP(t, secret)})
	e.coreLogin(t, "10.2.1.2", map[string]string{"username": gUser, "password": testPassword, "totpCode": coreWrongTOTP(t, secret)})
	if c.compares.Load() != 0 {
		t.Fatalf("TOTP requests made %d comparisons", c.compares.Load())
	}
}

// admin.login_failed names the stored username for a wrong password or
// code, "(unknown)" for a wrong or missing username; the typed text appears
// nowhere.
func TestGLoginFailedEventUser(t *testing.T) {
	e, secret, _ := gLoginEnv(t)
	const typed = "typed-name-canary-9x"
	cases := []struct {
		body map[string]string
		want string
	}{
		{map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"}, gUser},
		{map[string]string{"username": gUser, "password": testPassword, "totpCode": coreWrongTOTP(t, secret)}, gUser},
		{map[string]string{"username": typed, "password": testPassword, "totpCode": "000000"}, "(unknown)"},
		{map[string]string{"username": "", "password": testPassword, "totpCode": "000000"}, "(unknown)"},
		{map[string]string{"password": typed, "totpCode": "000000"}, "(unknown)"},
	}
	for i, c := range cases {
		ip := fmt.Sprintf("10.3.0.%d", i+1)
		e.coreLogin(t, ip, c.body)
		ev := e.notifier.coreNamed("admin.login_failed")
		last := ev[len(ev)-1].fields
		if len(last) != 2 || last["user"] != c.want || last["ip"] != ip {
			t.Fatalf("case %d: event %v, want user %s", i, last, c.want)
		}
	}
	for _, ev := range e.notifier.coreNamed("admin.login_failed") {
		for _, v := range ev.fields {
			if strings.Contains(v, typed) {
				t.Fatal("the typed text reached an event")
			}
		}
	}
	if strings.Contains(e.webLog.String(), typed) {
		t.Fatal("the typed text reached the hub log")
	}
	if len(hdlAuditEntries(t, e.dir)) != 0 {
		t.Fatal("a login wrote audit entries")
	}
}

// One TOTP step per account: a code accepted by one login is refused for a
// second login and for a re-check in another session.
func TestGLoginOneTOTPStepPerAccount(t *testing.T) {
	e, secret, _ := gLoginEnv(t)
	code := coreTOTPCodeAt(t, secret, time.Now().Unix()/30)
	body := map[string]string{"username": gUser, "password": testPassword, "totpCode": code}
	if rec := e.coreLogin(t, "10.4.0.1", body); rec.Code != http.StatusOK {
		t.Fatalf("first: %d", rec.Code)
	}
	if rec := e.coreLogin(t, "10.4.0.2", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed login: %d", rec.Code)
	}
	creds, _ := admin.LoadCreds(e.dir)
	other, _ := e.sessMgr.CreateFor(gUser, creds.AdminID)
	if e.sessMgr.ClaimTOTPStep(other.ID, time.Now().Unix()/30) {
		t.Fatal("a re-check in another session took the login's step")
	}
}

// Credential-check slots: four requests held inside the check, a fifth
// answers 429 after the wait, uncounted and without an event; a locked or
// malformed request never takes a slot.
func TestGLoginCredentialCheckSlots(t *testing.T) {
	e, _, _ := gLoginEnv(t)
	// Lock one IP first (eight failures: an 8 s lock).
	for i := 0; i < 8; i++ {
		e.stack.h.limiter.FailIP("10.5.9.9")
	}
	eventsBefore := len(e.notifier.coreNamed("admin.login_failed"))

	release := make(chan struct{})
	var inside atomic.Int64
	prev := loginVerifyPassword
	loginVerifyPassword = func(hash, pw string) (bool, error) {
		inside.Add(1)
		<-release
		return false, nil
	}
	prevWait := loginSlotWait
	loginSlotWait = 150 * time.Millisecond
	t.Cleanup(func() { loginVerifyPassword, loginSlotWait = prev, prevWait })

	var wg sync.WaitGroup
	for i := 0; i < loginSlotCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e.coreLogin(t, fmt.Sprintf("10.5.0.%d", i+1), map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"})
		}(i)
	}
	deadline := time.Now().Add(5 * time.Second)
	for inside.Load() < loginSlotCount && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if inside.Load() != loginSlotCount {
		t.Fatalf("%d requests inside the check", inside.Load())
	}
	start := time.Now()
	rec := e.coreLogin(t, "10.5.1.1", map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"})
	if rec.Code != http.StatusTooManyRequests || coreErrorOf(rec) != "too many login attempts in progress; try again shortly" || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("fifth: %d %q Retry-After %q", rec.Code, coreErrorOf(rec), rec.Header().Get("Retry-After"))
	}
	if time.Since(start) < loginSlotWait {
		t.Fatal("the fifth request did not wait for a slot")
	}
	// A malformed and a locked request answer at once, without a slot. The
	// wait is long here, so a slow machine is not taken for one.
	loginSlotWait = 5 * time.Second
	start = time.Now()
	bad := e.coreServe(coreFrom(coreRequest(http.MethodPost, "/api/v1/login", []byte(`{"x":1}`), nil), "10.5.1.2"))
	locked := e.coreLogin(t, "10.5.9.9", map[string]string{"username": gUser, "password": testPassword, "totpCode": "000000"})
	if bad.Code != http.StatusBadRequest || locked.Code != http.StatusTooManyRequests || coreErrorOf(locked) == "too many login attempts in progress; try again shortly" {
		t.Fatalf("malformed %d, locked %d %q", bad.Code, locked.Code, coreErrorOf(locked))
	}
	if time.Since(start) >= loginSlotWait {
		t.Fatal("a malformed or locked request waited for a slot")
	}
	close(release)
	wg.Wait()
	loginVerifyPassword = prev
	// The slot 429 fired no event: only the four held failures and the
	// first refusal of the IP lock did.
	if n := len(e.notifier.coreNamed("admin.login_failed")) - eventsBefore; n != 5 {
		t.Fatalf("%d events, want the 4 held failures and the lock refusal", n)
	}
	for _, ev := range e.notifier.coreNamed("admin.login_failed") {
		if ev.fields["ip"] == "10.5.1.1" {
			t.Fatal("the slot refusal fired an event")
		}
	}
	// Not counted against the IP: five failures from it, the fifth still 401.
	for i := 1; i <= 5; i++ {
		if rec := e.coreLogin(t, "10.5.1.1", map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d from the slot-refused IP: %d", i, rec.Code)
		}
	}
	// Not counted against the account: 4 held + 5 = 9; the tenth locks.
	if rec := e.coreLogin(t, "10.5.2.1", map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenth failure: %d (the slot refusal was counted)", rec.Code)
	}
	if rec := e.coreLogin(t, "10.5.2.2", map[string]string{"username": gUser, "password": "wrong-password!", "totpCode": "000000"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after ten failures: %d", rec.Code)
	}
}

// requestActor and the audit entry name the session's username; a token is
// token:<name>; record keeps admin for an entry written without who.
func TestGAuditWhoIsTheUsername(t *testing.T) {
	e := coreNewEnv(t)
	sess, _ := e.sessMgr.CreateFor(gUser, "")
	r := setSessionContext(httptest.NewRequest(http.MethodPost, "/x", nil), sess)
	if got := requestActor(r); got != gUser {
		t.Fatalf("actor %q", got)
	}
	e.stack.h.hdlAudit(r, auditEntry{Op: "profiles.set", Machine: "kid", Result: "ok"})
	tr := setTokenContext(httptest.NewRequest(http.MethodPost, "/x", nil), admin.TokenRecord{Name: "ci"})
	if got := requestActor(tr); got != "token:ci" {
		t.Fatalf("token actor %q", got)
	}
	e.stack.h.hdlAudit(tr, auditEntry{Op: "profiles.set", Machine: "kid", Result: "ok"})
	e.stack.h.record(auditEntry{Op: "profiles.set", Machine: "kid", Result: "ok"})
	if got := requestActor(httptest.NewRequest(http.MethodGet, "/x", nil)); got != admin.DefaultUsername {
		t.Fatalf("no session: %q", got)
	}
	entries := hdlAuditEntries(t, e.dir)
	if len(entries) != 3 || entries[0].Who != gUser || entries[1].Who != "token:ci" || entries[2].Who != "admin" {
		t.Fatalf("audit %+v", entries)
	}
}

// A session's package request still sends requestedBy "admin" to the child
// while its audit entry names the username (decision G1-6).
func TestGPackagesRequestedByStaysAdmin(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	sess, err := e.sessMgr.CreateFor(gUser, "")
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do(t, http.MethodPost, pkgPath("kid", "requests"), sess, "", map[string]any{"totpCode": e.code(t), "packageGroups": []string{"base"}}, nil)
	v := f5Request(t, "create", rec, http.StatusAccepted)
	jobs := e.child.received()
	if len(jobs) != 1 || jobs[0].Args.RequestedBy != "admin" || v.RequestedBy != "admin" {
		t.Fatalf("jobs %+v request %+v", jobs, v)
	}
	wantAudit(t, "create", e.audit(t), auditOpPackagesRequest, "ok", gUser, "")
}
