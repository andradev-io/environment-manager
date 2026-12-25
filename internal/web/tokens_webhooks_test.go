package web

import (
	"encoding/json"
	"fmt"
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

// Group 1: route coverage over what is actually registered. The routes come
// from the recorder that NewHandler registers through; a scan of the package
// source must find exactly those patterns, so a route registered on the mux
// directly (bypassing the recorder) fails. Each route must be live on the
// API mux under exactly that pattern and have a rule (a write also an
// idempotency policy), and every rule must belong to a registered route. A
// new endpoint without a rule, or a stale rule, fails here.
func TestRouteScopeCoverage(t *testing.T) {
	stack := newWebStack(nil, admin.NewSessionManager(), nil, t.TempDir(), nil)
	source := coreSourceRoutes(t)
	inSource := map[string]bool{}
	for _, p := range source {
		inSource[p] = true
	}
	registered := map[string]bool{}
	for _, p := range stack.routes.patterns {
		if !inSource[p] {
			t.Fatalf("recorded route %q not found in the source scan; the scan misses routes", p)
		}
		registered[p] = true
	}
	if len(registered) == 0 {
		t.Fatal("the recorder holds no route")
	}
	for _, p := range source {
		if !registered[p] {
			t.Fatalf("route %q is registered on the mux directly; register it through the routeRegistrar newWebStack passes", p)
		}
	}
	for p := range registered {
		if _, got := stack.api.Handler(coreRequestFor(p)); got != p {
			t.Fatalf("route %q: the API mux serves its sample request with %q", p, got)
		}
		rule, ok := apiRouteRules[p]
		if !ok {
			t.Fatalf("route %q has no entry in apiRouteRules", p)
		}
		if rule.scope != scopeNever && !admin.ValidScopes[rule.scope] {
			t.Fatalf("route %q: unknown scope %q", p, rule.scope)
		}
		method, _, _ := strings.Cut(p, " ")
		switch {
		case isStateChanging(method) && rule.idem != idemNone && rule.idem != idemMarker && rule.idem != idemCache:
			t.Fatalf("write route %q has no idempotency policy", p)
		case !isStateChanging(method) && rule.idem != "":
			t.Fatalf("read route %q has idempotency policy %q", p, rule.idem)
		}
	}
	for p := range apiRouteRules {
		if !registered[p] {
			t.Fatalf("apiRouteRules entry %q has no registered route", p)
		}
	}
}

// The owner decisions the table must keep (D5, D11): which routes are closed
// to tokens, which keep only a marker and which ignore the key.
func TestRouteRulesDecisions(t *testing.T) {
	want := map[string]routeRule{
		"POST /api/v1/login":                                       {scopeNever, idemNone},
		"POST /api/v1/logout":                                      {scopeNever, idemNone},
		"POST /api/v1/profiles/{name}/reveal":                      {scopeNever, idemNone},
		"POST /api/v1/machines/{machine}/profiles/{profile}/apply": {scopeNever, idemCache},
		"POST /api/v1/machines/{machine}/hosts/apply":              {scopeNever, idemCache},
		"POST /api/v1/tags":                                        {scopeNever, idemCache},
		"PUT /api/v1/templates/{name}":                             {scopeNever, idemCache},
		"DELETE /api/v1/templates/{name}":                          {scopeNever, idemCache},
		"POST /api/v1/tokens":                                      {scopeNever, idemMarker},
		"POST /api/v1/webhooks/subscriptions":                      {"webhooks:admin", idemMarker},
		"POST /api/v1/fanout/use":                                  {"profiles:write", idemCache},
		"POST /api/v1/fanout/push-template":                        {"profiles:write", idemCache},
		"GET /api/v1/templates":                                    {"read", ""},
		"GET /api/v1/tags":                                         {"read", ""},
		"GET /api/v1/config-servers":                               {"read", ""},
		"PUT /api/v1/config-servers/{name}":                        {scopeNever, idemCache},
		"DELETE /api/v1/config-servers/{name}":                     {scopeNever, idemCache},
		// Phase E decisions 5, 12, 13 and 14: status and plan are POST under
		// dotfiles:write, pull and unlink take dotfiles:write, link is
		// session-only; every one caches.
		"POST /api/v1/machines/{machine}/dotfiles/status": {"dotfiles:write", idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/plan":   {"dotfiles:write", idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/pull":   {"dotfiles:write", idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/unlink": {"dotfiles:write", idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/link":   {scopeNever, idemCache},
		// Phase F section 6: options, create and cancel take
		// packages:request, send is session-only; every write caches; the
		// lists are reads.
		"POST /api/v1/machines/{machine}/packages/options":              {"packages:request", idemCache},
		"POST /api/v1/machines/{machine}/packages/requests":             {"packages:request", idemCache},
		"POST /api/v1/machines/{machine}/packages/requests/{id}/send":   {scopeNever, idemCache},
		"POST /api/v1/machines/{machine}/packages/requests/{id}/cancel": {"packages:request", idemCache},
		"GET /api/v1/machines/{machine}/packages/requests":              {"read", ""},
		"GET /api/v1/machines/{machine}/packages/requests/{id}":         {"read", ""},
	}
	for p, w := range want {
		if got := apiRouteRules[p]; got != w {
			t.Fatalf("%s: rule %+v, want %+v", p, got, w)
		}
	}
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
// on disk or in the listing; duplicate active name is 409. Creating a token
// re-asks TOTP (D10), so this runs in the hosts env, which has admin creds.
func TestTokenHashingNoLeak(t *testing.T) {
	e := newHostsEnv(t)
	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
		map[string]any{"name": "leak", "scopes": []string{"read"}, "expires": "90d", "totp": e.code(t)})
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
	rec = hdlDo(t, e.handler, http.MethodGet, "/api/v1/tokens", e.sess, "", nil)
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
	// The create above used its TOTP step for the admin account: the
	// duplicate needs the code of a later step (e.code), in any session.
	e.freshSession(t)
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
		map[string]any{"name": "leak", "scopes": []string{"read"}, "expires": "90d", "totp": e.code(t)})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name: got %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

// Group 5: tokens never reach reveal, grant removal, login/logout or the
// token endpoints, whatever scopes they hold; since D11 neither the TOTP-gated
// hosts apply/unapply nor the hub-side tag and template writes.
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
		{http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", map[string]any{"totpCode": "000000"}},
		{http.MethodPost, "/api/v1/machines/kid/hosts/apply", map[string]any{"totpCode": "000000"}},
		{http.MethodPost, "/api/v1/tags", map[string]any{"machine": "kid", "tags": []string{"x"}}},
		{http.MethodPut, "/api/v1/templates/t1", map[string]any{"vars": map[string]string{"A": "1"}}},
		{http.MethodDelete, "/api/v1/templates/t1", nil},
	}
	for _, p := range paths {
		rec := e.bearerReq(t, p.method, p.path, tok, nil, p.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), notForTokensMessage) {
			t.Fatalf("%s %s with token: got %d %s, want 403 %q", p.method, p.path, rec.Code, rec.Body.String(), notForTokensMessage)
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

// Idempotency cache eviction with a fake clock (D6): an entry past the 24 h
// TTL is gone and its key reusable; a requester keeps at most 1000 entries
// and the cache 10000, the oldest evicted first.
func TestIdempotencyCacheEviction(t *testing.T) {
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	hs.coreSend(http.MethodPost, "/w", `{}`, "k", "r")
	hs.clock.advance(25 * time.Hour)
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "r"); rec.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatal("expired entry replayed")
	}
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "r"); rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("same key+request not a replay")
	}
	if rec := hs.coreSend(http.MethodPost, "/w", `{"x":1}`, "k", "r"); rec.Code != http.StatusConflict {
		t.Fatalf("same key different body: %d, want 409", rec.Code)
	}

	// Per requester: the 1001st key evicts that requester's oldest only.
	hs = coreNewHarness(idemCache, coreCreatedJSON)
	hs.coreSend(http.MethodPost, "/w", `{}`, "other-0", "other")
	for i := 0; i <= idempotencyPerRequester; i++ {
		hs.coreSend(http.MethodPost, "/w", `{}`, fmt.Sprintf("k%d", i), "busy")
		hs.clock.advance(time.Millisecond)
	}
	hs.cache.mu.Lock()
	busy := hs.cache.byRequester["busy"].Len()
	_, oldest := hs.cache.entries[idemKey{"busy", "k0"}]
	_, newest := hs.cache.entries[idemKey{"busy", fmt.Sprintf("k%d", idempotencyPerRequester)}]
	_, other := hs.cache.entries[idemKey{"other", "other-0"}]
	hs.cache.mu.Unlock()
	if busy != idempotencyPerRequester || oldest || !newest || !other {
		t.Fatalf("per-requester cap: busy holds %d (oldest kept %v, newest %v), other kept %v", busy, oldest, newest, other)
	}

	// In all: past 10000 the oldest entries of any requester go.
	hs = coreNewHarness(idemCache, coreCreatedJSON)
	requesters := idempotencyTotalEntries/idempotencyPerRequester + 1
	for r := 0; r < requesters; r++ {
		for i := 0; i < idempotencyPerRequester; i++ {
			hs.coreSend(http.MethodPost, "/w", `{}`, fmt.Sprintf("k%d", i), fmt.Sprintf("r%d", r))
		}
		hs.clock.advance(time.Second)
	}
	hs.cache.mu.Lock()
	total, first, last := hs.cache.all.Len(), hs.cache.byRequester["r0"], hs.cache.byRequester[fmt.Sprintf("r%d", requesters-1)]
	keys := len(hs.cache.entries)
	hs.cache.mu.Unlock()
	if total != idempotencyTotalEntries || keys != idempotencyTotalEntries || first != nil || last == nil || last.Len() != idempotencyPerRequester {
		t.Fatalf("total cap: %d done, %d keys, first requester kept %v", total, keys, first != nil)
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
