package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// coreClock is a settable clock for the idempotency cache.
type coreClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *coreClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *coreClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// coreCacheHarness is the idempotency layer in front of a counting handler,
// the way withAuth puts it in front of the API mux. The requester is the
// X-Core-Requester header (in the real stack it comes from authentication).
type coreCacheHarness struct {
	cache   *idempotencyCache
	clock   *coreClock
	runs    atomic.Int64
	handler http.Handler
}

func coreNewHarness(policy idemPolicy, inner http.HandlerFunc) *coreCacheHarness {
	hs := &coreCacheHarness{clock: &coreClock{t: time.Unix(1_700_000_000, 0)}}
	hs.cache = newIdempotencyCache(func(*http.Request) idemPolicy { return policy })
	hs.cache.now = hs.clock.now
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hs.runs.Add(1)
		inner(w, r)
	})
	requester := func(r *http.Request) string { return r.Header.Get("X-Core-Requester") }
	hs.handler = hs.cache.layer(requester, counted)
	return hs
}

// coreSend sends method path body with an Idempotency-Key ("" for none) as
// requester who.
func (hs *coreCacheHarness) coreSend(method, path, body, key, who string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		r.Header.Set(idempotencyKeyHeader, key)
	}
	if who != "" {
		r.Header.Set("X-Core-Requester", who)
	}
	rec := httptest.NewRecorder()
	hs.handler.ServeHTTP(rec, r)
	return rec
}

func coreCreatedJSON(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Not-Replayed", "1")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"n":1}`))
}

// A replay answers the kept response without running the handler again and
// carries its Content-Type and Cache-Control (D2, D6).
func TestCoreIdempotencyReplayRunsHandlerOnce(t *testing.T) {
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	first := hs.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "alice")
	if first.Code != http.StatusCreated || first.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("first: %d replayed=%q", first.Code, first.Header().Get(idempotencyReplayedHeader))
	}
	second := hs.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "alice")
	if got := hs.runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	if second.Code != http.StatusCreated || second.Body.String() != first.Body.String() {
		t.Fatalf("replay %d %q, want %d %q", second.Code, second.Body.String(), first.Code, first.Body.String())
	}
	if second.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("replay lacks Idempotency-Replayed: true")
	}
	if ct := second.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("replay Content-Type %q", ct)
	}
	if cc := second.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("replay Cache-Control %q", cc)
	}
	// Another requester with the same key is a different request; so is a
	// request without a key.
	hs.coreSend(http.MethodPost, "/w", `{"a":1}`, "k1", "bob")
	hs.coreSend(http.MethodPost, "/w", `{"a":1}`, "", "alice")
	if got := hs.runs.Load(); got != 3 {
		t.Fatalf("handler ran %d times, want 3 (other requester, no key)", got)
	}
}

// Of concurrent requests with one key exactly one runs; the others get 409
// while it runs, and a different request under the key is a conflict (D3,
// D4).
func TestCoreIdempotencyConcurrentSameKey(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	hs := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	firstDone := make(chan *httptest.ResponseRecorder)
	go func() { firstDone <- hs.coreSend(http.MethodPut, "/w", `{"v":1}`, "same", "alice") }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first request never reached the handler")
	}
	var wg sync.WaitGroup
	codes := make([]*httptest.ResponseRecorder, 20)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = hs.coreSend(http.MethodPut, "/w", `{"v":1}`, "same", "alice")
		}(i)
	}
	wg.Wait()
	for i, rec := range codes {
		if rec.Code != http.StatusConflict || coreErrorOf(rec) != idemInFlightMessage {
			t.Fatalf("concurrent request %d: %d %q, want 409 %q", i, rec.Code, coreErrorOf(rec), idemInFlightMessage)
		}
	}
	other := hs.coreSend(http.MethodPut, "/w", `{"v":2}`, "same", "alice")
	if other.Code != http.StatusConflict || coreErrorOf(other) != idemConflictMessage {
		t.Fatalf("different body while in flight: %d %q", other.Code, coreErrorOf(other))
	}
	close(release)
	if first := <-firstDone; first.Code != http.StatusOK {
		t.Fatalf("first request: %d", first.Code)
	}
	if replay := hs.coreSend(http.MethodPut, "/w", `{"v":1}`, "same", "alice"); replay.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatalf("after the first finished: %d, not a replay", replay.Code)
	}
	if got := hs.runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

