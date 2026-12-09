package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// Phase F contracts (C0): the six package request routes are registered with
// the scope and idempotency of section 6, and until work package F-5 builds
// them they answer 501 not_implemented, only behind the same authentication,
// CSRF, scope and never-for-tokens checks as every other route. No machine is
// involved: nothing is relayed or stored.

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

// wantNotImplemented fails unless rec is the stubs' 501.
func wantNotImplemented(t *testing.T, what string, code int, body []byte) {
	t.Helper()
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(body, &e); err != nil || code != http.StatusNotImplemented || e.Code != "not_implemented" || e.Error != "package requests are not implemented in this build" {
		t.Fatalf("%s: %d %s, want 501 not_implemented", what, code, body)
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

func TestPackagesStubsAnswer501BehindAuthentication(t *testing.T) {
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
		// a session: the stub
		rec := e.coreServe(e.coreWithSession(pkgWebRequest(r.method, r.path)))
		wantNotImplemented(t, what+" (session)", rec.Code, rec.Body.Bytes())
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
				wantNotImplemented(t, what+" ("+tc.name+" token)", rec.Code, rec.Body.Bytes())
			default:
				if rec.Code != http.StatusForbidden || coreErrorOf(rec) != scopeMissingMessage {
					t.Fatalf("%s with a %s token: %d %q, want 403 %q", what, tc.name, rec.Code, coreErrorOf(rec), scopeMissingMessage)
				}
			}
		}
	}
	// A 501 is never kept for an Idempotency-Key replay: the same request
	// runs again and answers 501 again.
	for i := 0; i < 2; i++ {
		req := e.coreWithSession(pkgWebRequest(http.MethodPost, "/api/v1/machines/kid/packages/requests"))
		req.Header.Set(idempotencyKeyHeader, "pkg-c0-key")
		rec := e.coreServe(req)
		wantNotImplemented(t, "keyed create", rec.Code, rec.Body.Bytes())
	}
	if _, done := coreCacheCounts(e.stack.idem); done != 0 {
		t.Fatalf("the idempotency cache kept %d answers of a stub", done)
	}
}
