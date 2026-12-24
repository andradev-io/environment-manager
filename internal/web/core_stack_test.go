package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

const corePutPath = "/api/v1/machines/kid/profiles/p"

// Authentication runs before the idempotency layer (D1): a refused request
// neither reads nor writes the cache, whatever key it carries, so the same
// key still runs normally once the caller is authenticated.
func TestCoreUnauthenticatedRequestsNeverTouchTheCache(t *testing.T) {
	e := coreNewEnv(t)
	agent := coreStartAgent(t, e, "kid", false)
	body := coreJSON(t, putProfileRequest{Vars: map[string]string{"A": "1"}})
	key := map[string]string{idempotencyKeyHeader: "K1"}
	gone, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	e.sessMgr.Destroy(gone.ID)
	// The layer asks for the route policy first thing on every write it
	// sees: counting those calls shows whether a request reached the cache
	// at all, even one that would leave nothing behind.
	var reached atomic.Int64
	policy := e.stack.idem.policy
	e.stack.idem.policy = func(r *http.Request) idemPolicy {
		reached.Add(1)
		return policy(r)
	}
	withCookies := func(id, csrf, header string) *http.Request {
		r := coreRequest(http.MethodPut, corePutPath, body, key)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: id})
		if csrf != "" {
			r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
		}
		if header != "" {
			r.Header.Set("X-CSRF-Token", header)
		}
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want int
	}{
		{"no credentials", coreRequest(http.MethodPut, corePutPath, body, key), http.StatusUnauthorized},
		{"invalid key, no credentials", coreRequest(http.MethodPut, corePutPath, body, map[string]string{idempotencyKeyHeader: "bad key"}), http.StatusUnauthorized},
		{"session without CSRF", withCookies(e.sess.ID, "", ""), http.StatusForbidden},
		{"wrong CSRF", withCookies(e.sess.ID, e.sess.CSRFToken, "wrong"), http.StatusForbidden},
		{"destroyed session", withCookies(gone.ID, gone.CSRFToken, gone.CSRFToken), http.StatusUnauthorized},
		{"unknown token", coreWithToken(coreRequest(http.MethodPut, corePutPath, body, key), "envmgr_"+strings.Repeat("0", 64)), http.StatusUnauthorized},
		{"malformed token", coreWithToken(coreRequest(http.MethodPut, corePutPath, body, key), "not-a-token"), http.StatusUnauthorized},
	}
	for _, c := range cases {
		rec := e.coreServe(c.req)
		if rec.Code != c.want {
			t.Fatalf("%s: got %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body.String())
		}
		if keys, _ := coreCacheCounts(e.stack.idem); keys != 0 || reached.Load() != 0 {
			t.Fatalf("%s: the request reached the idempotency layer (%d keys held)", c.name, keys)
		}
	}
	if n := agent.jobs.Load(); n != 0 {
		t.Fatalf("refused requests reached the child %d times", n)
	}
	rec := e.coreServe(e.coreWithSession(coreRequest(http.MethodPut, corePutPath, body, key)))
	if rec.Code != http.StatusOK || rec.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("authenticated request with the same key: %d replayed=%q", rec.Code, rec.Header().Get(idempotencyReplayedHeader))
	}
	if n := agent.jobs.Load(); n != 1 || reached.Load() != 1 {
		t.Fatalf("child ran %d jobs and the layer saw %d requests, want 1 and 1", n, reached.Load())
	}
}

