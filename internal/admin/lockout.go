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
// backoff and fixed-duration locks respectively.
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
		return &ErrLockedOut{RetryAfter: s.lockedUntil.Sub(now)}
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
		return &ErrLockedOut{RetryAfter: s.lockedUntil.Sub(now)}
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