// A key is bound to method, path (with query) and body (D4).
func TestCoreIdempotencyKeyBoundToMethodPathAndBody(t *testing.T) {
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	if rec := hs.coreSend(http.MethodPost, "/a", `{"x":1}`, "k", "alice"); rec.Code != http.StatusCreated {
		t.Fatalf("first: %d", rec.Code)
	}
	for _, c := range []struct{ name, method, path, body string }{
		{"method", http.MethodPut, "/a", `{"x":1}`},
		{"path", http.MethodPost, "/b", `{"x":1}`},
		{"query", http.MethodPost, "/a?create=1", `{"x":1}`},
		{"body", http.MethodPost, "/a", `{"x":2}`},
	} {
		rec := hs.coreSend(c.method, c.path, c.body, "k", "alice")
		if rec.Code != http.StatusConflict || coreErrorOf(rec) != idemConflictMessage {
			t.Fatalf("different %s: %d %q, want 409 %q", c.name, rec.Code, coreErrorOf(rec), idemConflictMessage)
		}
	}
	if got := hs.runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
	if rec := hs.coreSend(http.MethodPost, "/a", `{"x":1}`, "k", "alice"); rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("the original request is no longer replayed")
	}
}

// A non-2xx response is never kept: the retry runs again (D2).
func TestCoreIdempotencyNon2xxNotStored(t *testing.T) {
	statuses := []int{http.StatusInternalServerError, http.StatusBadRequest, http.StatusConflict, http.StatusOK}
	var n atomic.Int64
	hs := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, statuses[n.Add(1)-1], "outcome")
	})
	for i, want := range statuses {
		rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice")
		if rec.Code != want || rec.Header().Get(idempotencyReplayedHeader) != "" {
			t.Fatalf("attempt %d: %d replayed=%q, want %d fresh", i+1, rec.Code, rec.Header().Get(idempotencyReplayedHeader), want)
		}
	}
	if keys, done := coreCacheCounts(hs.cache); keys != 1 || done != 1 {
		t.Fatalf("cache holds %d keys (%d done), want only the 2xx", keys, done)
	}
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice"); rec.Code != http.StatusOK || rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatalf("after the 2xx: %d, not a replay", rec.Code)
	}
	if got := hs.runs.Load(); got != int64(len(statuses)) {
		t.Fatalf("handler ran %d times, want %d", got, len(statuses))
	}
}

// A marker route keeps only the fact that the key was used: the replay is a
// 409 without the one-time secret, and the cache never holds the body (D5).
func TestCoreIdempotencyMarkerKeepsNoSecret(t *testing.T) {
	const secret = "whsec_core_test_secret"
	hs := coreNewHarness(idemMarker, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusCreated, map[string]string{"secret": secret})
	})
	first := hs.coreSend(http.MethodPost, "/w", `{"name":"x"}`, "k", "alice")
	if first.Code != http.StatusCreated || !strings.Contains(first.Body.String(), secret) {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	hs.cache.mu.Lock()
	for _, e := range hs.cache.entries {
		if !e.marker || e.body != nil {
			hs.cache.mu.Unlock()
			t.Fatalf("marker entry holds a body: marker=%v body=%q", e.marker, e.body)
		}
	}
	hs.cache.mu.Unlock()
	again := hs.coreSend(http.MethodPost, "/w", `{"name":"x"}`, "k", "alice")
	if again.Code != http.StatusConflict || coreErrorOf(again) != idemMarkerMessage {
		t.Fatalf("replay: %d %q, want 409 %q", again.Code, coreErrorOf(again), idemMarkerMessage)
	}
	if strings.Contains(again.Body.String(), secret) || again.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("marker replay leaks the secret or claims a replay: %s", again.Body.String())
	}
	if got := hs.runs.Load(); got != 1 {
		t.Fatalf("handler ran %d times, want 1", got)
	}
}