// Every /api/v1 body is capped at 1 MiB and the login body at 16 KiB (D6):
// over the cap is a 413, declared or streamed, with or without a key.
func TestCoreOversizedBodiesGet413(t *testing.T) {
	e := coreNewEnv(t)
	agent := coreStartAgent(t, e, "kid", false)
	prefix := []byte(`{"vars":{"A":"1"}}`)
	pad := func(n int) []byte {
		return append(append([]byte{}, prefix...), bytes.Repeat([]byte(" "), n-len(prefix))...)
	}

	declared := coreRequest(http.MethodPut, corePutPath, pad(maxAPIBodyBytes+1), nil)
	if rec := e.coreServe(declared); rec.Code != http.StatusRequestEntityTooLarge || coreErrorOf(rec) != bodyTooLargeMessage {
		t.Fatalf("declared oversize: %d %q", rec.Code, coreErrorOf(rec))
	}
	for _, key := range []string{"", "big-1"} {
		r := e.coreWithSession(coreRequest(http.MethodPut, corePutPath, pad(maxAPIBodyBytes+1), nil))
		r.ContentLength = -1 // streamed: only the reader can notice
		if key != "" {
			r.Header.Set(idempotencyKeyHeader, key)
		}
		if rec := e.coreServe(r); rec.Code != http.StatusRequestEntityTooLarge || coreErrorOf(rec) != bodyTooLargeMessage {
			t.Fatalf("streamed oversize (key %q): %d %q", key, rec.Code, coreErrorOf(rec))
		}
	}
	if keys, _ := coreCacheCounts(e.stack.idem); keys != 0 || agent.jobs.Load() != 0 {
		t.Fatalf("oversized bodies left %d keys and ran %d jobs", keys, agent.jobs.Load())
	}
	atCap := e.coreWithSession(coreRequest(http.MethodPut, corePutPath, pad(maxAPIBodyBytes), map[string]string{idempotencyKeyHeader: "at-cap"}))
	if rec := e.coreServe(atCap); rec.Code != http.StatusOK {
		t.Fatalf("a body of exactly 1 MiB: %d %s", rec.Code, rec.Body.String())
	}

	loginBody := []byte(`{"password":"` + strings.Repeat("a", maxLoginBodyBytes) + `","totpCode":"000000"}`)
	if rec := e.coreServe(coreRequest(http.MethodPost, "/api/v1/login", loginBody, nil)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared oversize login: %d", rec.Code)
	}
	streamed := coreRequest(http.MethodPost, "/api/v1/login", loginBody, nil)
	streamed.ContentLength = -1
	if rec := e.coreServe(streamed); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("streamed oversize login: %d", rec.Code)
	}
	if n := len(e.notifier.coreNamed("admin.login_failed")); n != 0 {
		t.Fatalf("a refused login body emitted %d login_failed events", n)
	}
}

// D7: ten failed bearer attempts from one IP within five minutes lock that
// IP out with 429 and Retry-After; the log shows the IP and at most 12
// characters of each presented token.
func TestCoreBearerFailuresLockTheClientIP(t *testing.T) {
	e := coreNewEnv(t)
	good := coreCreateToken(t, e.dir, "reader", "read")
	wrong := "envmgr_" + strings.Repeat("ab", 32)
	const attacker = "198.51.100.7"
	get := func(tok, ip string) *http.Request {
		return coreFrom(coreWithToken(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil), tok), ip)
	}
	for i := 1; i <= bearerMaxFailures; i++ {
		presented := wrong
		if i%2 == 0 {
			presented = "garbage-token-value-" + strconv.Itoa(i)
		}
		if rec := e.coreServe(get(presented, attacker)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: got %d, want 401", i, rec.Code)
		}
	}
	rec := e.coreServe(get(good, attacker))
	if rec.Code != http.StatusTooManyRequests || coreErrorOf(rec) != bearerLockedMessage {
		t.Fatalf("after %d failures a valid token got %d %q, want 429", bearerMaxFailures, rec.Code, coreErrorOf(rec))
	}
	if ra := rec.Header().Get("Retry-After"); ra != "300" {
		t.Fatalf("Retry-After %q, want 300", ra)
	}
	if rec := e.coreServe(get(good, "198.51.100.8")); rec.Code != http.StatusOK {
		t.Fatalf("another IP: got %d, want 200", rec.Code)
	}
	logs := e.webLog.String()
	if got := strings.Count(logs, "token authentication failed from "+attacker); got != bearerMaxFailures {
		t.Fatalf("logged %d failures, want %d:\n%s", got, bearerMaxFailures, logs)
	}
	if strings.Count(logs, "locked for") != 1 {
		t.Fatalf("lock not logged once:\n%s", logs)
	}
	if !strings.Contains(logs, `"`+wrong[:12]+`"`) || !strings.Contains(logs, `"garbage-toke"`) {
		t.Fatalf("log lacks the 12-character prefixes:\n%s", logs)
	}
	if strings.Contains(logs, wrong[:13]) || strings.Contains(logs, "garbage-token") || strings.Contains(logs, good[:13]) {
		t.Fatalf("log shows more than 12 characters of a token:\n%s", logs)
	}
}

