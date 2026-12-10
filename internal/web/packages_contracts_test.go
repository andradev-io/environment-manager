package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// Phase F contracts (C0, kept by F-5): the six package request routes are
// registered with the scope and idempotency of section 6, and their handlers
// run only behind the same authentication, CSRF, scope and never-for-tokens
// checks as every other route. No machine is enrolled here: nothing is
// relayed or stored (the F-5 tests in f5_*_test.go cover the handlers).

const pkgWebRequestID = "00112233445566778899aabbccddeeff"

var packagesWebRoutes = []struct {
	method, path, pattern, scope string
}{
	{http.MethodPost, "/api/v1/machines/kid/packages/options", "POST /api/v1/machines/{machine}/packages/options", "packages:request"},
	{http.MethodPost, "/api/v1/machines/kid/packages/requests", "POST /api/v1/machines/{machine}/packages/requests", "packages:request"},
	{http.MethodPost, "/api/v1/machines/kid/packages/requests/" + pkgWebRequestID + "/send", "POST /api/v1/machines/{machine}/packages/requests/{id}/send", scopeNever},
	{http.MethodPost, "/api/v1/machines/kid/packages/requests/" + pkgWebRequestID + "/cancel", "POST /api/v1/machines/{machine}/packages/requests/{id}/cancel", "packages:request"},
	{http.MethodGet, "/api/v1/machines/kid/packages/requests", "GET /api/v1/machines/{machine}/packages/requests", "read"},
	{http.MethodGet, "/api/v1/machines/kid/packages/requests/" + pkgWebRequestID, "GET /api/v1/machines/{machine}/packages/requests/{id}", "read"},
}

func pkgWebRequest(method, path string) *http.Request {
	var body []byte
	if method != http.MethodGet {
		body = []byte(`{"packageNames":["git"]}`)
	}
	return coreRequest(method, path, body, nil)
}

// wantHandled fails unless rec is an answer of the route's handler: never the
// C0 stub's 501, nor a refusal of the authentication layer.
func wantHandled(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	switch {
	case rec.Code == http.StatusNotImplemented,
		rec.Code == http.StatusUnauthorized,
		rec.Code == http.StatusForbidden && (coreErrorOf(rec) == scopeMissingMessage || coreErrorOf(rec) == notForTokensMessage):
		t.Fatalf("%s: %d %s, want the handler's answer", what, rec.Code, rec.Body.String())
	}
}

func TestPackagesRoutesAreRegisteredWithTheirRules(t *testing.T) {
	e := coreNewEnv(t)
	registered := map[string]bool{}
	for _, p := range e.stack.routes.patterns {
		registered[p] = true
	}
	for _, r := range packagesWebRoutes {
		if !registered[r.pattern] {
			t.Fatalf("%s is not registered", r.pattern)
		}
		rule, ok := apiRouteRules[r.pattern]
		wantIdem := idemCache
		if r.method == http.MethodGet {
			wantIdem = ""
		}
		if !ok || rule.scope != r.scope || rule.idem != wantIdem {
			t.Fatalf("%s: rule %+v, want scope %s idem %q", r.pattern, rule, r.scope, wantIdem)
		}
		// the mux itself resolves a request to the pattern, so the rule
		// applies (routeRuleFor)
		got, ok := routeRuleFor(e.stack.api, pkgWebRequest(r.method, r.path))
		if !ok || got != rule {
			t.Fatalf("%s %s resolves to %+v", r.method, r.path, got)
		}
	}
}

func TestPackagesRoutesRunBehindAuthentication(t *testing.T) {
	e := coreNewEnv(t)
	pkgTok := coreCreateToken(t, e.dir, "pkg", "packages:request")
	readTok := coreCreateToken(t, e.dir, "reader", "read")
	otherTok := coreCreateToken(t, e.dir, "other", "profiles:write", "hosts:write", "dotfiles:write", "webhooks:admin")
	var every []string
	for s := range admin.ValidScopes {
		every = append(every, s)
	}
	everyTok := coreCreateToken(t, e.dir, "every", every...)

	for _, r := range packagesWebRoutes {
		what := r.method + " " + r.path
		// no session, no token
		if rec := e.coreServe(pkgWebRequest(r.method, r.path)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without authentication: %d", what, rec.Code)
		}
		// a session: the handler
		rec := e.coreServe(e.coreWithSession(pkgWebRequest(r.method, r.path)))
		wantHandled(t, what+" (session)", rec)
		// a session write without its CSRF header is refused first
		if r.method != http.MethodGet {
			req := e.coreWithSession(pkgWebRequest(r.method, r.path))
			req.Header.Del("X-CSRF-Token")
			if rec := e.coreServe(req); rec.Code != http.StatusForbidden {
				t.Fatalf("%s without CSRF: %d", what, rec.Code)
			}
		}
		for _, tc := range []struct {
			name, tok string
			has       bool
		}{
			{"packages:request", pkgTok, r.scope == "packages:request"},
			{"read", readTok, r.scope == "read"},
			{"other scopes", otherTok, false},
			{"every scope", everyTok, r.scope != scopeNever},
		} {
			rec := e.coreServe(coreWithToken(pkgWebRequest(r.method, r.path), tc.tok))
			switch {
			case r.scope == scopeNever:
				if rec.Code != http.StatusForbidden || coreErrorOf(rec) != notForTokensMessage {
					t.Fatalf("%s with a %s token: %d %q, want 403 %q", what, tc.name, rec.Code, coreErrorOf(rec), notForTokensMessage)
				}
			case tc.has:
				wantHandled(t, what+" ("+tc.name+" token)", rec)
			default:
				if rec.Code != http.StatusForbidden || coreErrorOf(rec) != scopeMissingMessage {
					t.Fatalf("%s with a %s token: %d %q, want 403 %q", what, tc.name, rec.Code, coreErrorOf(rec), scopeMissingMessage)
				}
			}
		}
	}
	// A refusal is never kept for an Idempotency-Key replay: the same
	// request runs again and is refused again (a session's create without
	// its TOTP code).
	for i := 0; i < 2; i++ {
		req := e.coreWithSession(pkgWebRequest(http.MethodPost, "/api/v1/machines/kid/packages/requests"))
		req.Header.Set(idempotencyKeyHeader, "pkg-c0-key")
		rec := e.coreServe(req)
		if rec.Code != http.StatusBadRequest || coreErrorOf(rec) != "totpCode is required" {
			t.Fatalf("keyed create: %d %s", rec.Code, rec.Body.String())
		}
	}
	if _, done := coreCacheCounts(e.stack.idem); done != 0 {
		t.Fatalf("the idempotency cache kept %d refusals", done)
	}
}
