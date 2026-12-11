package web

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

const (
	revealMaxFailures = 5
	revealBaseBackoff = time.Second
	revealMaxBackoff  = 60 * time.Second
)

// revealState tracks consecutive failed reveal TOTP attempts for one key
// (a session id or a client IP).
type revealState struct {
	failures    int
	lockedUntil time.Time
}

// revealLimiter rate-limits TOTP verification on reveal and on every other
// TOTP-gated action (hdlTOTPGate: hosts apply/unapply, grant removal, token
// create). Only admin sessions ever reach it; an API-token request is
// refused before it is consulted. It mirrors the semantics of
// admin.LoginLimiter's IP tracking: exponential backoff starting at
// revealBaseBackoff, doubling per failure past revealMaxFailures, capped at
// revealMaxBackoff.
type revealLimiter struct {
	mu   sync.Mutex
	keys map[string]*revealState
	now  func() time.Time // testing hook
}

func newRevealLimiter() *revealLimiter {
	return &revealLimiter{
		keys: make(map[string]*revealState),
		now:  time.Now,
	}
}

// check returns the remaining lockout duration when the key is locked out,
// and zero otherwise.
func (l *revealLimiter) check(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.keys[key]
	if !ok {
		return 0
	}
	now := l.now()
	if now.Before(s.lockedUntil) {
		return s.lockedUntil.Sub(now)
	}
	return 0
}

// fail records a failed attempt for the key and returns true when the key
// has just reached revealMaxFailures consecutive failures.
func (l *revealLimiter) fail(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.keys[key]
	if !ok {
		s = &revealState{}
		l.keys[key] = s
	}
	s.failures++
	if s.failures >= revealMaxFailures {
		excess := s.failures - revealMaxFailures
		backoff := revealBaseBackoff
		for i := 0; i < excess && backoff < revealMaxBackoff; i++ {
			backoff *= 2
		}
		if backoff > revealMaxBackoff {
			backoff = revealMaxBackoff
		}
		s.lockedUntil = l.now().Add(backoff)
		return true
	}
	return false
}

// success resets the failure counter for the key.
func (l *revealLimiter) success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.keys, key)
}

// revealFailureMessage is the single generic message returned for every failed
// or rate-limited reveal TOTP verification, so the response never reveals
// which factor failed.
const revealFailureMessage = "invalid TOTP code"

// failReveal records a failed reveal TOTP attempt against both the session id
// and the client IP, destroys the session after revealMaxFailures consecutive
// failures on that session (forcing re-login), and writes the generic failure
// response: 429 with Retry-After once either key is locked out, 401 otherwise.
func failReveal(h *apiHandlers, sess *admin.Session, ip string, w http.ResponseWriter) {
	if h.revealLimiter.fail(sess.ID) {
		// Too many consecutive failures for this session: force re-login.
		h.sessMgr.Destroy(sess.ID)
	}
	if h.revealLimiter.fail(ip) {
		// IP already at the threshold: keep it locked (no session to destroy).
	}
	retry := max(h.revealLimiter.check(sess.ID), h.revealLimiter.check(ip))
	if retry > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSONError(w, http.StatusTooManyRequests, revealFailureMessage)
		return
	}
	writeJSONError(w, http.StatusUnauthorized, revealFailureMessage)
}