// A replay never runs the write again, on the session path and on the token
// path, and the two requesters never share entries.
func TestCoreReplayRunsTheWriteOnce(t *testing.T) {
	e := coreNewEnv(t)
	agent := coreStartAgent(t, e, "kid", false)
	tok := coreCreateToken(t, e.dir, "ci", "profiles:write")
	body := coreJSON(t, setVarRequest{Variable: "A", Value: "1"})
	const path = "/api/v1/machines/kid/profiles/p/set"
	key := map[string]string{idempotencyKeyHeader: "same-key"}
	paths := []struct {
		name  string
		build func() *http.Request
	}{
		{"session", func() *http.Request { return e.coreWithSession(coreRequest(http.MethodPost, path, body, key)) }},
		{"token", func() *http.Request { return coreWithToken(coreRequest(http.MethodPost, path, body, key), tok) }},
	}
	for _, p := range paths {
		before := agent.jobs.Load()
		first := e.coreServe(p.build())
		if first.Code != http.StatusOK || first.Header().Get(idempotencyReplayedHeader) != "" {
			t.Fatalf("%s first: %d replayed=%q", p.name, first.Code, first.Header().Get(idempotencyReplayedHeader))
		}
		second := e.coreServe(p.build())
		if second.Header().Get(idempotencyReplayedHeader) != "true" || second.Code != first.Code || second.Body.String() != first.Body.String() {
			t.Fatalf("%s replay: %d %q", p.name, second.Code, second.Body.String())
		}
		if ran := agent.jobs.Load() - before; ran != 1 {
			t.Fatalf("%s: the child ran %d jobs for a request and its replay, want 1", p.name, ran)
		}
	}
}

// A token revoked and created again under the same name is a new requester
// (D6): it never gets the old token's kept responses.
func TestCoreTokenIdentityChangesAfterRecreate(t *testing.T) {
	e := coreNewEnv(t)
	agent := coreStartAgent(t, e, "kid", false)
	body := coreJSON(t, putProfileRequest{Vars: map[string]string{"A": "1"}})
	send := func(tok string) *httptest.ResponseRecorder {
		return e.coreServe(coreWithToken(coreRequest(http.MethodPut, corePutPath, body, map[string]string{idempotencyKeyHeader: "deploy-1"}), tok))
	}
	first := coreCreateToken(t, e.dir, "ci", "profiles:write")
	if rec := send(first); rec.Code != http.StatusOK {
		t.Fatalf("first token: %d", rec.Code)
	}
	if rec := send(first); rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("first token: no replay")
	}
	if err := admin.RevokeToken(e.dir, "ci"); err != nil {
		t.Fatal(err)
	}
	if rec := send(first); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d, want 401", rec.Code)
	}
	time.Sleep(2 * time.Millisecond) // a distinct creation time even on coarse clocks
	second := coreCreateToken(t, e.dir, "ci", "profiles:write")
	rec := send(second)
	if rec.Code != http.StatusOK || rec.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("re-created token got the old response: %d replayed=%q", rec.Code, rec.Header().Get(idempotencyReplayedHeader))
	}
	if n := agent.jobs.Load(); n != 2 {
		t.Fatalf("child ran %d jobs, want 2", n)
	}
}

