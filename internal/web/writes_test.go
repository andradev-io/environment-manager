package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// writeEnv wires the C2 write endpoints against a real hub whose enrolled
// child executes relayed jobs with remote.ExecuteJob against a real profile
// store in a temp directory (the fake-agent pattern of reveal_limit_test.go,
// but the child actually applies the mutations).
type writeEnv struct {
	handler  http.Handler
	hub      *remote.Hub
	state    *remote.HubState
	sessMgr  *admin.SessionManager
	sess     *admin.Session
	webLog   *bytes.Buffer
	hubLog   *bytes.Buffer
	childDir string
	store    *profile.Store
}

func newWriteEnv(t *testing.T, role remote.Role) *writeEnv {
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
	// Enrolled child that executes every job like a real agent would.
	invSecret, _, err := state.CreateInvite("kid", role, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := state.Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	childDir := t.TempDir()
	store := &profile.Store{Dir: childDir}
	startAgent(t, func(ctx context.Context) {
		runExecutingAgent(ctx, hub.PublicHandler(), cred, remote.Target{Store: store, Role: role})
	})
	waitOnline(t, hub, "kid")

	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(state.Dir()) }, state.Dir(), log.New(webLog, "", 0))
	return &writeEnv{handler: h, hub: hub, state: state, sessMgr: sessMgr, sess: sess, webLog: webLog, hubLog: hubLog, childDir: childDir, store: store}
}

// startAgent runs a fake child (run) in its own goroutine for the life of the
// test. The cleanup cancels it and waits until the goroutine has returned, so
// no poll or job still touches the test's temp folders when they are removed,
// and no agent keeps polling a hub whose state folder is gone. Cleanups run
// last-in first-out: call this AFTER the t.TempDir calls the agent uses.
func startAgent(t *testing.T, run func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("fake agent did not stop within 10s of the test ending")
		}
	})
}

// agentIdle pauses a fake agent between polls (no job, or the hub refused the
// poll) so it never spins; it returns early when the test ends.
func agentIdle(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(20 * time.Millisecond):
	}
}

// runExecutingAgent polls the hub's public API and executes every job with
// remote.ExecuteJob against target, exactly like a real child.
func runExecutingAgent(ctx context.Context, pub http.Handler, cred string, target remote.Target) {
	cl := &http.Client{Transport: &localTransport{handler: pub}}
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://local/v1/agent/poll", nil)
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := cl.Do(req)
		if err != nil {
			return
		}
		// Only 200 carries a job: 204 is an empty long-poll, anything else a
		// refusal (401, 429, 503) that must not become a busy loop.
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			agentIdle(ctx)
			continue
		}
		var job remote.Job
		err = json.NewDecoder(resp.Body).Decode(&job)
		resp.Body.Close()
		if err != nil {
			continue
		}
		res := remote.ExecuteJob(target, job)
		body, _ := json.Marshal(res)
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/v1/agent/result/"+job.ID, bytes.NewReader(body))
		req2.Header.Set("Authorization", "Bearer "+cred)
		if resp2, err := cl.Do(req2); err == nil {
			resp2.Body.Close()
		}
	}
}

type authMode int

const (
	authFull    authMode = iota // session cookie + CSRF cookie + header
	authNone                    // no cookies at all
	authNoCSRF                  // session cookie only
	authBadCSRF                 // session + mismatching CSRF token
)

