package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

const (
	sessionCookieName = "envmgr_session"
	csrfCookieName    = "envmgr_csrf"
)

type contextKey string

const (
	sessionContextKey contextKey = "session"
	tokenContextKey   contextKey = "token"
)

// validateSession extracts the session cookie, validates it via SessionManager,
// and returns the session. Returns an error when the cookie is missing or the
// session is expired/not found.
func validateSession(r *http.Request, sessMgr *admin.SessionManager) (*admin.Session, error) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil, admin.ErrSessionNotFound
	}
	return sessMgr.Validate(c.Value)
}

// setSessionContext stores the validated session in the request context.
func setSessionContext(r *http.Request, sess *admin.Session) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionContextKey, sess))
}

// getSession retrieves the validated session from the request context.
// Panics if called outside the session middleware (programming error).
func getSession(r *http.Request) *admin.Session {
	if s := r.Context().Value(sessionContextKey); s != nil {
		return s.(*admin.Session)
	}
	// Token path (withAuth): no session exists. Handlers shared by both auth
	// paths (the TOTP re-check in the hosts apply/unapply handlers) get an
	// empty session instead of panicking; the route-scope table keeps token
	// requests away from the session-only routes (login, logout, reveal).
	return &admin.Session{}
}

// setTokenContext stores the authenticated API token record in the request
// context (withAuth only).
func setTokenContext(r *http.Request, rec admin.TokenRecord) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), tokenContextKey, rec))
}

// getToken returns the authenticated token record, or nil when the request
// came through the session path.
func getToken(r *http.Request) *admin.TokenRecord {
	t, _ := r.Context().Value(tokenContextKey).(admin.TokenRecord)
	if t.Name == "" {
		return nil
	}
	return &t
}

// --- withAuth: bearer-token auth in front of the session+CSRF middleware ---

// withAuth wraps the /api/v1 mux. A request carrying "Authorization: Bearer
// envmgr_..." is authenticated by token hash+expiry (admin.Authenticate) and
// scope-checked against the routeScopes table in handler.go, then served
// directly off the bare API mux: bearer requests skip session and CSRF
// because the credential is not ambient (a browser never attaches an
// Authorization header on its own). Requests without a bearer token fall
// through to the session+CSRF handler unchanged.
func withAuth(apiMux, sessionHandler http.Handler, idem *idempotencyCache, parentDir string, log *log.Logger) http.Handler {
	_ = log
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer "+admin.TokenPrefix) {
			sessionHandler.ServeHTTP(w, r)
			return
		}
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		rec, err := admin.Authenticate(parentDir, tok)
		if err != nil {
			// 401 for both invalid and expired: the body must not say which.
			writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		scope, ok := routeScopeFor(r.Method, r.URL.Path)
		if !ok || !rec.HasScope(scope) {
			writeJSONError(w, http.StatusForbidden, "token lacks the required scope")
			return
		}
		req := setTokenContext(r, rec)
		requester := func(rq *http.Request) string { return "token:" + rec.Name }
		idem.serve(w, req, requester, apiMux)
	})
}

// --- Idempotency-Key middleware (phase D3) ---

const (
	idempotencyTTL   = 24 * time.Hour
	idempotencyCap   = 1000 // per requester, oldest evicted
	idempotencySweep = time.Hour
)

// Idempotency-Replayed marks a replayed response.
const idempotencyReplayedHeader = "Idempotency-Replayed"

// idemEntry caches one write response for replay.
type idemEntry struct {
	key       string
	bodyHash  string
	status    int
	body      []byte
	createdAt time.Time
}

// idempotencyCache stores replay responses in memory, keyed
// requester+Idempotency-Key. Restart clears it (benign: the worst case is a
// fresh application, the pre-feature behavior). A background sweeper evicts
// entries past the TTL, mirroring SessionManager.StartCleanup.
type idempotencyCache struct {
	mu      sync.Mutex
	entries map[string][]idemEntry // per requester, append-ordered
	now     func() time.Time
	stop    chan struct{} // closes to end the sweeper
}

func newIdempotencyCache() *idempotencyCache {
	c := &idempotencyCache{entries: map[string][]idemEntry{}, now: time.Now, stop: make(chan struct{})}
	go c.sweep()
	return c
}

// Stop ends the sweeper (used by tests; the server cache lives for the
// process).
func (c *idempotencyCache) Stop() {
	if c.stop != nil {
		close(c.stop)
	}
}