// Reveal answers a value: it is never cached, whatever key it carries, and
// the repeat is a fresh request (refused here: its TOTP step is used).
func TestCoreRevealIsNeverCached(t *testing.T) {
	e := coreNewEnv(t)
	invSecret, _, err := e.hub.State().CreateInvite("m1", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := e.hub.State().Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	const value = "core-reveal-value-never-cached"
	startAgent(t, func(ctx context.Context) { runFakeAgent(ctx, e.hub.PublicHandler(), cred, value) })
	waitOnline(t, e.hub, "m1")
	if err := e.hub.State().SaveInventory("m1", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "p1", VarNames: []string{"V"}}},
	}); err != nil {
		t.Fatal(err)
	}
	code, _ := totpCode(t, e.coreSecret(t))
	body := coreJSON(t, revealRequest{Machine: "m1", Variable: "V", TOTPCode: code})
	build := func() *http.Request {
		return e.coreWithSession(coreRequest(http.MethodPost, "/api/v1/profiles/p1/reveal", body, map[string]string{idempotencyKeyHeader: "reveal-1"}))
	}
	first := e.coreServe(build())
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), value) {
		t.Fatalf("reveal: %d %s", first.Code, first.Body.String())
	}
	if keys, _ := coreCacheCounts(e.stack.idem); keys != 0 {
		t.Fatalf("reveal left %d keys in the cache", keys)
	}
	second := e.coreServe(build())
	if second.Code != http.StatusUnauthorized || second.Header().Get(idempotencyReplayedHeader) != "" || strings.Contains(second.Body.String(), value) {
		t.Fatalf("repeated reveal: %d replayed=%q %s", second.Code, second.Header().Get(idempotencyReplayedHeader), second.Body.String())
	}
}

// The webhook subscription create answers a signing secret once: with a key
// only a marker is kept, and the replay is a 409 without the secret (D5).
func TestCoreMarkerRouteReplayHasNoSecret(t *testing.T) {
	e := coreNewEnv(t)
	tok := coreCreateToken(t, e.dir, "hooks", "webhooks:admin")
	body := coreJSON(t, map[string]any{"name": "ci", "url": "https://example.com/hook", "events": []string{"profile.changed"}})
	build := func() *http.Request {
		return coreWithToken(coreRequest(http.MethodPost, "/api/v1/webhooks/subscriptions", body, map[string]string{idempotencyKeyHeader: "sub-1"}), tok)
	}
	first := e.coreServe(build())
	if first.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", first.Code, first.Body.String())
	}
	var created createSubscriptionResponse
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil || created.Secret == "" {
		t.Fatalf("create response %s: %v", first.Body.String(), err)
	}
	second := e.coreServe(build())
	if second.Code != http.StatusConflict || coreErrorOf(second) != idemMarkerMessage {
		t.Fatalf("replay: %d %q, want 409 %q", second.Code, coreErrorOf(second), idemMarkerMessage)
	}
	if strings.Contains(second.Body.String(), created.Secret) {
		t.Fatal("the marker replay holds the signing secret")
	}
	e.stack.idem.mu.Lock()
	defer e.stack.idem.mu.Unlock()
	for _, entry := range e.stack.idem.entries {
		if !entry.marker || entry.body != nil {
			t.Fatalf("the cache keeps a body for a one-time secret route: %q", entry.body)
		}
	}
}

// Every route with a rule: a token without its scope gets 403, a token with
// only its scope is let through; never-for-tokens routes refuse every token.
// Tokens are made per scope (Authenticate compares every stored hash).
func TestCoreTokenScopesOverEveryRoute(t *testing.T) {
	e := coreNewEnv(t)
	live := []string{"read", "profiles:write", "hosts:write", "webhooks:admin", "dotfiles:write", "packages:request"}
	allScopes := append([]string{}, live...) // no reserved scope is left since phase F
	byScope := map[string][]string{}
	for pattern, rule := range apiRouteRules {
		byScope[rule.scope] = append(byScope[rule.scope], pattern)
	}
	for scope := range byScope {
		if scope != scopeNever && !admin.ValidScopes[scope] {
			t.Fatalf("a rule names unknown scope %q", scope)
		}
	}
	for _, scope := range live {
		patterns := byScope[scope]
		sort.Strings(patterns)
		only := coreCreateToken(t, e.dir, "only", scope)
		var others []string
		for _, s := range allScopes {
			if s != scope {
				others = append(others, s)
			}
		}
		allBut := coreCreateToken(t, e.dir, "all-but", others...)
		for _, p := range patterns {
			rec := e.coreServe(coreWithToken(coreRequestFor(p), allBut))
			if rec.Code != http.StatusForbidden || coreErrorOf(rec) != scopeMissingMessage {
				t.Fatalf("%s without %s: %d %q, want 403 %q", p, scope, rec.Code, coreErrorOf(rec), scopeMissingMessage)
			}
			rec = e.coreServe(coreWithToken(coreRequestFor(p), only))
			if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized || rec.Code == http.StatusTooManyRequests {
				t.Fatalf("%s with only %s: %d %q, want it let through", p, scope, rec.Code, coreErrorOf(rec))
			}
		}
		for _, name := range []string{"only", "all-but"} {
			if err := admin.RevokeToken(e.dir, name); err != nil {
				t.Fatal(err)
			}
		}
	}
	every := coreCreateToken(t, e.dir, "every", allScopes...)
	for _, p := range byScope[scopeNever] {
		rec := e.coreServe(coreWithToken(coreRequestFor(p), every))
		if rec.Code != http.StatusForbidden || coreErrorOf(rec) != notForTokensMessage {
			t.Fatalf("%s with every scope: %d %q, want 403 %q", p, rec.Code, coreErrorOf(rec), notForTokensMessage)
		}
	}
	// A path no route serves is closed to tokens too (deny by default).
	if rec := e.coreServe(coreWithToken(coreRequest(http.MethodGet, "/api/v1/nothing-here", nil, nil), every)); rec.Code != http.StatusForbidden {
		t.Fatalf("unrouted path with a token: %d, want 403", rec.Code)
	}
}

