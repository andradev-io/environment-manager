package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// totpCode computes the current 6-digit TOTP code for a base32 secret, the
// same way internal/admin does (RFC 6238 HMAC-SHA1, 30s period).
func totpCode(t *testing.T, secret string) (string, int64) {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	step := time.Now().Unix() / 30
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(buf)
	h := mac.Sum(nil)
	off := h[len(h)-1] & 0x0f
	code := binary.BigEndian.Uint32(h[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1000000), step
}

// revealEnv wires a full reveal test environment: real hub state on a temp
// dir with admin credentials, a hub whose fake enrolled child answers reveal
// jobs with a fixed value, and an authenticated session.
type revealEnv struct {
	handler http.Handler
	sessMgr *admin.SessionManager
	sess    *admin.Session
	webLog  *bytes.Buffer // logs of the web handler
	hubLog  *bytes.Buffer // logs of the hub (never hold revealed values)
	secret  string
	value   string
}

func newRevealEnv(t *testing.T) *revealEnv {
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
	// Fake enrolled child that answers every job with a revealed value.
	invSecret, _, err := state.CreateInvite("", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := state.Enroll(invSecret, "kid")
	if err != nil {
		t.Fatal(err)
	}
	value := "s3cret-value-do-not-log"
	// Stopped at test end: an agent left polling would hammer the hub (401 on
	// every poll once the state folder is removed) for the rest of the run.
	startAgent(t, func(ctx context.Context) {
		runFakeAgent(ctx, hub.PublicHandler(), cred, value)
	})

	// Inventory the parent's reveal handler checks before relaying.
	if err := state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"API_KEY"}}},
	}); err != nil {
		t.Fatal(err)
	}
	codes, _, err := admin.InitCreds(state.Dir(), admin.DefaultUsername, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	_ = codes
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
	return &revealEnv{handler: h, sessMgr: sessMgr, sess: sess, webLog: webLog, hubLog: hubLog, secret: creds.TOTPSecret, value: value}
}

// runFakeAgent polls the hub's public API and answers every job like a child
// agent would: reveal returns value, everything else ok.
func runFakeAgent(ctx context.Context, pub http.Handler, cred, value string) {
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
		res := remote.Result{OK: true}
		if job.Op == remote.OpReveal {
			res.Value = value
		}
		body, _ := json.Marshal(res)
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/v1/agent/result/"+job.ID, bytes.NewReader(body))
		req2.Header.Set("Authorization", "Bearer "+cred)
		if resp2, err := cl.Do(req2); err == nil {
			resp2.Body.Close()
		}
	}
}

// localTransport serves requests against an in-process handler.
type localTransport struct{ handler http.Handler }

