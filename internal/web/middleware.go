package web

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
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
	// idemSignalContextKey holds the *idemSignal of a request the
	// idempotency layer runs with a reserved key (idemDoNotKeep).
	idemSignalContextKey contextKey = "idempotency-signal"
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

// getSession retrieves the validated session from the request context. It
// never panics: outside the session path (a token request) it returns an
// empty session, whose empty ID matches no real session, so a TOTP claim or a
// limiter keyed by it fails closed. The route table keeps tokens away from
// the session-only routes anyway.
func getSession(r *http.Request) *admin.Session {
	if s, ok := r.Context().Value(sessionContextKey).(*admin.Session); ok && s != nil {
		return s
	}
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

// --- body cap (D6) ---

const (
	maxAPIBodyBytes   = 1 << 20  // every /api/v1 request
	maxLoginBodyBytes = 16 << 10 // POST /api/v1/login: a password and a code
)

const bodyTooLargeMessage = "request body too large"

// limitAPIBody caps every /api/v1 request body before anything reads it. A
// declared Content-Length over the cap is refused at once, before
// authentication (it costs nothing and reveals nothing); a body that only
// turns out too long while it is read fails its reader with
// *http.MaxBytesError, which decodeJSON and the idempotency layer answer with
// the same 413.
func limitAPIBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxAPIBodyBytes)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/login" {
			limit = maxLoginBodyBytes
		}
		if r.ContentLength > limit {
			writeJSONError(w, http.StatusRequestEntityTooLarge, bodyTooLargeMessage)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// isBodyTooLarge reports whether err came from a body over the cap.
func isBodyTooLarge(err error) bool {
	var tooBig *http.MaxBytesError
	return errors.As(err, &tooBig)
}

// --- withAuth: authentication in front of the idempotency layer (D1) ---

const (
	notForTokensMessage = "not available to API tokens"
	scopeMissingMessage = "token lacks the required scope"
)

// withAuth authenticates every /api/v1 request before the Idempotency-Key
// layer and the route run (D1), so an unauthenticated request never reads or
// writes the idempotency cache.
//
// A request whose Authorization header uses the Bearer scheme takes the token
// path: the bearer guard verifies the token (limiting failures per IP, D7),
// the route rule found through the API mux's own match must admit tokens
// (deny by default) and the token must hold its scope; then the idempotency
// layer runs with the token as requester. Token requests skip session and
// CSRF because the header is never ambient: a browser does not attach it on
// its own. Every other request takes the session path: withSessionAndCSRF,
// then the idempotency layer with the validated session as requester.
//
// adminID, when set, returns the current admin id (phase G, G4), read from
// the creds file on every request: a token or a session whose admin id
// differs from it, or any of them while there is no current id (the error),
// is refused before scopes, idempotency and the route (fail closed), so a new
// admin never revives an earlier admin's tokens or sessions. A mismatched
// token is refused like a revoked one (401, not counted as a guess); a
// mismatched session is destroyed and answered 401. nil means no check.
func withAuth(api *http.ServeMux, sessMgr *admin.SessionManager, idem *idempotencyCache, guard *bearerGuard, adminID func() (string, error)) http.Handler {
	sessionPath := withSessionAndCSRF(sessionAdminCheck(idem.layer(sessionRequester, api), sessMgr, adminID, guard.log), sessMgr)
	tokenPath := idem.layer(tokenRequester, api)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented, isBearer := bearerCredential(r)
		if !isBearer {
			sessionPath.ServeHTTP(w, r)
			return
		}
		rec, ok := guard.authenticate(w, r, presented)
		if !ok {
			return
		}
		if !sameAdmin(adminID, rec.AdminID) {
			guard.log.Printf("web: token from %s belongs to another admin, or no admin is current (token prefix %q)", clientIP(r), tokenLogPrefix(presented))
			writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		rule, found := routeRuleFor(api, r)
		if !found || rule.scope == scopeNever {
			writeJSONError(w, http.StatusForbidden, notForTokensMessage)
			return
		}
		if !rec.HasScope(rule.scope) {
			writeJSONError(w, http.StatusForbidden, scopeMissingMessage)
			return
		}
		tokenPath.ServeHTTP(w, setTokenContext(r, rec))
	})
}