// D11: a token never reaches the TOTP re-check of hosts apply and unapply,
// so token attempts never charge the TOTP limiter of anyone.
func TestCoreTokenAttemptsNeverChargeTheTOTPLimiter(t *testing.T) {
	e := coreNewEnv(t)
	tok := coreCreateToken(t, e.dir, "hosts", "read", "hosts:write", "profiles:write")
	paths := []string{"/api/v1/machines/kid/profiles/dev/apply", "/api/v1/machines/kid/hosts/apply"}
	for i := 0; i < 2*revealMaxFailures; i++ {
		body := coreJSON(t, map[string]any{"totpCode": "000000"})
		rec := e.coreServe(coreWithToken(coreRequest(http.MethodPost, paths[i%2], body, nil), tok))
		if rec.Code != http.StatusForbidden || coreErrorOf(rec) != notForTokensMessage {
			t.Fatalf("attempt %d: %d %q", i+1, rec.Code, coreErrorOf(rec))
		}
	}
	e.stack.h.revealLimiter.mu.Lock()
	charged := len(e.stack.h.revealLimiter.keys)
	e.stack.h.revealLimiter.mu.Unlock()
	if charged != 0 {
		t.Fatalf("token attempts charged %d TOTP limiter keys", charged)
	}
}

// C10-09: a fan-out retried while the first run is still relaying is refused
// with 409 instead of running again; once the first run finishes the retry
// gets its response, and the child ran the job once.
func TestCoreFanoutRetryWhileRunningIsNotAppliedTwice(t *testing.T) {
	e := coreNewEnv(t)
	agent := coreStartAgent(t, e, "kid", true)
	if err := e.hub.State().SetTags("kid", []string{"fleet"}); err != nil {
		t.Fatal(err)
	}
	body := coreJSON(t, fanoutRequest{Tags: []string{"fleet"}, Profile: "p", Variable: "A", Value: "1"})
	send := func() *httptest.ResponseRecorder {
		return e.coreServe(e.coreWithSession(coreRequest(http.MethodPost, "/api/v1/fanout/use", body, map[string]string{idempotencyKeyHeader: "fan-1"})))
	}
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstDone <- send() }()
	select {
	case <-agent.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never got the fan-out job")
	}
	retry := send()
	if retry.Code != http.StatusConflict || coreErrorOf(retry) != idemInFlightMessage {
		t.Fatalf("retry while running: %d %q, want 409 %q", retry.Code, coreErrorOf(retry), idemInFlightMessage)
	}
	agent.gate <- struct{}{}
	first := <-firstDone
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"ok":true`) {
		t.Fatalf("first fan-out: %d %s", first.Code, first.Body.String())
	}
	replay := send()
	if replay.Header().Get(idempotencyReplayedHeader) != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("retry after the run: %d replayed=%q", replay.Code, replay.Header().Get(idempotencyReplayedHeader))
	}
	if n := agent.jobs.Load(); n != 1 {
		t.Fatalf("the child ran %d jobs, want 1", n)
	}
}
