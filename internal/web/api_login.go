package web

import (
	"encoding/json"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
)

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
	if err := h.limiter.CheckIP(ip); err != nil {
		writeJSONError(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if err := h.limiter.CheckAccount("admin"); err != nil {
		writeJSONError(w, http.StatusTooManyRequests, err.Error())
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
		h.limiter.FailIP(ip)
		h.limiter.FailAccount("admin")
		h.emitLoginFailed(ip)
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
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
		h.limiter.FailIP(ip)
		h.limiter.FailAccount("admin")
		h.emitLoginFailed(ip)
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if req.RecoveryCode != "" {
		consumed, err := admin.ConsumeRecoveryCode(h.parentDir, req.RecoveryCode)
		if err != nil {
			h.log.Printf("login: recovery code check error: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !consumed {
			h.limiter.FailIP(ip)
			h.limiter.FailAccount("admin")
			writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		// Reload to get accurate remaining count after consumption.
		updated, uerr := h.credsLoader()
		remaining := 0
		if uerr == nil {
			remaining = len(updated.RecoveryCodes)
		}
		h.log.Printf("login: recovery code used; %d remaining", remaining)
	} else {
		step, err := admin.VerifyCode(creds.TOTPSecret, req.TOTPCode)
		if err != nil {
			h.limiter.FailIP(ip)
			h.limiter.FailAccount("admin")
			writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		_ = step // replay tracking happens at reveal time via session.LastTOTPStep
	}
	h.limiter.SuccessIP(ip)
	h.limiter.SuccessAccount("admin")
	sess, err := h.sessMgr.Create()
	if err != nil {
		h.log.Printf("login: session creation failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	setSessionCookie(w, sess.ID)
	setCSRFCookie(w, sess.CSRFToken)
	writeJSON(w, http.StatusOK, loginResponse{CSRFToken: sess.CSRFToken})
}

// emitLoginFailed reports one counted login failure through the hub's
// webhook notifier (phase D admin.login_failed). Nil-safe: a nil hub or
// notifier drops it. Fields carry the account name and source IP only.
func (h *apiHandlers) emitLoginFailed(ip string) {
	h.hub.Emit("admin.login_failed", map[string]string{"user": "admin", "ip": ip})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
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
