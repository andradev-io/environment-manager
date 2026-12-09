package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// adminUser is the one panel account: the account key of the login limiter
// and the user field of admin.login_failed.
const adminUser = "admin"

type loginRequest struct {
	Password     string `json:"password"`
	TOTPCode     string `json:"totpCode,omitempty"`
	RecoveryCode string `json:"recoveryCode,omitempty"`
}

type loginResponse struct {
	CSRFToken string `json:"csrfToken"`
}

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
	if req.Password == "" || (req.TOTPCode == "" && req.RecoveryCode == "") {
		h.failLogin(w, ip)
		return
	}
	creds, err := h.credsLoader()
	if err != nil {
		h.log.Printf("login: could not load admin creds: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	ok, err := admin.VerifyPassword(creds.PasswordHash, req.Password)
	if err != nil || !ok {
		h.failLogin(w, ip)
		return
	}
	step, ok := h.checkSecondFactor(w, ip, creds, req)
	if !ok {
		return
	}
	// A TOTP login claims its step for the admin account as the session is
	// made: a code already accepted, by a login or a re-check in any
	// session, is refused like a wrong one, and the new session's first
	// re-check (reveal, hosts apply) cannot take the code just typed.
	var sess *admin.Session
	if step != 0 {
		sess, err = h.sessMgr.CreateWithTOTPStep(step)
	} else {
		sess, err = h.sessMgr.Create()
	}
	if errors.Is(err, admin.ErrTOTPStepUsed) {
		h.failLogin(w, ip)
		return
	}
	if err != nil {
		h.log.Printf("login: session creation failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.limiter.SuccessIP(ip)
	h.limiter.SuccessAccount(adminUser)
	setSessionCookie(w, sess.ID)
	setCSRFCookie(w, sess.CSRFToken)
	writeJSON(w, http.StatusOK, loginResponse{CSRFToken: sess.CSRFToken})
}

// checkSecondFactor verifies the recovery code or the TOTP code after a
// correct password. It returns the matched TOTP step (0 for a recovery
// code); on a refusal it has written the response and returns false.
func (h *apiHandlers) checkSecondFactor(w http.ResponseWriter, ip string, creds *admin.AdminCreds, req loginRequest) (int64, bool) {
	if req.RecoveryCode == "" {
		step, err := admin.VerifyCodeAt(creds.TOTPSecret, req.TOTPCode, totpNow())
		if err != nil {
			h.failLogin(w, ip)
			return 0, false
		}
		return step, true
	}
	consumed, err := admin.ConsumeRecoveryCode(h.parentDir, req.RecoveryCode)
	if err != nil {
		h.log.Printf("login: recovery code check error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return 0, false
	}
	if !consumed {
		h.failLogin(w, ip)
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

// failLogin records one counted login failure (missing credentials, wrong
// password, wrong TOTP code, wrong recovery code): both limiters, the
// admin.login_failed event, and a 401 that does not say which part was wrong.
func (h *apiHandlers) failLogin(w http.ResponseWriter, ip string) {
	h.limiter.FailIP(ip)
	h.limiter.FailAccount(adminUser)
	h.emitLoginFailed(ip)
	writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
}

// loginAllowed refuses an attempt while the client IP or the admin account
// is locked: 429 with Retry-After. The first refused attempt of each lock is
// reported as admin.login_failed; later refusals of the same lock are not,
// so a client hammering a locked login cannot flood the webhook queue and
// push other events out.
func (h *apiHandlers) loginAllowed(w http.ResponseWriter, ip string) bool {
	lockKey := "ip:" + ip
	err := h.limiter.CheckIP(ip)
	if err == nil {
		lockKey = "account:" + adminUser
		err = h.limiter.CheckAccount(adminUser)
	}
	if err == nil {
		return true
	}
	var locked *admin.ErrLockedOut
	if errors.As(err, &locked) {
		setRetryAfter(w, locked.RetryAfter)
		if h.loginLocks.firstRefusal(lockKey, locked.Until, time.Now()) {
			h.emitLoginFailed(ip)
		}
	}
	writeJSONError(w, http.StatusTooManyRequests, err.Error())
	return false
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
// drops it. Fields carry the account name and source IP only.
func (h *apiHandlers) emitLoginFailed(ip string) {
	h.hub.Emit("admin.login_failed", map[string]string{"user": adminUser, "ip": ip})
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

// clientIP returns the TCP peer address host. The web listener terminates TLS
// itself and there is no trusted proxy, so X-Forwarded-For is deliberately
// ignored: trusting it would let an attacker rotate a fake header per request
// and defeat the per-IP lockout.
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