// writeReq posts a write request as the given auth mode, always from the
// same client IP.
func (e *writeEnv) writeReq(t *testing.T, method, path string, mode authMode, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader = bytes.NewReader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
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
	r.RemoteAddr = "127.0.0.1:5555"
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

const writeTestValue = "s3cret-value-do-not-log"

// waitOnline blocks until the named agent's poll is registered at the hub
// (Relay answers 409 offline before its first poll), with a deadline.
func waitOnline(t *testing.T, hub *remote.Hub, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := hub.Status()
		if err == nil {
			for _, s := range st {
				if s.Name == name && s.Online {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("agent %q never came online at the hub", name)
}

// C2 happy path: a set through the API reaches the fake child, the child
// executes it into its real store, and no value appears in any log.
func TestWriteSetVarHappyPath(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull,
		setVarRequest{Variable: "API_URL", Value: writeTestValue})
	if rec.Code != http.StatusOK {
		t.Fatalf("set: got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("set response body %q", rec.Body.String())
	}
	p, err := e.store.Get("dev")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	if p.Vars["API_URL"] != writeTestValue {
		t.Fatalf("child profile vars %v", p.Vars)
	}
	if !p.RemoteWritten {
		t.Fatal("child profile not marked remoteWritten")
	}
	// The value must never reach the web or hub logs, nor the response.
	for name, buf := range map[string]*bytes.Buffer{"web": e.webLog, "hub": e.hubLog, "response": rec.Body} {
		if strings.Contains(buf.String(), writeTestValue) {
			t.Fatalf("test value found in %s output", name)
		}
	}
	// Variable NAMES may appear in logs (that is the audit design).
	if !strings.Contains(e.webLog.String(), "API_URL") {
		t.Fatal("web log should record the variable name")
	}
}

// C2: put creates a profile on the child with the given vars.
func TestWritePutCreatesProfile(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	rec := e.writeReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/dev", authFull,
		putProfileRequest{Vars: map[string]string{"A": "1", "B": "2"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("put: got %d: %s", rec.Code, rec.Body.String())
	}
	p, err := e.store.Get("dev")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	if p.Vars["A"] != "1" || p.Vars["B"] != "2" {
		t.Fatalf("child profile vars %v", p.Vars)
	}
	// An invalid variable name is refused before relaying.
	rec = e.writeReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/dev", authFull,
		putProfileRequest{Vars: map[string]string{"bad name": "1"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("put with invalid var name: got %d", rec.Code)
	}
}

// C2: unset removes one variable; delete removes the profile; a delete of a
// missing profile surfaces the child's not-found.
func TestWriteUnsetAndDelete(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull,
		setVarRequest{Variable: "API_URL", Value: "x"}); rec.Code != http.StatusOK {
		t.Fatalf("set: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/unset", authFull,
		unsetVarRequest{Variable: "API_URL"}); rec.Code != http.StatusOK {
		t.Fatalf("unset: got %d: %s", rec.Code, rec.Body.String())
	}
	p, err := e.store.Get("dev")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	if _, ok := p.Vars["API_URL"]; ok {
		t.Fatalf("variable survived unset: %v", p.Vars)
	}
	if rec := e.writeReq(t, http.MethodDelete, "/api/v1/machines/kid/profiles/dev", authFull, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := e.store.Get("dev"); err != profile.ErrNotFound {
		t.Fatalf("profile survived delete: %v", err)
	}
	rec := e.writeReq(t, http.MethodDelete, "/api/v1/machines/kid/profiles/dev", authFull, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: got %d, want 404", rec.Code)
	}
}

// C2: session and CSRF are enforced on every new write endpoint.
func TestWriteSessionAndCSRFEnforced(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	paths := []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/api/v1/machines/kid/profiles/dev", putProfileRequest{Vars: map[string]string{}}},
		{http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", setVarRequest{Variable: "A", Value: "1"}},
		{http.MethodPost, "/api/v1/machines/kid/profiles/dev/unset", unsetVarRequest{Variable: "A"}},
		{http.MethodDelete, "/api/v1/machines/kid/profiles/dev", nil},
	}
	for _, p := range paths {
		if rec := e.writeReq(t, p.method, p.path, authNone, p.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without session: got %d, want 401", p.method, p.path, rec.Code)
		}
		if rec := e.writeReq(t, p.method, p.path, authNoCSRF, p.body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s without CSRF: got %d, want 403", p.method, p.path, rec.Code)
		}
		if rec := e.writeReq(t, p.method, p.path, authBadCSRF, p.body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s with bad CSRF: got %d, want 403", p.method, p.path, rec.Code)
		}
	}
	// Nothing was relayed: the child's store is still empty.
	if names, _ := e.store.List(); len(names) != 0 {
		t.Fatalf("refused requests mutated the child: %v", names)
	}
}

// C2: unknown machine, offline machine and invalid names surface as errors.
func TestWriteTargetErrors(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	body := setVarRequest{Variable: "A", Value: "1"}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/ghost/profiles/dev/set", authFull, body); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown machine: got %d, want 404", rec.Code)
	}
	// Enroll a second child that never connects: offline.
	invSecret, _, err := e.state.CreateInvite("sleepy", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.state.Enroll(invSecret, ""); err != nil {
		t.Fatal(err)
	}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/sleepy/profiles/dev/set", authFull, body); rec.Code != http.StatusConflict {
		t.Fatalf("offline machine: got %d, want 409", rec.Code)
	}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/bad%20name!/set", authFull, body); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid profile name: got %d, want 400", rec.Code)
	}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull, setVarRequest{Variable: "bad name", Value: "1"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid variable name: got %d, want 400", rec.Code)
	}
}

// C2: a read-only child refuses mutations; the hub refuses before relaying.
func TestWriteReadOnlyRoleRefused(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadOnly)
	rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull,
		setVarRequest{Variable: "API_URL", Value: writeTestValue})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only set: got %d, want 403: %s", rec.Code, rec.Body.String())
	}
	// The child's store stayed empty (the hub refused; nothing was relayed).
	if names, _ := e.store.List(); len(names) != 0 {
		t.Fatalf("read-only child was mutated: %v", names)
	}
}

// C2: a profile with secret references is refused twice — first by the hub
// from cached inventory, then (defense in depth) by the child itself.
func TestWriteSecretRefProfileRefused(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	// A real reference profile on the child.
	if err := e.store.SetSecret("refs", "TOKEN", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}); err != nil {
		t.Fatal(err)
	}
	body := setVarRequest{Variable: "TOKEN", Value: writeTestValue}
	// Without inventory the hub relays; the child refuses with CodeSecretProfile.
	rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/refs/set", authFull, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("child refusal: got %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "secret references") {
		t.Fatalf("child refusal body %q", rec.Body.String())
	}
	// With inventory marking the profile, the hub refuses before relaying.
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "refs", HasReferences: true}},
	}); err != nil {
		t.Fatal(err)
	}
	rec = e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/refs/set", authFull, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("hub fast refusal: got %d, want 400", rec.Code)
	}
	// The child's profile was never changed.
	p, err := e.store.Get("refs")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	if _, ok := p.Vars["TOKEN"]; ok {
		t.Fatal("reference profile gained a literal")
	}
}