func (lt *localTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	lt.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// revealReq posts a reveal request as the given session, always from the
// same client IP.
func (e *revealEnv) revealReq(t *testing.T, sess *admin.Session, code string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(revealRequest{Machine: "kid", Variable: "API_KEY", TOTPCode: code})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/dev/reveal", bytes.NewReader(body))
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
	req.Header.Set("X-CSRF-Token", sess.CSRFToken)
	req.RemoteAddr = "127.0.0.1:4444"
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func badCode() string { return "000000" }

func TestRevealRateLimitAfterFiveFailures(t *testing.T) {
	e := newRevealEnv(t)
	for i := 1; i <= 4; i++ {
		rec := e.revealReq(t, e.sess, badCode())
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401", i, rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, "invalid TOTP code") {
			t.Fatalf("attempt %d: body %q", i, got)
		}
	}
	rec := e.revealReq(t, e.sess, badCode())
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("5th failure: status %d, want 429", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra == "" {
		t.Fatal("5th failure: missing Retry-After")
	}
	// The 5th failure destroyed the session, so the old cookie is refused
	// outright by the session middleware.
	if rec := e.revealReq(t, e.sess, badCode()); rec.Code != http.StatusUnauthorized {
		t.Fatalf("destroyed session: status %d, want 401", rec.Code)
	}
	// A fresh session from the same IP is still locked out by the IP
	// failure counter, even with a valid TOTP code.
	code, _ := totpCode(t, e.secret)
	sess2, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	rec = e.revealReq(t, sess2, code)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("valid code while IP locked: status %d, want 429", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra == "" {
		t.Fatal("valid code while IP locked: missing Retry-After")
	}
	for _, buf := range []*bytes.Buffer{e.webLog, e.hubLog} {
		if strings.Contains(buf.String(), e.value) {
			t.Fatal("revealed value found in logs after failed attempts")
		}
	}
}

func TestRevealSessionDestroyedAfterFiveFailures(t *testing.T) {
	e := newRevealEnv(t)
	for i := 0; i < 5; i++ {
		_ = e.revealReq(t, e.sess, badCode())
	}
	if _, err := e.sessMgr.Validate(e.sess.ID); err == nil {
		t.Fatal("session still valid after 5 consecutive TOTP failures")
	}
}

func TestRevealSuccessResetsCounters(t *testing.T) {
	e := newRevealEnv(t)
	// Two failures, then a successful reveal, then more failures: the
	// counters restarted, so it takes a fresh full run to lock out.
	for i := 0; i < 2; i++ {
		if rec := e.revealReq(t, e.sess, badCode()); rec.Code != http.StatusUnauthorized {
			t.Fatalf("pre-success failure %d: status %d", i, rec.Code)
		}
	}
	code, _ := totpCode(t, e.secret)
	rec := e.revealReq(t, e.sess, code)
	if rec.Code != http.StatusOK {
		t.Fatalf("success: status %d, body %s", rec.Code, rec.Body.String())
	}
	var out revealResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Value != e.value {
		t.Fatalf("revealed %q, want %q", out.Value, e.value)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("success response Cache-Control %q", cc)
	}
	for i := 0; i < 3; i++ {
		if rec := e.revealReq(t, e.sess, badCode()); rec.Code != http.StatusUnauthorized {
			t.Fatalf("post-success failure %d: status %d, want 401 (counters were reset)", i, rec.Code)
		}
	}
	// The value must never reach any log.
	for name, buf := range map[string]*bytes.Buffer{"web": e.webLog, "hub": e.hubLog} {
		if strings.Contains(buf.String(), e.value) {
			t.Fatalf("revealed value found in %s logs", name)
		}
	}
}

func TestRevealSuccessOnAdjacentStepReplayIsAFailure(t *testing.T) {
	e := newRevealEnv(t)
	code, _ := totpCode(t, e.secret)
	rec := e.revealReq(t, e.sess, code)
	if rec.Code != http.StatusOK {
		t.Fatalf("first reveal: status %d", rec.Code)
	}
	// Replay of the same code (same step) is refused and counts as a failure.
	if rec := e.revealReq(t, e.sess, code); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replay: status %d, want 401", rec.Code)
	}
}

func TestRevealLimiterBackoff(t *testing.T) {
	l := newRevealLimiter()
	fake := time.Unix(0, 0)
	l.now = func() time.Time { return fake }
	for i := 0; i < revealMaxFailures; i++ {
		if d := l.check("k"); d != 0 {
			t.Fatalf("attempt %d: locked before threshold (%v)", i+1, d)
		}
		l.fail("k")
	}
	if d := l.check("k"); d != revealBaseBackoff {
		t.Fatalf("at threshold: backoff %v, want %v", d, revealBaseBackoff)
	}
	l.fail("k")
	if d := l.check("k"); d != 2*revealBaseBackoff {
		t.Fatalf("one past threshold: backoff %v, want %v", d, 2*revealBaseBackoff)
	}
	l.success("k")
	if d := l.check("k"); d != 0 {
		t.Fatalf("after success: locked %v", d)
	}
}
