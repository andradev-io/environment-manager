package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// unknownLoginUser is the user field of admin.login_failed when the typed
// username did not match the stored one (or was missing). It breaks the
// username rule, so it can never be a real account; the typed text itself is
// never recorded anywhere (people type passwords into username fields).
const unknownLoginUser = "(unknown)"

// loginSlotsBusyText is the answer when no credential-check slot frees up in
// time (decision G1-9).
const loginSlotsBusyText = "too many login attempts in progress; try again shortly"

// loginSlotWait bounds the wait for a credential-check slot; a variable so
// tests can shorten it.
var loginSlotWait = 2 * time.Second

// Credential checks of the login; seams so tests can count the argon2id
// verifications and the recovery-code scans, or hold requests inside the
// check. Production code never changes them.
var (
	loginVerifyPassword  = admin.VerifyPassword
	loginScanRecovery    = admin.ScanRecoveryCodes
	loginConsumeRecovery = admin.ConsumeRecoveryCode
)

type loginRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	TOTPCode     string `json:"totpCode,omitempty"`
	RecoveryCode string `json:"recoveryCode,omitempty"`
}

type loginResponse struct {
	CSRFToken string `json:"csrfToken"`
	Username  string `json:"username"`
}

// login answers POST /api/v1/login (phase G: username, password and a TOTP
// code or a recovery code). Every wrong part (a wrong, empty or missing
// username, a wrong password, a wrong or replayed TOTP code, a wrong
// recovery code) answers exactly the same 401 and counts once against the IP
// and once against the one admin account. The argon2id verification runs for
// every complete request, and a request with a recovery code that fails
// before the second factor scans every stored hash, so the time does not
// tell which part was wrong.
func (h *apiHandlers) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !h.loginAllowed(w, ip) {
		return
	}
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		// A malformed request never evaluated credentials: do not count it
		// against the limiters (that would turn bad requests into a free
		// admin-account lockout denial of service).
		return
	}
	if req.TOTPCode != "" && req.RecoveryCode != "" {
		writeJSONError(w, http.StatusBadRequest, "provide either totpCode or recoveryCode, not both")
		return
	}
	release, ok := h.takeLoginSlot(w)
	if !ok {
		return
	}
	defer release()
	// The wait for a slot can outlast the checks above: failures that landed
	// meanwhile may have locked the IP or the account. Checked again here, a
	// queued request never evaluates credentials past a lock (the same 429,
	// not counted, no event; the deferred release frees the slot).
	if !h.checkLoginLocks(w, ip, false) {
		return
	}
	creds, err := h.credsLoader()
	if err != nil {
		h.log.Printf("login: could not load admin creds: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	userOK := sameUsername(req.Username, creds.Username)
	// Always run, also for a wrong or empty username or password, so the
	// argon2id cost does not tell a wrong username from a wrong password.
	pwOK, err := loginVerifyPassword(creds.PasswordHash, req.Password)
	pwOK = pwOK && err == nil
	failUser := unknownLoginUser
	if userOK {
		failUser = creds.Username
	}
	if req.Username == "" || req.Password == "" || (req.TOTPCode == "" && req.RecoveryCode == "") || !userOK || !pwOK {
		if req.RecoveryCode != "" {
			// The same bcrypt work as a request whose username and password
			// were right (decision G1-8).
			loginScanRecovery(creds, req.RecoveryCode)
		}
		h.failLogin(w, ip, failUser)
		return
	}
	step, ok := h.checkSecondFactor(w, ip, creds, req)
	if !ok {
		return
	}
	// A TOTP login claims its step for the admin account as the session is
	// made: a code already accepted, by a login or a re-check in any
	// session, is refused like a wrong one, and the new session's first
	// re-check (reveal, hosts apply) cannot take the code just typed. The
	// session carries the creds' username and admin id.
	var sess *admin.Session
	if step != 0 {
		sess, err = h.sessMgr.CreateWithTOTPStepFor(creds.Username, creds.AdminID, step)
	} else {
		sess, err = h.sessMgr.CreateFor(creds.Username, creds.AdminID)
	}
	if errors.Is(err, admin.ErrTOTPStepUsed) {
		h.failLogin(w, ip, creds.Username)
		return
	}
	if err != nil {
		h.log.Printf("login: session creation failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.limiter.SuccessIP(ip)
	h.limiter.SuccessAccount(admin.AccountKey)
	setSessionCookie(w, sess.ID)
	setCSRFCookie(w, sess.CSRFToken)
	writeJSON(w, http.StatusOK, loginResponse{CSRFToken: sess.CSRFToken, Username: sess.User})
}

// sameUsername compares the typed username with the stored one through
// their SHA-256 digests in constant time, so the comparison does not depend
// on the lengths or on how much matched. An empty typed name never matches.
func sameUsername(typed, stored string) bool {
	a := sha256.Sum256([]byte(typed))
	b := sha256.Sum256([]byte(stored))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1 && typed != ""
}

// takeLoginSlot takes one of the loginSlots credential-check slots, waiting
// at most loginSlotWait (decision G1-9). Without a free slot it answers 429
// with Retry-After: 1 and reports false; that refusal is not counted against
// the IP or the account and fires no event. A handler built without slots
// (a nil channel) runs unbounded.
func (h *apiHandlers) takeLoginSlot(w http.ResponseWriter) (func(), bool) {
	if h.loginSlots == nil {
		return func() {}, true
	}
	timer := time.NewTimer(loginSlotWait)
	defer timer.Stop()
	select {
	case h.loginSlots <- struct{}{}:
		return func() { <-h.loginSlots }, true
	case <-timer.C:
		w.Header().Set("Retry-After", "1")
		writeJSONError(w, http.StatusTooManyRequests, loginSlotsBusyText)
		return nil, false
	}
}

// checkSecondFactor verifies the recovery code or the TOTP code after a
// correct username and password. It returns the matched TOTP step (0 for a
// recovery code); on a refusal it has written the response and returns
// false.
func (h *apiHandlers) checkSecondFactor(w http.ResponseWriter, ip string, creds *admin.AdminCreds, req loginRequest) (int64, bool) {
	if req.RecoveryCode == "" {
		step, err := admin.VerifyCodeAt(creds.TOTPSecret, req.TOTPCode, totpNow())
		if err != nil {
			h.failLogin(w, ip, creds.Username)
			return 0, false
		}
		return step, true
	}
	consumed, err := loginConsumeRecovery(h.parentDir, req.RecoveryCode)
	if err != nil {
		h.log.Printf("login: recovery code check error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return 0, false
	}
	if !consumed {
		h.failLogin(w, ip, creds.Username)
		return 0, false
	}
	// Reload to get the remaining count after consumption.
	remaining := 0
	if updated, err := h.credsLoader(); err == nil {
		remaining = len(updated.RecoveryCodes)
	}
	h.log.Printf("login: recovery code used; %d remaining", remaining)
	return 0, true
}

// failLogin records one counted login failure (a wrong or missing username,
// a missing password or second factor, a wrong password, a wrong or replayed
// TOTP code, a wrong recovery code): both limiters, the admin.login_failed
// event naming user (the stored username, or "(unknown)" when the typed one
// did not match), and a 401 that does not say which part was wrong.
func (h *apiHandlers) failLogin(w http.ResponseWriter, ip, user string) {
	h.limiter.FailIP(ip)
	h.limiter.FailAccount(admin.AccountKey)
	h.emitLoginFailed(ip, user)
	writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
}

// loginAllowed refuses an attempt while the client IP or the admin account
// is locked: 429 with Retry-After. The first refused attempt of each lock is
// reported as admin.login_failed, naming the stored username (a refused
// login to that account; "(unknown)" when the creds cannot be read); later
// refusals of the same lock are not, so a client hammering a locked login
// cannot flood the webhook queue and push other events out.
func (h *apiHandlers) loginAllowed(w http.ResponseWriter, ip string) bool {
	return h.checkLoginLocks(w, ip, true)
}

// checkLoginLocks is loginAllowed; with notify false a refusal is never
// reported (the re-check after the credential-check slot).
func (h *apiHandlers) checkLoginLocks(w http.ResponseWriter, ip string, notify bool) bool {
	lockKey := "ip:" + ip
	err := h.limiter.CheckIP(ip)
	if err == nil {
		lockKey = "account:" + admin.AccountKey
		err = h.limiter.CheckAccount(admin.AccountKey)
	}
	if err == nil {
		return true
	}
	var locked *admin.ErrLockedOut
	if errors.As(err, &locked) {
		setRetryAfter(w, locked.RetryAfter)
		if notify && h.loginLocks.firstRefusal(lockKey, locked.Until, time.Now()) {
			h.emitLoginFailed(ip, h.storedUsername())
		}
	}
	writeJSONError(w, http.StatusTooManyRequests, err.Error())
	return false
}

// storedUsername is the admin username from the creds, "(unknown)" when they
// cannot be read.
func (h *apiHandlers) storedUsername() string {
	creds, err := h.credsLoader()
	if err != nil || creds == nil {
		return unknownLoginUser
	}
	return creds.Username
}

// loginLockNoticeMax bounds the remembered locks (one per locked IP).
const loginLockNoticeMax = 1024

// loginLockNotices remembers, per lock key, the end of the lock last
// reported. The zero value is ready to use.
type loginLockNotices struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// firstRefusal reports whether this is the first refusal of the lock on key
// that ends at until (the limiter keeps until the same for one lock).
func (n *loginLockNotices) firstRefusal(key string, until, now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if prev, ok := n.seen[key]; ok && prev.Equal(until) {
		return false
	}
	if n.seen == nil {
		n.seen = map[string]time.Time{}
	}
	if len(n.seen) >= loginLockNoticeMax {
		n.forgetLocked(now)
	}
	n.seen[key] = until
	return true
}

// forgetLocked drops the locks that ended and, if the table is still full,
// one more, so it stays bounded.
func (n *loginLockNotices) forgetLocked(now time.Time) {
	for k, until := range n.seen {
		if !until.After(now) {
			delete(n.seen, k)
		}
	}
	for k := range n.seen {
		if len(n.seen) < loginLockNoticeMax {
			return
		}
		delete(n.seen, k)
	}
}

// emitLoginFailed reports one login failure through the hub's webhook
// notifier (phase D admin.login_failed). Nil-safe: a nil hub or notifier
// drops it. Fields carry the account name (the stored username or
// "(unknown)", never the typed text) and source IP only.
func (h *apiHandlers) emitLoginFailed(ip, user string) {
	h.hub.Emit("admin.login_failed", map[string]string{"user": user, "ip": ip})
}

// errTrailingData marks a request body with more after its JSON value.
var errTrailingData = errors.New("trailing data after the JSON value")

// decodeJSON reads exactly one JSON value into dst, refusing unknown fields
// and trailing data. A body over the cap (limitAPIBody) is a 413, any other
// unreadable body a 400.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		err = expectEOF(dec)
	}
	switch {
	case err == nil:
		return true
	case isBodyTooLarge(err):
		writeJSONError(w, http.StatusRequestEntityTooLarge, bodyTooLargeMessage)
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
	}
	return false
}

// expectEOF reads past the decoded value: only whitespace may follow.
func expectEOF(dec *json.Decoder) error {
	var extra json.RawMessage
	err := dec.Decode(&extra)
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return errTrailingData
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

// clientIP returns the TCP peer address host. X-Forwarded-For is deliberately
// ignored here: trusting it would let an attacker rotate a fake header per
// request and defeat the per-IP lockout. Only behindProxy reads it, from the
// proxy named at start, and puts the visitor's address in RemoteAddr.
func clientIP(r *http.Request) string {
	host, _, _ := splitHostPort(r.RemoteAddr)
	return host
}

func splitHostPort(addr string) (string, string, error) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[:i], addr[i+1:], nil
		}
	}
	return addr, "", nil
}