// Routes with policy none (login, logout, reveal), reads and unknown routes
// ignore the key, even an invalid one: nothing is stored.
func TestCoreIdempotencyKeyIgnoredOutsideWrites(t *testing.T) {
	for _, policy := range []idemPolicy{idemNone, ""} {
		hs := coreNewHarness(policy, coreCreatedJSON)
		hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice")
		rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice")
		if rec.Header().Get(idempotencyReplayedHeader) != "" || hs.runs.Load() != 2 {
			t.Fatalf("policy %q: replayed=%q runs=%d", policy, rec.Header().Get(idempotencyReplayedHeader), hs.runs.Load())
		}
		if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "has space", "alice"); rec.Code != http.StatusCreated {
			t.Fatalf("policy %q: invalid key not ignored: %d", policy, rec.Code)
		}
		if keys, _ := coreCacheCounts(hs.cache); keys != 0 {
			t.Fatalf("policy %q stored %d keys", policy, keys)
		}
	}
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	hs.coreSend(http.MethodGet, "/w", "", "k", "alice")
	hs.coreSend(http.MethodGet, "/w", "", "k", "alice")
	if keys, _ := coreCacheCounts(hs.cache); keys != 0 || hs.runs.Load() != 2 {
		t.Fatalf("reads stored %d keys, ran %d times", keys, hs.runs.Load())
	}
	// No requester (the layer was reached without authentication): ignored.
	hs.coreSend(http.MethodPost, "/w", `{}`, "k", "")
	if keys, _ := coreCacheCounts(hs.cache); keys != 0 {
		t.Fatalf("a request without a requester stored %d keys", keys)
	}
}

// Idempotency-Key: exactly one value of 1-255 characters in 0x21-0x7E (D6).
func TestCoreIdempotencyKeyValidation(t *testing.T) {
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	for _, bad := range []string{" ", "has space", strings.Repeat("a", 256), "café", "tab\there"} {
		r := httptest.NewRequest(http.MethodPost, "/w", strings.NewReader(`{}`))
		r.Header[idempotencyKeyHeader] = []string{bad}
		r.Header.Set("X-Core-Requester", "alice")
		rec := httptest.NewRecorder()
		hs.handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("key %q: %d, want 400", bad, rec.Code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/w", strings.NewReader(`{}`))
	r.Header[idempotencyKeyHeader] = []string{"one", "two"}
	r.Header.Set("X-Core-Requester", "alice")
	rec := httptest.NewRecorder()
	hs.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("two key values: %d, want 400", rec.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/w", strings.NewReader(`{}`))
	r.Header[idempotencyKeyHeader] = []string{""}
	r.Header.Set("X-Core-Requester", "alice")
	rec = httptest.NewRecorder()
	hs.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty key: %d, want 400", rec.Code)
	}
	if hs.runs.Load() != 0 {
		t.Fatalf("handler ran %d times for invalid keys", hs.runs.Load())
	}
	for _, good := range []string{"!", "~", strings.Repeat("~", 255), "550e8400-e29b-41d4-a716-446655440000"} {
		if rec := hs.coreSend(http.MethodPost, "/w", `{}`, good, "alice"); rec.Code != http.StatusCreated {
			t.Fatalf("key %q: %d, want 201", good, rec.Code)
		}
	}
}

// A handler panic frees the key instead of leaving it "in progress".
func TestCoreIdempotencyPanicReleasesKey(t *testing.T) {
	var calls atomic.Int64
	hs := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			panic(http.ErrAbortHandler)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach the caller")
			}
		}()
		hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice")
	}()
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice"); rec.Code != http.StatusOK || rec.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("retry after a panic: %d %q", rec.Code, coreErrorOf(rec))
	}
}

