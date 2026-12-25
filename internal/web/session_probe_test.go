package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// GET /api/v1/session: the panel's probe of its own session on load.

const sessionProbePath = "/api/v1/session"

// probeWithCookie sends the probe as a browser does: a GET with the session
// and CSRF cookies and no CSRF header (reads do not need one).
func (e *coreEnv) probeWithCookie(sessionID string) *httptest.ResponseRecorder {
	r := coreRequest(http.MethodGet, sessionProbePath, nil, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionID})
	r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
	return e.coreServe(r)
}

// wantProbeUnauthenticated checks the usual 401 of the session middleware.
func wantProbeUnauthenticated(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusUnauthorized || coreErrorOf(rec) != "unauthenticated" {
		t.Fatalf("%s: %d %q, want 401 \"unauthenticated\"", what, rec.Code, coreErrorOf(rec))
	}
	if strings.Contains(rec.Body.String(), "authenticated\":true") {
		t.Fatalf("%s: a refused probe claims a session", what)
	}
}

// wantNoAudit fails when the parent's audit log holds any line.
func wantNoAudit(t *testing.T, e *coreEnv) {
	t.Helper()
	if added := hdlAuditEntries(t, e.dir); len(added) != 0 {
		t.Fatalf("the session probe wrote %d audit lines", len(added))
	}
}

func TestSessionProbeAnswersAValidSession(t *testing.T) {
	e := coreNewEnv(t)
	rec := e.probeWithCookie(e.sess.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe with a valid session: %d %q, want 200", rec.Code, coreErrorOf(rec))
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("probe body is not JSON: %v", err)
	}
	// Phase G: the probe names the session's username, and nothing else.
	if len(body) != 2 || body["authenticated"] != true || body["username"] != e.sess.User {
		t.Fatalf("probe body has fields %v, want only authenticated=true and username=%q", body, e.sess.User)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type %q, want application/json", got)
	}
	if strings.Contains(rec.Body.String(), e.sess.CSRFToken) || strings.Contains(rec.Body.String(), e.sess.ID) {
		t.Fatal("the probe body echoes the session id or its CSRF token")
	}
	wantNoAudit(t, e)
}

func TestSessionProbeRefusesAMissingOrUnknownSession(t *testing.T) {
	e := coreNewEnv(t)
	wantProbeUnauthenticated(t, "no cookie", e.coreServe(coreRequest(http.MethodGet, sessionProbePath, nil, nil)))
	wantProbeUnauthenticated(t, "unknown session", e.probeWithCookie(strings.Repeat("0", 64)))

	// A session ended by logout is gone too.
	logout := e.coreServe(e.coreWithSession(coreRequest(http.MethodPost, "/api/v1/logout", nil, nil)))
	if logout.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %q", logout.Code, coreErrorOf(logout))
	}
	wantProbeUnauthenticated(t, "after logout", e.probeWithCookie(e.sess.ID))
	wantNoAudit(t, e)
}

// The session manager's timeouts (30 minutes idle, 12 hours absolute) are
// reached by moving the session's own clock fields back. Every request runs
// in this goroutine (ServeHTTP on a recorder), so nothing races with the
// writes.
func TestSessionProbeRefusesAnIdleOrExpiredSession(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		e := coreNewEnv(t)
		if rec := e.probeWithCookie(e.sess.ID); rec.Code != http.StatusOK {
			t.Fatalf("fresh session: %d, want 200", rec.Code)
		}
		e.sess.LastAccessAt = time.Now().Add(-31 * time.Minute)
		wantProbeUnauthenticated(t, "idle for 31 minutes", e.probeWithCookie(e.sess.ID))
		if _, err := e.sessMgr.Validate(e.sess.ID); !errors.Is(err, admin.ErrSessionNotFound) {
			t.Fatalf("after the refused probe the idle session answers %v, want it dropped", err)
		}
	})
	t.Run("absolute", func(t *testing.T) {
		e := coreNewEnv(t)
		if rec := e.probeWithCookie(e.sess.ID); rec.Code != http.StatusOK {
			t.Fatalf("fresh session: %d, want 200", rec.Code)
		}
		e.sess.CreatedAt = time.Now().Add(-13 * time.Hour)
		wantProbeUnauthenticated(t, "13 hours old", e.probeWithCookie(e.sess.ID))
	})
}

// The probe is an authenticated read: like GET /api/v1/machines it restarts
// the session's idle timer (the absolute limit still holds).
func TestSessionProbeCountsAsSessionActivity(t *testing.T) {
	for _, path := range []string{sessionProbePath, "/api/v1/machines"} {
		e := coreNewEnv(t)
		e.sess.LastAccessAt = time.Now().Add(-20 * time.Minute)
		r := coreRequest(http.MethodGet, path, nil, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		if rec := e.coreServe(r); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %q, want 200", path, rec.Code, coreErrorOf(rec))
		}
		if idle := time.Since(e.sess.LastAccessAt); idle > time.Minute {
			t.Fatalf("%s: the session's idle timer was not restarted (idle %s)", path, idle.Round(time.Second))
		}
	}
}

// A token never reaches the probe, whatever scopes it holds and even when
// the request also carries a valid session cookie (an Authorization: Bearer
// header always takes the token path).
func TestSessionProbeRefusesTokens(t *testing.T) {
	e := coreNewEnv(t)
	if rule, ok := apiRouteRules["GET "+sessionProbePath]; !ok || rule.scope != scopeNever {
		t.Fatalf("route rule %+v (present %v), want never-for-tokens", rule, ok)
	}
	every := coreCreateToken(t, e.dir, "every", "read", "profiles:write", "hosts:write", "webhooks:admin", "dotfiles:write", "packages:request")
	rec := e.coreServe(coreWithToken(coreRequest(http.MethodGet, sessionProbePath, nil, nil), every))
	if rec.Code != http.StatusForbidden || coreErrorOf(rec) != notForTokensMessage {
		t.Fatalf("token with every scope: %d %q, want 403 %q", rec.Code, coreErrorOf(rec), notForTokensMessage)
	}
	r := coreWithToken(coreRequest(http.MethodGet, sessionProbePath, nil, nil), every)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
	if rec := e.coreServe(r); rec.Code != http.StatusForbidden || coreErrorOf(rec) != notForTokensMessage {
		t.Fatalf("token next to a valid session: %d %q, want 403 %q", rec.Code, coreErrorOf(rec), notForTokensMessage)
	}
	wrong := coreWithToken(coreRequest(http.MethodGet, sessionProbePath, nil, nil), "envmgr_"+strings.Repeat("0", 64))
	if rec := e.coreServe(wrong); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d, want 401", rec.Code)
	}
	wantNoAudit(t, e)
}

// keysOf lists a decoded body's field names (never its values) for a
// failure message.
func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The probe answers only GET: another method is not a session probe.
func TestSessionProbeIsGetOnly(t *testing.T) {
	e := coreNewEnv(t)
	rec := e.coreServe(e.coreWithSession(coreRequest(http.MethodPost, sessionProbePath, nil, nil)))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST probe: %d, want 405", rec.Code)
	}
}