func (c *idempotencyCache) sweep() {
	t := time.NewTicker(idempotencySweep)
	defer t.Stop()
	stop := c.stop
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			c.prune()
		}
	}
}

// prune drops expired entries.
func (c *idempotencyCache) prune() {
	c.mu.Lock()
	defer c.mu.Unlock()
	cut := c.now().Add(-idempotencyTTL)
	for k, list := range c.entries {
		out := list[:0]
		for _, e := range list {
			if e.createdAt.After(cut) {
				out = append(out, e)
			}
		}
		if len(out) == 0 {
			delete(c.entries, k)
		} else {
			c.entries[k] = out
		}
	}
}

// lookupResult classifies a cache lookup.
type lookupResult int

const (
	lookupMiss lookupResult = iota
	lookupReplay
	lookupConflict
)

// lookup finds the entry for requester+key. Same key + same body hash is a
// replay; same key + different body hash is a conflict.
func (c *idempotencyCache) lookup(requester, key, bodyHash string) (idemEntry, lookupResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cut := c.now().Add(-idempotencyTTL)
	list := c.entries[requester]
	out := list[:0]
	var hit idemEntry
	res := lookupMiss
	for _, e := range list {
		if !e.createdAt.After(cut) {
			continue // expired, dropped
		}
		out = append(out, e)
		if e.key == key && res == lookupMiss {
			if e.bodyHash == bodyHash {
				hit, res = e, lookupReplay
			} else {
				hit, res = idemEntry{}, lookupConflict
			}
		}
	}
	c.entries[requester] = out
	return hit, res
}

// store records a response; past idempotencyCap entries per requester, the
// oldest is evicted.
func (c *idempotencyCache) store(requester, key, bodyHash string, status int, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := append(c.entries[requester], idemEntry{
		key: key, bodyHash: bodyHash, status: status,
		body: append([]byte(nil), body...), createdAt: c.now(),
	})
	if len(list) > idempotencyCap {
		list = list[len(list)-idempotencyCap:]
	}
	c.entries[requester] = list
}

// respRecorder captures the response so it can be stored for replay while
// still being written through to the client.
type respRecorder struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (r *respRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *respRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}

// serve applies Idempotency-Key semantics around next for state-changing
// requests. Same key+body replays the stored response verbatim (status+body,
// header Idempotency-Replayed: true) without invoking the handler; same key
// with a different body is a 409; no header applies normally.
func (c *idempotencyCache) serve(w http.ResponseWriter, r *http.Request, requester func(*http.Request) string, next http.Handler) {
	key := r.Header.Get("Idempotency-Key")
	if !isStateChanging(r.Method) || key == "" || c == nil {
		next.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "could not read request body")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	sum := sha256.Sum256(body)
	bodyHash := hex.EncodeToString(sum[:])
	req := requester(r)
	if e, res := c.lookup(req, key, bodyHash); res == lookupConflict {
		writeJSONError(w, http.StatusConflict, "idempotency key reused with a different request")
		return
	} else if res == lookupReplay {
		w.Header().Set(idempotencyReplayedHeader, "true")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.status)
		_, _ = w.Write(e.body)
		return
	}
	rec := &respRecorder{ResponseWriter: w}
	next.ServeHTTP(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	c.store(req, key, bodyHash, status, rec.buf.Bytes())
}

// handler wraps next with idempotency semantics, identifying the requester
// via requester(r). Used on the session path (the token path calls serve
// directly inside withAuth).
func (c *idempotencyCache) handler(requester func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.serve(w, r, requester, next)
	})
}

// sessionRequester names the session caller for the idempotency cache. The
// session context is set inside withSessionAndCSRF (which this wraps), so it
// falls back to the raw session cookie value as the identity.
func sessionRequester() func(*http.Request) string {
	return func(r *http.Request) string {
		if s := r.Context().Value(sessionContextKey); s != nil {
			if sess, ok := s.(*admin.Session); ok {
				return "session:" + sess.ID
			}
		}
		if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
			return "session:" + c.Value
		}
		return "session:" + r.RemoteAddr
	}
}

// setSessionCookie sets the HttpOnly Secure SameSite=Strict session cookie.
func setSessionCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// setCSRFCookie sets the non-HttpOnly Secure SameSite=Strict CSRF cookie so
// JavaScript can read it for header submission.
func setCSRFCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// clearSessionCookies removes both session and CSRF cookies on logout or error.
func clearSessionCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}
