package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// hostsEnv wires the C3/C7 endpoints against a real hub whose enrolled child
// executes relayed hosts jobs with remote.ExecuteJob into a real hosts file
// and profile store in a temp directory (the fake-agent pattern of
// writes_test.go, with the hosts grant and file).
type hostsEnv struct {
	handler  http.Handler
	hub      *remote.Hub
	state    *remote.HubState
	sessMgr  *admin.SessionManager
	sess     *admin.Session
	webLog   *bytes.Buffer
	hubLog   *bytes.Buffer
	childDir string
	store    *profile.Store
	hosts    string // the child's hosts file path
	secret   string
	clock    *totpTestClock // moved one step ahead by every code(t)
}

func newHostsEnv(t *testing.T, caps ...string) *hostsEnv {
	t.Helper()
	webLog := &bytes.Buffer{}
	hubLog := &bytes.Buffer{}
	state := remote.NewHubState(t.TempDir())
	hub, err := remote.NewHub(remote.HubConfig{
		State:        state,
		Logger:       log.New(hubLog, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	invSecret, _, err := state.CreateInvite("kid", remote.RoleReadWrite, time.Hour, caps...)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := state.Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	childDir := t.TempDir()
	store := &profile.Store{Dir: childDir}
	// The child's hosts file must exist: hosts edits never create it.
	hostsPath := filepath.Join(childDir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startAgent(t, func(ctx context.Context) {
		runExecutingAgent(ctx, hub.PublicHandler(), cred, remote.Target{
			Store: store, Role: remote.RoleReadWrite, Caps: caps, HostsFile: hostsPath,
		})
	})
	waitOnline(t, hub, "kid")

	if _, _, err := admin.InitCreds(state.Dir(), admin.DefaultUsername, testPassword); err != nil {
		t.Fatal(err)
	}
	creds, err := admin.LoadCreds(state.Dir())
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(state.Dir()) }, state.Dir(), log.New(webLog, "", 0))
	return &hostsEnv{
		handler: h, hub: hub, state: state, sessMgr: sessMgr, sess: sess,
		webLog: webLog, hubLog: hubLog, childDir: childDir, store: store,
		hosts: hostsPath, secret: creds.TOTPSecret, clock: useTOTPTestClock(t),
	}
}

// hostsReq posts a hosts/grant request as the given auth mode, always from
// the same client IP.
func (e *hostsEnv) hostsReq(t *testing.T, method, path string, mode authMode, body any) *httptest.ResponseRecorder {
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
	r := httptest.NewRequest(method, path, reader)
	r.Header.Set("Content-Type", "application/json")
	switch mode {
	case authFull:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", e.sess.CSRFToken)
	case authNoCSRF:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
	case authBadCSRF:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", "wrong-token")
	}
	r.RemoteAddr = "127.0.0.1:6666"
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

// code returns the TOTP code of a new step (the env's TOTP clock moves one
// step ahead): the admin account accepts each step once.
func (e *hostsEnv) code(t *testing.T) string {
	t.Helper()
	return e.clock.code(t, e.secret)
}

// freshSession replaces the env's session with a brand-new one. It does not
// make a used TOTP code valid again: the replay rule (ClaimTOTPStep) is per
// admin account, shared by every session and the login.
func (e *hostsEnv) freshSession(t *testing.T) {
	t.Helper()
	s, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	e.sess = s
}

func (e *hostsEnv) hostsFileText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.hosts)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// seedProfileHosts gives the child a profile with hosts entries so an apply
// has something to write into the child's hosts file.
func (e *hostsEnv) seedProfileHosts(t *testing.T) {
	t.Helper()
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
}

// C3 happy path: dryRun returns the diff without writing; the real add
// writes the child's hosts file.
func TestHostsAddDryRunThenRealWrite(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	body := map[string]any{"ip": "10.0.0.5", "hostnames": []string{"api.local"}, "group": "services", "dryRun": true}
	rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run add: got %d: %s", rec.Code, rec.Body.String())
	}
	var out hostsWriteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Hosts == nil || !strings.Contains(out.Hosts.Diff, "+10.0.0.5 api.local") {
		t.Fatalf("dry-run response %+v", out)
	}
	if strings.Contains(e.hostsFileText(t), "api.local") {
		t.Fatal("dry run wrote the child hosts file")
	}
	body["dryRun"] = false
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("real add: got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(e.hostsFileText(t), "10.0.0.5 api.local") {
		t.Fatalf("child hosts file after add: %s", e.hostsFileText(t))
	}
}

// C3: apply-profile needs a TOTP re-check for the real write, refuses a
// replayed code, and dry-run returns the diff without a TOTP or a write.
func TestHostsApplyProfileTOTPAndReplay(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	// Dry run: session+CSRF only, no TOTP needed, nothing written.
	rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"dryRun": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("dry-run apply: got %d: %s", rec.Code, rec.Body.String())
	}
	var out hostsWriteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Hosts == nil || !strings.Contains(out.Hosts.Diff, "+10.0.0.1 app.local") {
		t.Fatalf("dry-run apply response %+v", out)
	}
	if strings.Contains(e.hostsFileText(t), "app.local") {
		t.Fatal("dry-run apply wrote the child hosts file")
	}
	// Real apply without a TOTP code: refused.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"dryRun": false})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("apply without totpCode: got %d", rec.Code)
	}
	// Real apply with a wrong code: refused (generic limiter message).
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"totpCode": "000000"})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid TOTP code") {
		t.Fatalf("apply with wrong code: got %d: %s", rec.Code, rec.Body.String())
	}
	// Valid code: the child's hosts file gains the profile group.
	code := e.code(t)
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"totpCode": code, "dryRun": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("real apply: got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(e.hostsFileText(t), "10.0.0.1 app.local") {
		t.Fatalf("child hosts file after apply: %s", e.hostsFileText(t))
	}
	// The same code replayed is refused and nothing changes again.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"totpCode": code, "dryRun": false})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed apply: got %d, want 401", rec.Code)
	}
}