// sameAdmin reports whether id is the current admin id. A nil adminID means
// no check (true); no current id, or an empty id, never matches.
func sameAdmin(adminID func() (string, error), id string) bool {
	if adminID == nil {
		return true
	}
	cur, err := adminID()
	return err == nil && cur != "" && id == cur
}

// sessionAdminCheck runs inside withSessionAndCSRF, after the session was
// validated and before the idempotency layer: a session made under another
// admin id (or any session while no admin id is current) is destroyed and
// answered 401 "unauthenticated" with its cookies cleared. The login, which
// has no session yet, passes.
func sessionAdminCheck(next http.Handler, sessMgr *admin.SessionManager, adminID func() (string, error), logger *log.Logger) http.Handler {
	if adminID == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := r.Context().Value(sessionContextKey).(*admin.Session)
		if ok && sess != nil && !sameAdmin(adminID, sess.AdminID) {
			sessMgr.Destroy(sess.ID)
			logger.Printf("web: a panel session from %s belongs to another admin, or no admin is current; it was ended", clientIP(r))
			clearSessionCookies(w)
			writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bearerCredential returns the credential of an "Authorization: Bearer"
// header; the scheme name is case-insensitive (RFC 9110). Any Bearer header
// takes the token path, also one that holds no envmgr token: a wrong token is
// a failed attempt that counts against the client, never a silent fall back
// to the session cookie.
func bearerCredential(r *http.Request) (string, bool) {
	const scheme = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) < len(scheme) || !strings.EqualFold(auth[:len(scheme)], scheme) {
		return "", false
	}
	return strings.TrimSpace(auth[len(scheme):]), true
}

// --- failed bearer authentication (D7) ---

const (
	bearerMaxFailures = 10
	bearerFailWindow  = 5 * time.Minute
	bearerLockout     = 5 * time.Minute
	// tokenLogPrefixLen is how much of a presented token a log line may
	// show: the same 12 characters a token listing shows.
	tokenLogPrefixLen = 12
)

const bearerLockedMessage = "too many failed token attempts, try again later"

// bearerGuard verifies presented API tokens and locks a client IP out for
// bearerLockout after bearerMaxFailures failures within bearerFailWindow, so
// tokens cannot be guessed at full speed and a flood of bad tokens cannot
// keep the hub busy with bcrypt comparisons.
type bearerGuard struct {
	parentDir string
	limiter   *admin.WindowLimiter
	log       *log.Logger
	// check is admin.Authenticate; tests replace it to reach an outcome they
	// cannot time, such as a token revoked during its own check.
	check func(parentDir, presented string) (admin.TokenRecord, error)
}

func newBearerGuard(parentDir string, logger *log.Logger) *bearerGuard {
	return &bearerGuard{
		parentDir: parentDir,
		limiter:   admin.NewWindowLimiter(bearerMaxFailures, bearerFailWindow, bearerLockout),
		log:       logger,
		check:     admin.Authenticate,
	}
}

// authenticate resolves a presented token to its record. On a refusal it
// writes the response itself and reports false: 429 with Retry-After while
// the client IP is locked (checked first, so a locked client costs no bcrypt
// work), 401 for an unknown, malformed or expired token (counted against the
// IP; the body does not say which), 401 for a token found gone from the
// store while this request was checked, because it was revoked or because
// it expired meanwhile and another write dropped it (admin.ErrTokenRevoked;
// not counted: it was valid a moment before, so it is no guess), 500 when
// the token store cannot be read (not counted: the client did nothing
// wrong).
func (g *bearerGuard) authenticate(w http.ResponseWriter, r *http.Request, presented string) (admin.TokenRecord, bool) {
	ip := clientIP(r)
	if wait := g.limiter.Check(ip); wait > 0 {
		setRetryAfter(w, wait)
		writeJSONError(w, http.StatusTooManyRequests, bearerLockedMessage)
		return admin.TokenRecord{}, false
	}
	rec, err := g.check(g.parentDir, presented)
	switch {
	case err == nil:
		return rec, true
	case errors.Is(err, admin.ErrTokenRevoked): // before ErrTokenInvalid, which it wraps
		g.log.Printf("web: token from %s was revoked, or expired and was dropped, while its request was checked (token prefix %q)", ip, tokenLogPrefix(presented))
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
	case errors.Is(err, admin.ErrTokenInvalid), errors.Is(err, admin.ErrTokenExpired):
		g.fail(ip, presented)
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
	default:
		g.log.Printf("web: token check from %s could not read the token store: %v", ip, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
	}
	return admin.TokenRecord{}, false
}

// fail counts one failed attempt from ip and logs it with the IP and at most
// the first 12 characters of the presented token, never more.
func (g *bearerGuard) fail(ip, presented string) {
	locked := g.limiter.Fail(ip)
	g.log.Printf("web: token authentication failed from %s (token prefix %q)", ip, tokenLogPrefix(presented))
	if locked {
		g.log.Printf("web: token authentication from %s locked for %s after %d failures", ip, bearerLockout, bearerMaxFailures)
	}
}

// tokenLogPrefix is the part of a presented token a log line may show.
func tokenLogPrefix(presented string) string {
	if len(presented) > tokenLogPrefixLen {
		return presented[:tokenLogPrefixLen]
	}
	return presented
}

// setRetryAfter sets Retry-After in whole seconds, rounded up, so a client
// that waits exactly that long is let in.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) {
	secs := int64((wait + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
}

// --- requester identities for the idempotency cache (D6) ---

// sessionRequester names a session-path caller by its validated session id,
// set by withSessionAndCSRF in front of the layer. Without one (the login
// bypass) it returns "" and the layer stays out of the way: the raw cookie or
// the peer address are never used, so nobody can reach another caller's
// cache entries by sending a guessed cookie.
func sessionRequester(r *http.Request) string {
	s, ok := r.Context().Value(sessionContextKey).(*admin.Session)
	if !ok || s == nil || s.ID == "" {
		return ""
	}
	return "session:" + s.ID
}

// tokenRequester names a token-path caller by token name and creation time,
// so a token revoked and created again under the same name is a new
// requester and never sees the old token's cached responses.
func tokenRequester(r *http.Request) string {
	t := getToken(r)
	if t == nil {
		return ""
	}
	return "token:" + t.Name + "@" + t.CreatedAt.UTC().Format(time.RFC3339Nano)
}

// --- cookies ---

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

// --- Idempotency-Key layer (D1-D6) ---

const (
	idempotencyKeyHeader      = "Idempotency-Key"
	idempotencyReplayedHeader = "Idempotency-Replayed"
	idempotencyKeyMaxLen      = 255
)

// Limits of the cache (D6), plus a total byte budget: 10000 entries of up to
// 256 KiB each would be 2.5 GiB, so the oldest responses also go once the
// kept bodies pass 64 MiB.
const (
	idempotencyTTL          = 24 * time.Hour
	idempotencyPerRequester = 1000
	idempotencyTotalEntries = 10000
	idempotencyMaxBodyBytes = 256 << 10
	idempotencyMaxHeldBytes = 64 << 20
)

const (
	idemInvalidKeyMessage = "invalid Idempotency-Key header: 1 to 255 visible ASCII characters"
	idemConflictMessage   = "idempotency key reused with a different request"
	idemInFlightMessage   = "a request with this idempotency key is still in progress"
	idemMarkerMessage     = "idempotency key already used; the response held a one-time secret and is not kept"
)

// idemKey is one requester's use of one Idempotency-Key value.
type idemKey struct{ requester, key string }

// idemEntry is a reserved key: in flight until the first request finishes,
// then a kept 2xx response (or, for idemMarker routes, only the fact that
// the key was used).
type idemEntry struct {
	id           idemKey
	fingerprint  [sha256.Size]byte
	done         bool
	marker       bool
	status       int
	contentType  string
	cacheControl string
	body         []byte
	storedAt     time.Time
	inAll        *list.Element // in idempotencyCache.all (done entries only)
	inRequester  *list.Element // in idempotencyCache.byRequester[id.requester]
}

// idempotencyCache keeps the responses of state-changing requests sent with
// an Idempotency-Key, in memory only (a restart clears it; the worst case is
// that a retry runs again, the behavior without a key). It starts no
// goroutine: expired entries are dropped while it is used, so nothing
// outlives the handler.
type idempotencyCache struct {
	mu          sync.Mutex
	entries     map[idemKey]*idemEntry
	all         *list.List            // done entries, oldest first
	byRequester map[string]*list.List // done entries per requester, oldest first
	heldBytes   int                   // body bytes of the done entries
	policy      func(*http.Request) idemPolicy
	now         func() time.Time

	ttl          time.Duration
	perRequester int
	totalEntries int
	maxBody      int
	maxHeld      int
}

// newIdempotencyCache returns a cache with the D6 limits; policy names the
// idempotency policy of the route a request goes to.
func newIdempotencyCache(policy func(*http.Request) idemPolicy) *idempotencyCache {
	return &idempotencyCache{
		entries:      map[idemKey]*idemEntry{},
		all:          list.New(),
		byRequester:  map[string]*list.List{},
		policy:       policy,
		now:          time.Now,
		ttl:          idempotencyTTL,
		perRequester: idempotencyPerRequester,
		totalEntries: idempotencyTotalEntries,
		maxBody:      idempotencyMaxBodyBytes,
		maxHeld:      idempotencyMaxHeldBytes,
	}
}

// layer applies Idempotency-Key semantics in front of next. It sits behind
// authentication, and requester names the authenticated caller ("" means
// none: the key is then ignored). Only state-changing requests to a route
// with the idemCache or idemMarker policy are affected; a request without
// the header runs normally.
func (c *idempotencyCache) layer(requester func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		policy := c.policyFor(r)
		if policy != idemCache && policy != idemMarker {
			next.ServeHTTP(w, r)
			return
		}
		key, present, valid := idempotencyKeyOf(r)
		if !present {
			next.ServeHTTP(w, r)
			return
		}
		if !valid {
			writeJSONError(w, http.StatusBadRequest, idemInvalidKeyMessage)
			return
		}
		who := requester(r)
		if who == "" {
			next.ServeHTTP(w, r)
			return
		}
		body, ok := readRequestBody(w, r)
		if !ok {
			return
		}
		c.serveKeyed(w, r, next, policy, idemKey{requester: who, key: key}, requestFingerprint(r, body))
	})
}

func (c *idempotencyCache) policyFor(r *http.Request) idemPolicy {
	if !isStateChanging(r.Method) || c.policy == nil {
		return ""
	}
	return c.policy(r)
}

// idempotencyKeyOf returns the Idempotency-Key header (D6): exactly one value
// of 1 to 255 characters in 0x21-0x7E.
func idempotencyKeyOf(r *http.Request) (key string, present, valid bool) {
	values := r.Header.Values(idempotencyKeyHeader)
	if len(values) == 0 {
		return "", false, false
	}
	if len(values) > 1 {
		return "", true, false
	}
	k := values[0]
	if len(k) < 1 || len(k) > idempotencyKeyMaxLen {
		return "", true, false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return "", true, false
		}
	}
	return k, true, true
}

