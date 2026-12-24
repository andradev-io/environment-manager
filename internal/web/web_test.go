package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

const testPassword = "test-password-123"

// testEnv wires a real handler against a real hub in a temp directory, with
// admin credentials initialized. It never touches a real ENVMGR_HOME.
type testEnv struct {
	handler  http.Handler
	hub      *remote.Hub
	stateDir string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	stateDir := t.TempDir()
	if _, _, err := admin.InitCreds(stateDir, admin.DefaultUsername, testPassword); err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	state := remote.NewHubState(stateDir)
	hub, err := remote.NewHub(remote.HubConfig{State: state})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	sessMgr := admin.NewSessionManager()
	credsLoader := func() (*admin.AdminCreds, error) { return admin.LoadCreds(stateDir) }
	handler := NewHandler(hub, sessMgr, credsLoader, stateDir, nil)
	return &testEnv{handler: handler, hub: hub, stateDir: stateDir}
}

func (e *testEnv) do(t *testing.T, method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(b))
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) postJSON(t *testing.T, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	h := map[string]string{"Content-Type": "application/json"}
	for k, v := range headers {
		h[k] = v
	}
	return e.do(t, http.MethodPost, path, h, body)
}

// login performs a full successful login and returns the session and CSRF
// cookies plus the CSRF token.
func (e *testEnv) login(t *testing.T) (sessionCookie, csrfCookie *http.Cookie, csrfToken string) {
	t.Helper()
	creds, err := admin.LoadCreds(e.stateDir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
	code, _ := totpCode(t, creds.TOTPSecret)
	rec := e.postJSON(t, "/api/v1/login", nil, map[string]string{"username": "admin", "password": testPassword, "totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("login: got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal login response: %v", err)
	}
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case sessionCookieName:
			sessionCookie = c
		case csrfCookieName:
			csrfCookie = c
		}
	}
	if sessionCookie == nil || csrfCookie == nil {
		t.Fatal("login did not set both cookies")
	}
	return sessionCookie, csrfCookie, resp.CSRFToken
}

func (e *testEnv) authHeaders(sessionCookie, csrfCookie *http.Cookie, csrfToken string) map[string]string {
	return map[string]string{
		"Cookie":       sessionCookie.Name + "=" + sessionCookie.Value + "; " + csrfCookie.Name + "=" + csrfCookie.Value,
		"X-CSRF-Token": csrfToken,
	}
}

func (e *testEnv) secret(t *testing.T) string {
	t.Helper()
	creds, err := admin.LoadCreds(e.stateDir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
	return creds.TOTPSecret
}

// F3: clientIP must ignore X-Forwarded-For.
func TestClientIPIgnoresForwardedFor(t *testing.T) {
	e := newTestEnv(t)
	// 5 failures with a rotating fake XFF from the same RemoteAddr must lock
	// that peer address (httptest uses 192.0.2.1:1234 as RemoteAddr).
	for i := 0; i < 5; i++ {
		rec := e.postJSON(t, "/api/v1/login", map[string]string{"X-Forwarded-For": fmt.Sprintf("203.0.113.%d", i)}, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i+1, rec.Code)
		}
	}
	// The peer address is now locked out, regardless of any new fake XFF.
	rec := e.postJSON(t, "/api/v1/login", map[string]string{"X-Forwarded-For": "198.51.100.7"}, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for the real peer address after 5 failures, got %d", rec.Code)
	}
}

// F7: a malformed JSON body must not count against the limiters.
func TestMalformedLoginBodyDoesNotLock(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < 15; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader("{not json"))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("malformed body %d: got %d, want 400", i+1, rec.Code)
		}
	}
	// Credentials are still evaluated: a wrong password gets 401, not 429.
	rec := e.postJSON(t, "/api/v1/login", nil, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after 15 malformed bodies a real attempt got %d, want 401", rec.Code)
	}
}

// F4: a revealed TOTP code can only be consumed once.
func TestRevealTOTPReplayRefused(t *testing.T) {
	e := newTestEnv(t)
	sess, csrf, token := e.login(t)
	// Enroll an agent that never connects (offline) and store an inventory
	// entry for it with an unlocked profile, so the first reveal passes every
	// check and consumes the code before failing at the relay.
	invSecret, _, err := e.hub.State().CreateInvite("m1", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if _, _, err := e.hub.State().Enroll(invSecret, ""); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if err := e.hub.State().SaveInventory("m1", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "p1", VarNames: []string{"V"}}},
	}); err != nil {
		t.Fatalf("SaveInventory: %v", err)
	}
	h := e.authHeaders(sess, csrf, token)
	// The login used the current step's code and the session holds that
	// step as used, so the reveal takes the next step's code (the +1 window
	// accepts it).
	_, step := totpCode(t, e.secret(t))
	code := coreTOTPCodeAt(t, e.secret(t), step+1)
	body := map[string]string{"machine": "m1", "variable": "V", "totpCode": code}
	first := e.postJSON(t, "/api/v1/profiles/p1/reveal", h, body)
	// The relay itself fails (agent offline), but the code was consumed.
	if first.Code != http.StatusConflict {
		t.Fatalf("first reveal: got %d, want 409 (agent offline); body: %s", first.Code, first.Body.String())
	}
	second := e.postJSON(t, "/api/v1/profiles/p1/reveal", h, body)
	if second.Code != http.StatusUnauthorized {
		t.Fatalf("replayed reveal: got %d, want 401; body: %s", second.Code, second.Body.String())
	}
}

// F9: logout destroys the session server-side and clears the cookies.
func TestLogoutDestroysSession(t *testing.T) {
	e := newTestEnv(t)
	sess, csrf, token := e.login(t)
	h := e.authHeaders(sess, csrf, token)
	rec := e.postJSON(t, "/api/v1/logout", h, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout: got %d, want 204", rec.Code)
	}
	// Cookies must be cleared (MaxAge < 0).
	cleared := map[string]bool{}
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared[sessionCookieName] || !cleared[csrfCookieName] {
		t.Fatalf("logout did not clear both cookies: %v", cleared)
	}
	// The old session no longer authenticates API calls.
	rec = e.do(t, http.MethodGet, "/api/v1/machines", map[string]string{"Cookie": sess.Name + "=" + sess.Value}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("API call with destroyed session: got %d, want 401", rec.Code)
	}
}

// Guard: unauthenticated state-changing requests are refused (session + CSRF).
func TestUnauthenticatedRequestsRefused(t *testing.T) {
	e := newTestEnv(t)
	rec := e.postJSON(t, "/api/v1/logout", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("logout without session: got %d, want 401", rec.Code)
	}
	rec = e.do(t, http.MethodGet, "/api/v1/machines", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("machines without session: got %d, want 401", rec.Code)
	}
}