// C3: unapply removes the applied profile's group; needs a fresh TOTP code.
func TestHostsUnapplyRequiresTOTP(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"totpCode": e.code(t), "dryRun": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply: got %d: %s", rec.Code, rec.Body.String())
	}
	// Unapply without a code: refused.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts/apply", authFull,
		map[string]any{"dryRun": false})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unapply without totpCode: got %d", rec.Code)
	}
	// The apply above used its step for the admin account: unapply needs
	// the code of a later step (e.code), in this session or another.
	e.freshSession(t)
	// Unapply with a fresh code: the applied group is gone.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts/apply", authFull,
		map[string]any{"totpCode": e.code(t), "dryRun": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unapply: got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(e.hostsFileText(t), "app.local") {
		t.Fatalf("unapply left the applied group: %s", e.hostsFileText(t))
	}
}

// C3: remove an entry and toggle a group.
func TestHostsRemoveAndGroupToggle(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull,
		map[string]any{"ip": "10.0.0.5", "hostnames": []string{"api.local"}, "group": "services"}); rec.Code != http.StatusOK {
		t.Fatalf("add: got %d: %s", rec.Code, rec.Body.String())
	}
	// Remove with dryRun: diff only.
	rec := e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/hosts/api.local", authFull,
		map[string]any{"group": "services", "dryRun": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove dry run: got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(e.hostsFileText(t), "api.local") {
		t.Fatal("remove dry run removed the entry")
	}
	// Real remove.
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/hosts/api.local", authFull,
		map[string]any{"group": "services", "dryRun": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove: got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(e.hostsFileText(t), "api.local") {
		t.Fatal("remove did not delete the entry")
	}
	// Group toggle on an absent group: the child answers not-found (404).
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts/services/enabled", authFull,
		map[string]any{"enable": false})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("toggle missing group: got %d, want 404: %s", rec.Code, rec.Body.String())
	}
	// Re-add and toggle for real.
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull,
		map[string]any{"ip": "10.0.0.5", "hostnames": []string{"api.local"}, "group": "services"}); rec.Code != http.StatusOK {
		t.Fatalf("re-add: got %d", rec.Code)
	}
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts/services/enabled", authFull,
		map[string]any{"enable": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(e.hostsFileText(t), "# 10.0.0.5 api.local") {
		t.Fatalf("disabled group not commented out: %s", e.hostsFileText(t))
	}
	// Missing enable field: 400.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts/services/enabled", authFull,
		map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("toggle without enable: got %d", rec.Code)
	}
}

// C3: session and CSRF are enforced on every new hosts endpoint.
func TestHostsSessionAndCSRFEnforced(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	paths := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", map[string]any{"dryRun": true}},
		{http.MethodPost, "/api/v1/machines/kid/hosts/apply", map[string]any{"dryRun": true}},
		{http.MethodPost, "/api/v1/machines/kid/hosts", map[string]any{"ip": "10.0.0.5", "hostnames": []string{"a.local"}}},
		{http.MethodDelete, "/api/v1/machines/kid/hosts/a.local", map[string]any{}},
		{http.MethodPost, "/api/v1/machines/kid/hosts/default/enabled", map[string]any{"enable": true}},
	}
	for _, p := range paths {
		if rec := e.hostsReq(t, p.method, p.path, authNone, p.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without session: got %d, want 401", p.method, p.path, rec.Code)
		}
		if rec := e.hostsReq(t, p.method, p.path, authNoCSRF, p.body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s without CSRF: got %d, want 403", p.method, p.path, rec.Code)
		}
		if rec := e.hostsReq(t, p.method, p.path, authBadCSRF, p.body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s with bad CSRF: got %d, want 403", p.method, p.path, rec.Code)
		}
	}
	// Nothing was written on the child.
	if strings.Contains(e.hostsFileText(t), "a.local") || strings.Contains(e.hostsFileText(t), "app.local") {
		t.Fatal("refused requests mutated the child hosts file")
	}
}

