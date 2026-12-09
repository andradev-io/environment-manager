package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// bearerReq sends a request with an Authorization: Bearer header (API token
// path: no session cookie, no CSRF header). Extra headers (e.g.
// Idempotency-Key) ride along.
func (e *writeEnv) bearerReq(t *testing.T, method, path, token string, extra map[string]string, body any) *httptest.ResponseRecorder {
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
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

// newToken creates a token directly in the env's parent dir (the store side,
// bypassing the session-only REST endpoints).
func newToken(t *testing.T, parentDir, name string, scopes []string) string {
	t.Helper()
	plain, _, err := admin.CreateToken(parentDir, name, scopes, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	return plain
}

// Group 1: scope enforcement per endpoint — right scope passes, wrong/missing
// scope is 403.
func TestTokenScopeEnforcement(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	readTok := newToken(t, e.state.Dir(), "reader", []string{"read"})
	writeTok := newToken(t, e.state.Dir(), "writer", []string{"profiles:write"})

	if rec := e.bearerReq(t, http.MethodGet, "/api/v1/machines", readTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("GET machines with read scope: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.bearerReq(t, http.MethodGet, "/api/v1/machines", writeTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET machines with profiles:write only: got %d, want 403", rec.Code)
	}
	// Write endpoint with the right scope: passes auth (any later relay
	// failure must not be 401/403 from the middleware).
	rec := e.bearerReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", writeTok, nil,
		setVarRequest{Variable: "S", Value: "1"})
	if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
		t.Fatalf("set with profiles:write: got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.bearerReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", readTok, nil,
		setVarRequest{Variable: "S", Value: "1"}); rec.Code != http.StatusForbidden {
		t.Fatalf("set with read only: got %d, want 403", rec.Code)
	}
	// Route with no scope entry: 403 before any handler.
	if rec := e.bearerReq(t, http.MethodGet, "/api/v1/does-not-exist", readTok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("unknown route with token: got %d, want 403", rec.Code)
	}
}

// Group 1: route-coverage — the scope table covers every registered route,
// with the expected scopes, no duplicates, and its own matcher resolves each
// entry's concrete form. A new endpoint without an entry fails here.
func TestRouteScopeCoverage(t *testing.T) {
	expected := []routeScope{
		{"POST", "/api/v1/login", scopeNever},
		{"POST", "/api/v1/logout", scopeNever},
		{"GET", "/api/v1/machines", "read"},
		{"GET", "/api/v1/machines/{name}", "read"},
		{"GET", "/api/v1/machines/{name}/inventory", "read"},
		{"GET", "/api/v1/profiles", "read"},
		{"GET", "/api/v1/profiles/{name}", "read"},
		{"POST", "/api/v1/profiles/{name}/reveal", scopeNever},
		{"PUT", "/api/v1/machines/{machine}/profiles/{profile}", "profiles:write"},
		{"POST", "/api/v1/machines/{machine}/profiles/{profile}/set", "profiles:write"},
		{"POST", "/api/v1/machines/{machine}/profiles/{profile}/unset", "profiles:write"},
		{"DELETE", "/api/v1/machines/{machine}/profiles/{profile}", "profiles:write"},
		{"POST", "/api/v1/machines/{machine}/profiles/{profile}/apply", "hosts:write"},
		{"POST", "/api/v1/machines/{machine}/hosts/apply", "hosts:write"},
		{"POST", "/api/v1/machines/{machine}/hosts", "hosts:write"},
		{"DELETE", "/api/v1/machines/{machine}/hosts/{hostname}", "hosts:write"},
		{"POST", "/api/v1/machines/{machine}/hosts/{group}/enabled", "hosts:write"},
		{"DELETE", "/api/v1/machines/{machine}/grants/{cap}", scopeNever},
		{"GET", "/api/v1/audit", "read"},
		{"POST", "/api/v1/tags", "profiles:write"},
		{"GET", "/api/v1/tags", "read"},
		{"POST", "/api/v1/fanout/use", "profiles:write"},
		{"POST", "/api/v1/fanout/unset", "profiles:write"},
		{"POST", "/api/v1/fanout/delete", "profiles:write"},
		{"POST", "/api/v1/fanout/push-template", "profiles:write"},
		{"GET", "/api/v1/templates", "read"},
		{"PUT", "/api/v1/templates/{name}", "profiles:write"},
		{"DELETE", "/api/v1/templates/{name}", "profiles:write"},
		{"POST", "/api/v1/tokens", scopeNever},
		{"GET", "/api/v1/tokens", scopeNever},
		{"DELETE", "/api/v1/tokens/{name}", scopeNever},
		{"GET", "/api/v1/webhooks/subscriptions", "webhooks:admin"},
		{"POST", "/api/v1/webhooks/subscriptions", "webhooks:admin"},
		{"DELETE", "/api/v1/webhooks/subscriptions/{id}", "webhooks:admin"},
		{"GET", "/api/v1/webhooks/subscriptions/{id}/deliveries", "webhooks:admin"},
		{"POST", "/api/v1/webhooks/deliveries/{id}/resend", "webhooks:admin"},
	}
	if len(routeScopes) != len(expected) {
		t.Fatalf("routeScopes has %d entries, expected list has %d", len(routeScopes), len(expected))
	}
	seen := map[string]bool{}
	for _, exp := range expected {
		found := false
		for _, rs := range routeScopes {
			if rs.method == exp.method && rs.pattern == exp.pattern {
				if rs.scope != exp.scope {
					t.Fatalf("%s %s: scope %q, expected %q", exp.method, exp.pattern, rs.scope, exp.scope)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("route %s %s missing from routeScopes", exp.method, exp.pattern)
		}
		key := exp.method + " " + exp.pattern
		if seen[key] {
			t.Fatalf("duplicate scope entry for %s", key)
		}
		seen[key] = true
		concrete := concretePath(exp.pattern)
		if scope, ok := routeScopeFor(exp.method, concrete); !ok || scope != exp.scope {
			t.Fatalf("routeScopeFor(%s %s) = %q,%v", exp.method, concrete, scope, ok)
		}
	}
}

// concretePath replaces every {var} segment with a sample value.
func concretePath(pattern string) string {
	segs := strings.Split(strings.Trim(pattern, "/"), "/")
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			segs[i] = "sample"
		}
	}
	return "/" + strings.Join(segs, "/")
}

// Group 2: Bearer accepted on GET with read scope; token requests need no
// CSRF header; a session write without CSRF is still 403.
func TestTokenAuthVsSessionCSRF(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	tok := newToken(t, e.state.Dir(), "t", []string{"read", "profiles:write"})
	if rec := e.bearerReq(t, http.MethodGet, "/api/v1/machines", tok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("token GET without CSRF header: got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := e.writeReq(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authNoCSRF,
		setVarRequest{Variable: "A", Value: "1"}); rec.Code != http.StatusForbidden {
		t.Fatalf("session write without CSRF: got %d, want 403", rec.Code)
	}
}

// Group 3: expired token -> 401; REST create without expiry refused.
func TestTokenExpiryRules(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	plain := newToken(t, e.state.Dir(), "old", []string{"read"})
	// Force expiry by rewriting the stored record (admin test pattern).
	p := filepath.Join(e.state.Dir(), "tokens.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var list []admin.TokenRecord
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	list[0].ExpiresAt = time.Now().Add(-time.Minute).UTC()
	nb, _ := json.Marshal(list)
	if err := os.WriteFile(p, nb, 0600); err != nil {
		t.Fatal(err)
	}
	if rec := e.bearerReq(t, http.MethodGet, "/api/v1/machines", plain, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token: got %d, want 401", rec.Code)
	}
	// REST create without expires: 400. e.sess is a valid session.
	rec := e.writeReq(t, http.MethodPost, "/api/v1/tokens", authFull,
		map[string]any{"name": "noexp", "scopes": []string{"read"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create without expires: got %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// Group 4: tokens.json holds only bcrypt hashes; the plaintext never appears
// on disk or in the listing; duplicate active name is 409.
func TestTokenHashingNoLeak(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	rec := e.writeReq(t, http.MethodPost, "/api/v1/tokens", authFull,
		map[string]any{"name": "leak", "scopes": []string{"read"}, "expires": "90d"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: got %d: %s", rec.Code, rec.Body.String())
	}
	var cr createTokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cr.Token, admin.TokenPrefix) || len(cr.Token) != 71 {
		t.Fatalf("token shape %q", cr.Token)
	}
	b, err := os.ReadFile(filepath.Join(e.state.Dir(), "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), cr.Token) {
		t.Fatal("plaintext found in tokens.json")
	}
	if !strings.Contains(string(b), "$2") {
		t.Fatal("tokens.json holds no bcrypt hash")
	}
	rec = e.writeReq(t, http.MethodGet, "/api/v1/tokens", authFull, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, cr.Token) || strings.Contains(body, "$2") {
		t.Fatalf("listing leaks plaintext or hash: %s", body)
	}
	if !strings.Contains(body, `"prefix"`) {
		t.Fatal("listing lacks prefix")
	}
	rec = e.writeReq(t, http.MethodPost, "/api/v1/tokens", authFull,
		map[string]any{"name": "leak", "scopes": []string{"read"}, "expires": "90d"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name: got %d, want 409", rec.Code)
	}
}

// Group 5: tokens never reach reveal, grant removal, login/logout or the
// token endpoints, whatever scopes they hold.
func TestTokenRestrictedEndpoints(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	tok := newToken(t, e.state.Dir(), "all", []string{"read", "profiles:write", "hosts:write", "dotfiles:write", "packages:request", "webhooks:admin"})
	paths := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/login", map[string]string{"password": "x", "totpCode": "000000"}},
		{http.MethodPost, "/api/v1/logout", nil},
		{http.MethodPost, "/api/v1/profiles/p/reveal", map[string]string{"machine": "kid", "variable": "V", "totpCode": "000000"}},
		{http.MethodDelete, "/api/v1/machines/kid/grants/inventory", nil},
		{http.MethodPost, "/api/v1/tokens", map[string]any{"name": "x", "scopes": []string{"read"}, "expires": "30d"}},
		{http.MethodGet, "/api/v1/tokens", nil},
		{http.MethodDelete, "/api/v1/tokens/all", nil},
	}
	for _, p := range paths {
		if rec := e.bearerReq(t, p.method, p.path, tok, nil, p.body); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s with token: got %d, want 403", p.method, p.path, rec.Code)
		}
	}
}

// Group 6: idempotency on the token path. Same key+body replays verbatim
// (the child's store shows only the first application); same key+different
// body is 409 and applies nothing; no key applies normally.
func TestIdempotencyTokenPath(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	tok := newToken(t, e.state.Dir(), "idem", []string{"profiles:write"})
	const key = "retry-1"
	body1 := putProfileRequest{Vars: map[string]string{"C": "1"}}
	first := e.bearerReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/idem", tok,
		map[string]string{"Idempotency-Key": key}, body1)
	if first.Code != http.StatusOK {
		t.Fatalf("first put: got %d: %s", first.Code, first.Body.String())
	}
	if first.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatal("first request marked replayed")
	}
	second := e.bearerReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/idem", tok,
		map[string]string{"Idempotency-Key": key}, body1)
	if second.Code != first.Code || second.Body.String() != first.Body.String() {
		t.Fatalf("replay mismatch: %d/%s vs %d/%s", second.Code, second.Body.String(), first.Code, first.Body.String())
	}
	if second.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("replay lacks Idempotency-Replayed: true")
	}
	body2 := putProfileRequest{Vars: map[string]string{"D": "2"}}
	conflict := e.bearerReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/idem", tok,
		map[string]string{"Idempotency-Key": key}, body2)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("same key different body: got %d, want 409", conflict.Code)
	}
	p, err := e.store.Get("idem")
	if err != nil {
		t.Fatalf("child store: %v", err)
	}
	if p.Vars["C"] != "1" {
		t.Fatalf("first application lost: %v", p.Vars)
	}
	if _, ok := p.Vars["D"]; ok {
		t.Fatalf("conflicting body was applied: %v", p.Vars)
	}
	third := e.bearerReq(t, http.MethodPut, "/api/v1/machines/kid/profiles/idem", tok, nil, body2)
	if third.Code != http.StatusOK || third.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("no-key request: got %d, replayed=%q", third.Code, third.Header().Get(idempotencyReplayedHeader))
	}
	p, err = e.store.Get("idem")
	if err != nil || p.Vars["D"] != "2" {
		t.Fatalf("no-key apply failed: %v %v", err, p.Vars)
	}
}

