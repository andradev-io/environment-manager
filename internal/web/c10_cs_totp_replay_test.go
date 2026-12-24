package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// c10csLogin posts a login with the admin password and code.
func c10csLogin(t *testing.T, e *c10csEnv, code string) *httptest.ResponseRecorder {
	t.Helper()
	return hdlDo(t, e.handler, http.MethodPost, "/api/v1/login", nil, "",
		map[string]any{"username": "admin", "password": testPassword, "totpCode": code})
}

// C10 #12: the admin account accepts each TOTP step once, whatever session
// sends the code. Login and every re-check (hosts apply and unapply, grant
// removal, reveal, token create) share the last accepted step, so a code
// used in one session gets, in another session, the same 401 as a replay in
// the same session, and a code used at login cannot be used again.
func TestC10csTOTPReplayAcrossSessions(t *testing.T) {
	e := newC10csEnv(t)
	clock := useTOTPTestClock(t)
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
	a := e.sess
	b, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	m := "/api/v1/machines/"
	replayed := func(what, method, path string, s *admin.Session, body map[string]any) {
		t.Helper()
		c10csWant(t, what, hdlDo(t, e.handler, method, path, s, "", body), http.StatusUnauthorized, "invalid TOTP code")
	}

	code := clock.code(t, e.secret)
	hdlWant(t, "apply in session A", hdlDo(t, e.handler, http.MethodPost, m+"kid/profiles/dev/apply", a, "",
		map[string]any{"totpCode": code}), http.StatusOK)
	audited := e.auditCount(t)
	// At most four failures in a row: the fifth would lock the address.
	replayed("the same code in session B (grant removal)", http.MethodDelete, m+"kid/grants/inventory", b,
		map[string]any{"totpCode": code})
	replayed("the same code in session A (grant removal)", http.MethodDelete, m+"kid/grants/inventory", a,
		map[string]any{"totpCode": code})
	replayed("the same code in session B (reveal)", http.MethodPost, "/api/v1/profiles/dev/reveal", b,
		map[string]any{"machine": "kid", "variable": "API_URL", "totpCode": code})
	replayed("an older step in session B (token create)", http.MethodPost, "/api/v1/tokens", b,
		map[string]any{"name": "ci", "scopes": []string{"read"}, "expires": "30d", "totp": coreTOTPCodeAt(t, e.secret, clock.current()-1)})
	e.c10csNoAuditSince(t, "replayed codes", audited)
	if rec, err := e.state.Agent("kid"); err != nil || !remote.HasCap(rec.Caps, remote.CapInventory) {
		t.Fatalf("a replayed code removed the inventory grant: %v %v", rec.Caps, err)
	}
	if list, err := admin.ListTokens(e.parent); err != nil || len(list) != 0 {
		t.Fatalf("a replayed code created a token: %d %v", len(list), err)
	}

	// A later step works in session B.
	hdlWant(t, "a new code in session B", hdlDo(t, e.handler, http.MethodDelete, m+"kid/grants/inventory", b, "",
		map[string]any{"totpCode": clock.code(t, e.secret)}), http.StatusOK)

	// Login shares the step: a code a re-check used cannot log in, and the
	// code of a login is refused at every later check, in any session.
	used := clock.code(t, e.secret)
	hdlWant(t, "unapply with a new code", hdlDo(t, e.handler, http.MethodPost, m+"kid/hosts/apply", a, "",
		map[string]any{"totpCode": used}), http.StatusOK)
	c10csWant(t, "login with the code unapply used", c10csLogin(t, e, used), http.StatusUnauthorized, "invalid credentials")
	fresh := clock.code(t, e.secret)
	hdlWant(t, "login with a new code", c10csLogin(t, e, fresh), http.StatusOK)
	replayed("the login's code in session B (apply)", http.MethodPost, m+"kid/profiles/dev/apply", b,
		map[string]any{"totpCode": fresh})
	replayed("the login's code in session A (apply)", http.MethodPost, m+"kid/profiles/dev/apply", a,
		map[string]any{"totpCode": fresh})
	c10csWant(t, "the login's code at login again", c10csLogin(t, e, fresh), http.StatusUnauthorized, "invalid credentials")
	if strings.Contains(e.hostsText(t), "app.local") {
		t.Fatalf("a replayed code applied the profile again:\n%s", e.hostsText(t))
	}
	for _, c := range []string{code, used, fresh} {
		if strings.Contains(e.webLog.String(), c) || strings.Contains(e.hubLog.String(), c) {
			t.Fatal("a TOTP code reached a log")
		}
	}
}