// A response body over 256 KiB is not kept (the retry runs again), and the
// byte budget evicts the oldest bodies.
func TestCoreIdempotencyBodyLimits(t *testing.T) {
	size := 0
	hs := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", size)))
	})
	size = idempotencyMaxBodyBytes + 1
	hs.coreSend(http.MethodPost, "/w", `{}`, "big", "alice")
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "big", "alice"); rec.Header().Get(idempotencyReplayedHeader) != "" || hs.runs.Load() != 2 {
		t.Fatalf("an oversized response was kept: runs=%d", hs.runs.Load())
	}
	size = idempotencyMaxBodyBytes
	hs.coreSend(http.MethodPost, "/w", `{}`, "max", "alice")
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "max", "alice"); rec.Header().Get(idempotencyReplayedHeader) != "true" || rec.Body.Len() != size {
		t.Fatalf("a 256 KiB response was not replayed whole: %d bytes", rec.Body.Len())
	}

	budget := coreNewHarness(idemCache, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("y", 100)))
	})
	budget.cache.maxHeld = 300
	for i := 0; i < 4; i++ {
		budget.coreSend(http.MethodPost, "/w", `{}`, fmt.Sprintf("k%d", i), "alice")
	}
	budget.cache.mu.Lock()
	held, kept := budget.cache.heldBytes, budget.cache.all.Len()
	_, oldest := budget.cache.entries[idemKey{"alice", "k0"}]
	budget.cache.mu.Unlock()
	if held != 300 || kept != 3 || oldest {
		t.Fatalf("byte budget: held %d bytes in %d entries (oldest kept: %v), want 300 in 3 without k0", held, kept, oldest)
	}
}

// Entries live 24 hours (D6) on the cache clock.
func TestCoreIdempotencyTTL(t *testing.T) {
	hs := coreNewHarness(idemCache, coreCreatedJSON)
	hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice")
	hs.clock.advance(idempotencyTTL - time.Nanosecond)
	if rec := hs.coreSend(http.MethodPost, "/w", `{}`, "k", "alice"); rec.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Fatal("entry gone before its TTL")
	}
	hs.clock.advance(time.Nanosecond)
	if rec := hs.coreSend(http.MethodPost, "/w", `{"other":1}`, "k", "alice"); rec.Code != http.StatusCreated || rec.Header().Get(idempotencyReplayedHeader) != "" {
		t.Fatalf("expired key not reusable: %d %q", rec.Code, coreErrorOf(rec))
	}
	if hs.runs.Load() != 2 {
		t.Fatalf("handler ran %d times, want 2", hs.runs.Load())
	}
	// Expired entries are dropped while the cache is used, not by a
	// goroutine.
	hs.coreSend(http.MethodPost, "/w", `{}`, "a", "bob")
	hs.clock.advance(idempotencyTTL)
	hs.coreSend(http.MethodPost, "/w", `{}`, "b", "carol")
	if keys, done := coreCacheCounts(hs.cache); keys != 1 || done != 1 {
		t.Fatalf("after expiry the cache holds %d keys (%d done), want 1", keys, done)
	}
}

// The cache starts no goroutine (the old sweeper leaked one per handler).
func TestCoreIdempotencyCacheStartsNoGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()
	caches := make([]*idempotencyCache, 500)
	for i := range caches {
		caches[i] = newIdempotencyCache(nil)
	}
	if after := runtime.NumGoroutine(); after-before >= 100 {
		t.Fatalf("goroutines grew from %d to %d creating %d caches", before, after, len(caches))
	}
	c := newIdempotencyCache(nil)
	if c.ttl != 24*time.Hour || c.perRequester != 1000 || c.totalEntries != 10000 || c.maxBody != 256<<10 {
		t.Fatalf("limits ttl=%v perRequester=%d total=%d maxBody=%d, want the D6 values", c.ttl, c.perRequester, c.totalEntries, c.maxBody)
	}
}
