package admin

import (
	"fmt"
	"sync"
	"time"
)

const (
	ipMaxFailures       = 5
	ipBaseBackoff       = time.Second
	ipMaxBackoff        = 60 * time.Second
	accountMaxFailures  = 10
	accountLockDuration = 15 * time.Minute
)

// ErrLockedOut means login attempts are temporarily blocked.
type ErrLockedOut struct {
	RetryAfter time.Duration
	// Until is the end of the lock. It stays the same for every refused
	// attempt of one lock, so a caller can tell a new lock from the same one
	// (the web login reports each lock once, not each refused request).
	Until time.Time
}

func (e *ErrLockedOut) Error() string {
	return fmt.Sprintf("too many failed attempts; try again in %s", e.RetryAfter.Round(time.Second))
}

type ipState struct {
	failures    int
	lockedUntil time.Time
}

type accountState struct {
	failures    int
	lockedUntil time.Time
}

// LoginLimiter tracks per-IP and per-account login failures with exponential
// backoff and fixed-duration locks respectively. The web login keys the one
// admin account by AccountKey, never by the username typed (phase G): every
// failure counts against that account, whatever username was sent.
type LoginLimiter struct {
	mu       sync.Mutex
	ips      map[string]*ipState
	accounts map[string]*accountState
	now      func() time.Time // testing hook
}

// NewLoginLimiter creates a new LoginLimiter.
func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{
		ips:      make(map[string]*ipState),
		accounts: make(map[string]*accountState),
		now:      time.Now,
	}
}

// CheckIP returns an error if the IP is currently locked out. When a lock has
// fully elapsed, the failure counter resets so the IP gets a fresh window of
// attempts instead of re-locking after every single failure.
func (l *LoginLimiter) CheckIP(ip string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.ips[ip]
	if !ok {
		return nil
	}
	now := l.now()
	if now.Before(s.lockedUntil) {
		return &ErrLockedOut{RetryAfter: s.lockedUntil.Sub(now), Until: s.lockedUntil}
	}
	if !s.lockedUntil.IsZero() {
		s.failures = 0
		s.lockedUntil = time.Time{}
	}
	return nil
}

// FailIP records a failed login attempt from the given IP. After ipMaxFailures,
// subsequent attempts are blocked with exponential backoff starting at
// ipBaseBackoff, doubling each failure, capped at ipMaxBackoff.
func (l *LoginLimiter) FailIP(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.ips[ip]
	if !ok {
		s = &ipState{}
		l.ips[ip] = s
	}
	s.failures++
	if s.failures >= ipMaxFailures {
		excess := s.failures - ipMaxFailures
		backoff := ipBaseBackoff
		for i := 0; i < excess && backoff < ipMaxBackoff; i++ {
			backoff *= 2
		}
		if backoff > ipMaxBackoff {
			backoff = ipMaxBackoff
		}
		s.lockedUntil = l.now().Add(backoff)
	}
}

// SuccessIP resets the failure counter for the given IP.
func (l *LoginLimiter) SuccessIP(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.ips, ip)
}

// CheckAccount returns an error if the account is currently locked. When a
// lock has fully elapsed, the failure counter resets so the account gets a
// fresh window of attempts instead of re-locking for the full duration on
// every single failure.
func (l *LoginLimiter) CheckAccount(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.accounts[name]
	if !ok {
		return nil
	}
	now := l.now()
	if now.Before(s.lockedUntil) {
		return &ErrLockedOut{RetryAfter: s.lockedUntil.Sub(now), Until: s.lockedUntil}
	}
	if !s.lockedUntil.IsZero() {
		s.failures = 0
		s.lockedUntil = time.Time{}
	}
	return nil
}

// FailAccount records a failed login attempt for the given account. After
// accountMaxFailures, the account is locked for accountLockDuration.
func (l *LoginLimiter) FailAccount(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.accounts[name]
	if !ok {
		s = &accountState{}
		l.accounts[name] = s
	}
	s.failures++
	if s.failures >= accountMaxFailures {
		s.lockedUntil = l.now().Add(accountLockDuration)
	}
}

// SuccessAccount resets the failure counter for the given account.
func (l *LoginLimiter) SuccessAccount(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.accounts, name)
}

// windowLimiterMaxKeys bounds the WindowLimiter table, so a flood of source
// addresses cannot grow it without limit.
const windowLimiterMaxKeys = 10000

// WindowLimiter locks a key (a client IP) for a fixed time once it has failed
// maxFailures times within window. Unlike LoginLimiter it has no gradual
// backoff and a success does not reset it: the API-token guard wants a hard
// stop after a burst of bad tokens, and a client holding one valid token must
// not be able to keep guessing others from the same address by interleaving
// it.
type WindowLimiter struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	lock        time.Duration
	entries     map[string]*windowEntry
	now         func() time.Time // testing hook
}

type windowEntry struct {
	failures    []time.Time // inside the window, oldest first, at most maxFailures
	lockedUntil time.Time
}

// NewWindowLimiter returns a limiter that locks a key for lock after
// maxFailures failures within window.
func NewWindowLimiter(maxFailures int, window, lock time.Duration) *WindowLimiter {
	if maxFailures < 1 {
		maxFailures = 1
	}
	return &WindowLimiter{maxFailures: maxFailures, window: window, lock: lock, entries: map[string]*windowEntry{}, now: time.Now}
}

// Check returns how long key stays locked, or zero when it is not locked.
func (l *WindowLimiter) Check(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return 0
	}
	if d := e.lockedUntil.Sub(l.now()); d > 0 {
		return d
	}
	return 0
}

// Fail records one failure for key and reports whether it locked the key.
func (l *WindowLimiter) Fail(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e := l.entries[key]
	if e == nil {
		if !l.makeRoomLocked(now) {
			return false // table full of locked keys: this one is not tracked
		}
		e = &windowEntry{}
		l.entries[key] = e
	}
	e.failures = append(recentFailures(e.failures, now, l.window), now)
	if len(e.failures) < l.maxFailures {
		return false
	}
	e.failures = nil
	e.lockedUntil = now.Add(l.lock)
	return true
}

// recentFailures drops the failures that fell out of the window.
func recentFailures(failures []time.Time, now time.Time, window time.Duration) []time.Time {
	i := 0
	for i < len(failures) && now.Sub(failures[i]) >= window {
		i++
	}
	return failures[i:]
}

// makeRoomLocked frees a slot when the table is full: first every idle entry
// (no lock, no failure inside the window), then any unlocked one. It reports
// false when every tracked key is locked.
func (l *WindowLimiter) makeRoomLocked(now time.Time) bool {
	if len(l.entries) < windowLimiterMaxKeys {
		return true
	}
	for k, e := range l.entries {
		if !e.lockedUntil.After(now) && len(recentFailures(e.failures, now, l.window)) == 0 {
			delete(l.entries, k)
		}
	}
	if len(l.entries) < windowLimiterMaxKeys {
		return true
	}
	for k, e := range l.entries {
		if !e.lockedUntil.After(now) {
			delete(l.entries, k)
			return true
		}
	}
	return false
}