// Idempotency cache unit tests: TTL eviction, replay/conflict, per-requester cap.
func TestIdempotencyCacheEviction(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	c := &idempotencyCache{entries: map[string][]idemEntry{}, now: func() time.Time { return now }}
	c.store("r", "k", "hash-a", 200, []byte("old"))
	c.mu.Lock()
	c.entries["r"][0].createdAt = now.Add(-25 * time.Hour)
	c.mu.Unlock()
	if _, res := c.lookup("r", "k", "hash-a"); res != lookupMiss {
		t.Fatal("expired entry replayed")
	}
	c.store("r", "k2", "hash-a", 201, []byte("x"))
	if _, res := c.lookup("r", "k2", "hash-a"); res != lookupReplay {
		t.Fatal("same key+hash not a replay")
	}
	if _, res := c.lookup("r", "k2", "hash-b"); res != lookupConflict {
		t.Fatal("same key different hash not a conflict")
	}
	for i := 0; i < idempotencyCap+5; i++ {
		c.store("c", "key", "h", 200, []byte("x"))
	}
	c.mu.Lock()
	l := len(c.entries["c"])
	c.mu.Unlock()
	if l != idempotencyCap {
		t.Fatalf("cache holds %d entries, want cap %d", l, idempotencyCap)
	}
}

// Webhook REST smoke: create (secret shown once, never served back), list
// (no secret), delete; token with webhooks:admin scope reaches them.
func TestWebhookRestSmoke(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	tok := newToken(t, e.state.Dir(), "wh", []string{"webhooks:admin"})
	rec := e.bearerReq(t, http.MethodPost, "/api/v1/webhooks/subscriptions", tok, nil,
		map[string]any{"name": "ci", "url": "https://example.com/hook", "events": []string{"profile.changed"}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create subscription: got %d: %s", rec.Code, rec.Body.String())
	}
	var cr createSubscriptionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	if cr.Secret == "" {
		t.Fatal("secret not shown at create")
	}
	rec = e.bearerReq(t, http.MethodGet, "/api/v1/webhooks/subscriptions", tok, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), cr.Secret) {
		t.Fatalf("list leaks secret or failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.bearerReq(t, http.MethodDelete, "/api/v1/webhooks/subscriptions/"+cr.Subscription.ID, tok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete subscription: got %d", rec.Code)
	}
}