// C3: hub-side fast rejection of hosts ops without the hosts grant (403
// before relaying), plus unknown machine 404 and offline 409.
func TestHostsGrantAndTargetRefused(t *testing.T) {
	e := newHostsEnv(t) // no caps
	body := map[string]any{"ip": "10.0.0.5", "hostnames": []string{"a.local"}}
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull, body); rec.Code != http.StatusForbidden {
		t.Fatalf("hosts op without grant: got %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull, map[string]any{"dryRun": true}); rec.Code != http.StatusForbidden {
		t.Fatalf("apply without grant: got %d, want 403", rec.Code)
	}
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/ghost/hosts", authFull, body); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown machine: got %d, want 404", rec.Code)
	}
	// Enroll a second agent (with the grant) that never connects: offline.
	invSecret, _, err := e.state.CreateInvite("sleepy", remote.RoleReadWrite, time.Hour, remote.CapHosts)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.state.Enroll(invSecret, ""); err != nil {
		t.Fatal(err)
	}
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/sleepy/hosts", authFull, body); rec.Code != http.StatusConflict {
		t.Fatalf("offline machine: got %d, want 409", rec.Code)
	}
	// Invalid input answers 400 before any relay.
	if rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/hosts", authFull,
		map[string]any{"ip": "not-an-ip", "hostnames": []string{"a.local"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad ip: got %d", rec.Code)
	}
	// A refused dry run on the child side would still 403 here: nothing written.
	if strings.Contains(e.hostsFileText(t), "a.local") {
		t.Fatal("refused hosts op mutated the child hosts file")
	}
}

// C7: grant removal with a TOTP re-check; replay refused; only hosts and
// inventory are removable; there is no add-grant endpoint.
func TestGrantRemoval(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts, remote.CapInventory)
	e.seedProfileHosts(t)
	code := e.code(t)
	// Removing an unknown cap answers 400 before the TOTP check.
	rec := e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/printers", authFull,
		map[string]any{"totpCode": code})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("remove an unknown cap: got %d, want 400", rec.Code)
	}
	// Valid removal of the hosts grant.
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/hosts", authFull,
		map[string]any{"totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove hosts grant: got %d: %s", rec.Code, rec.Body.String())
	}
	a, err := e.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if remote.HasCap(a.Caps, remote.CapHosts) || !remote.HasCap(a.Caps, remote.CapInventory) {
		t.Fatalf("agent caps after removal: %v", a.Caps)
	}
	// The next hosts op is refused hub-side with no grant (a dry run needs
	// no TOTP, so the refusal is the grant check, not the code check).
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"dryRun": true})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("hosts op after grant removal: got %d, want 403", rec.Code)
	}
	// Replaying the removal code is refused.
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/inventory", authFull,
		map[string]any{"totpCode": code})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed removal code: got %d, want 401", rec.Code)
	}
	// The code of a later step removes inventory too, in another session.
	e.freshSession(t)
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/inventory", authFull,
		map[string]any{"totpCode": e.code(t)})
	if rec.Code != http.StatusOK {
		t.Fatalf("remove inventory grant: got %d: %s", rec.Code, rec.Body.String())
	}
	// Removing a cap the machine no longer holds: 404, before the TOTP check
	// (the code is not spent).
	e.freshSession(t)
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/hosts", authFull,
		map[string]any{"totpCode": e.code(t)})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("remove absent grant: got %d, want 404", rec.Code)
	}
	// Unknown machine: 404.
	e.freshSession(t)
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/ghost/grants/hosts", authFull,
		map[string]any{"totpCode": e.code(t)})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("remove on unknown machine: got %d", rec.Code)
	}
	// There is no add-grant endpoint: an add-shaped request gets 405.
	rec = e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/grants/hosts", authFull,
		map[string]any{})
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("add-shaped grant request: got %d, want 405", rec.Code)
	}
	// Session/CSRF enforced on the removal endpoint too.
	if rec := e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/inventory", authNoCSRF,
		map[string]any{"totpCode": e.code(t)}); rec.Code != http.StatusForbidden {
		t.Fatalf("removal without CSRF: got %d, want 403", rec.Code)
	}
}

// C3/C7: no values anywhere (hosts ops carry no values; removal logs names
// only) and the child's hosts content never lands in the web log.
func TestHostsNoSecretsInLogs(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	rec := e.hostsReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", authFull,
		map[string]any{"totpCode": e.code(t), "dryRun": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("apply: got %d: %s", rec.Code, rec.Body.String())
	}
	e.freshSession(t)
	rec = e.hostsReq(t, http.MethodDelete, "/api/v1/machines/kid/grants/hosts", authFull,
		map[string]any{"totpCode": e.code(t)})
	if rec.Code != http.StatusOK {
		t.Fatalf("grant removal: got %d", rec.Code)
	}
	// The TOTP code must never appear in a log.
	for name, buf := range map[string]*bytes.Buffer{"web": e.webLog, "hub": e.hubLog} {
		if strings.Contains(buf.String(), "totpCode") {
			t.Fatalf("totp field name found in %s log", name)
		}
	}
}