// readRequestBody reads the whole (capped) body so it can be fingerprinted,
// and puts it back for the handler. A body over the cap is a 413.
func readRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		if isBodyTooLarge(err) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, bodyTooLargeMessage)
		} else {
			writeJSONError(w, http.StatusBadRequest, "could not read request body")
		}
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, true
}

// requestFingerprint is the request a key is bound to (D4): method, path
// (with the query, which can change what a write does) and the body's
// SHA-256.
func requestFingerprint(r *http.Request, body []byte) [sha256.Size]byte {
	bodySum := sha256.Sum256(body)
	target := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	h := sha256.New()
	h.Write([]byte(r.Method))
	h.Write([]byte{0})
	h.Write([]byte(target))
	h.Write([]byte{0})
	h.Write(bodySum[:])
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

// reserveOutcome is what reserve found for a key.
type reserveOutcome int

const (
	reserveRun      reserveOutcome = iota // unused key, now reserved: run the request
	reserveReplay                         // a kept response for the same request
	reserveMarker                         // used for a one-time secret: refuse
	reserveInFlight                       // the first request still runs
	reserveConflict                       // the key was used for another request
)

func (c *idempotencyCache) serveKeyed(w http.ResponseWriter, r *http.Request, next http.Handler, policy idemPolicy, id idemKey, fp [sha256.Size]byte) {
	kept, outcome := c.reserve(id, fp)
	switch outcome {
	case reserveConflict:
		writeJSONError(w, http.StatusConflict, idemConflictMessage)
	case reserveInFlight:
		writeJSONError(w, http.StatusConflict, idemInFlightMessage)
	case reserveMarker:
		writeJSONError(w, http.StatusConflict, idemMarkerMessage)
	case reserveReplay:
		writeReplay(w, kept)
	default:
		c.run(w, r, next, policy, id)
	}
}

// reserve looks the key up and, when it is unused, reserves it under the
// same lock, so of two concurrent requests with one key exactly one runs
// (D3). A different request under a used key is a conflict even while the
// first still runs (D4).
func (c *idempotencyCache) reserve(id idemKey, fp [sha256.Size]byte) (idemEntry, reserveOutcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.expireLocked(now)
	if e := c.entries[id]; e != nil {
		if e.done && c.expired(e, now) {
			c.removeLocked(e)
		} else {
			return e.outcome(fp)
		}
	}
	c.entries[id] = &idemEntry{id: id, fingerprint: fp}
	return idemEntry{}, reserveRun
}

// outcome classifies a request against an existing entry. A replay gets a
// copy of the kept response fields; the body slice is never written again
// once kept, so sharing it is safe.
func (e *idemEntry) outcome(fp [sha256.Size]byte) (idemEntry, reserveOutcome) {
	switch {
	case e.fingerprint != fp:
		return idemEntry{}, reserveConflict
	case !e.done:
		return idemEntry{}, reserveInFlight
	case e.marker:
		return idemEntry{}, reserveMarker
	}
	return idemEntry{status: e.status, contentType: e.contentType, cacheControl: e.cacheControl, body: e.body}, reserveReplay
}

// idemSignal is what a handler tells the idempotency layer about the
// response it writes; the layer reads it once the handler has returned.
type idemSignal struct {
	noKeep bool // set by idemDoNotKeep
}

// idemDoNotKeep tells the idempotency layer not to keep the 2xx response the
// handler writes for r, so a retry with the same Idempotency-Key runs the
// request again instead of replaying it. It is for a 2xx answer that reports
// in its body that nothing was done, such as a fan-out where no machine took
// the change. It must be called before the handler returns; for a request
// the layer does not run with a key it does nothing.
func idemDoNotKeep(r *http.Request) {
	if s, ok := r.Context().Value(idemSignalContextKey).(*idemSignal); ok {
		s.noKeep = true
	}
}

// run serves the request that holds the reservation and records its outcome.
// If the handler panics, the reservation is freed and the panic goes on, so
// the key does not stay "in progress" forever.
func (c *idempotencyCache) run(w http.ResponseWriter, r *http.Request, next http.Handler, policy idemPolicy, id idemKey) {
	cw := &captureWriter{ResponseWriter: w, keepBody: policy == idemCache, limit: c.maxBody}
	sig := &idemSignal{}
	finished := false
	defer func() {
		if !finished {
			c.release(id)
		}
	}()
	next.ServeHTTP(cw, r.WithContext(context.WithValue(r.Context(), idemSignalContextKey, sig)))
	c.finish(id, policy, cw, sig.noKeep)
	finished = true
}

// finish keeps a 2xx response (D2): whole for idemCache, as a marker for
// idemMarker, whose body held a one-time secret (D5). Anything else frees the
// key so a retry runs again: a non-2xx response, a body too big to keep
// (D6), or a 2xx response its handler marked with idemDoNotKeep (noKeep).
func (c *idempotencyCache) finish(id idemKey, policy idemPolicy, cw *captureWriter, noKeep bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	if e == nil || e.done {
		return
	}
	status := cw.finalStatus()
	if noKeep || status < 200 || status > 299 || (policy == idemCache && cw.overflow) {
		delete(c.entries, id)
		return
	}
	e.done, e.status, e.storedAt = true, status, c.now()
	if policy == idemMarker {
		e.marker = true
	} else {
		e.contentType, e.cacheControl = cw.headerSnapshot()
		e.body = append([]byte(nil), cw.buf.Bytes()...)
	}
	c.addDoneLocked(e)
}

// release frees a reservation whose request did not finish.
func (c *idempotencyCache) release(id idemKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[id]; e != nil && !e.done {
		delete(c.entries, id)
	}
}

// addDoneLocked files a finished entry and evicts the oldest ones past the
// per-requester cap, the total cap or the byte budget.
func (c *idempotencyCache) addDoneLocked(e *idemEntry) {
	e.inAll = c.all.PushBack(e)
	mine := c.byRequester[e.id.requester]
	if mine == nil {
		mine = list.New()
		c.byRequester[e.id.requester] = mine
	}
	e.inRequester = mine.PushBack(e)
	c.heldBytes += len(e.body)
	for mine.Len() > c.perRequester {
		c.removeLocked(mine.Front().Value.(*idemEntry))
	}
	for c.all.Len() > 0 && (c.all.Len() > c.totalEntries || c.heldBytes > c.maxHeld) {
		c.removeLocked(c.all.Front().Value.(*idemEntry))
	}
}

// expireLocked drops expired entries from the oldest end.
func (c *idempotencyCache) expireLocked(now time.Time) {
	for front := c.all.Front(); front != nil; front = c.all.Front() {
		e := front.Value.(*idemEntry)
		if !c.expired(e, now) {
			return
		}
		c.removeLocked(e)
	}
}

func (c *idempotencyCache) expired(e *idemEntry, now time.Time) bool {
	return !now.Before(e.storedAt.Add(c.ttl))
}

// removeLocked forgets a finished entry.
func (c *idempotencyCache) removeLocked(e *idemEntry) {
	c.all.Remove(e.inAll)
	if mine := c.byRequester[e.id.requester]; mine != nil {
		mine.Remove(e.inRequester)
		if mine.Len() == 0 {
			delete(c.byRequester, e.id.requester)
		}
	}
	c.heldBytes -= len(e.body)
	delete(c.entries, e.id)
}

// writeReplay answers with a kept response: its status, body, Content-Type
// and Cache-Control (a no-store answer stays no-store), marked
// Idempotency-Replayed.
func writeReplay(w http.ResponseWriter, kept idemEntry) {
	h := w.Header()
	if kept.contentType != "" {
		h.Set("Content-Type", kept.contentType)
	}
	if kept.cacheControl != "" {
		h.Set("Cache-Control", kept.cacheControl)
	}
	h.Set(idempotencyReplayedHeader, "true")
	w.WriteHeader(kept.status)
	if len(kept.body) > 0 {
		_, _ = w.Write(kept.body)
	}
}

// captureWriter passes a response through to the client and keeps what a
// replay needs: the final status, the Content-Type and Cache-Control at the
// moment the header was written and, when keepBody is set, the body up to
// limit bytes (overflow records that it was longer).
type captureWriter struct {
	http.ResponseWriter
	keepBody     bool
	limit        int
	status       int
	contentType  string
	cacheControl string
	buf          bytes.Buffer
	overflow     bool
}

func (cw *captureWriter) WriteHeader(code int) {
	if cw.status == 0 && code >= 200 {
		cw.status = code
		cw.contentType = cw.Header().Get("Content-Type")
		cw.cacheControl = cw.Header().Get("Cache-Control")
	}
	cw.ResponseWriter.WriteHeader(code)
}

func (cw *captureWriter) Write(b []byte) (int, error) {
	if cw.status == 0 {
		cw.WriteHeader(http.StatusOK)
	}
	if cw.keepBody && !cw.overflow {
		if cw.buf.Len()+len(b) > cw.limit {
			cw.overflow = true
			cw.buf = bytes.Buffer{}
		} else {
			cw.buf.Write(b)
		}
	}
	return cw.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (cw *captureWriter) Unwrap() http.ResponseWriter { return cw.ResponseWriter }

// finalStatus is the status the client got: 200 when the handler wrote
// nothing.
func (cw *captureWriter) finalStatus() int {
	if cw.status == 0 {
		return http.StatusOK
	}
	return cw.status
}

// headerSnapshot returns the Content-Type and Cache-Control the client got.
func (cw *captureWriter) headerSnapshot() (contentType, cacheControl string) {
	if cw.status == 0 {
		return cw.Header().Get("Content-Type"), cw.Header().Get("Cache-Control")
	}
	return cw.contentType, cw.cacheControl
}
