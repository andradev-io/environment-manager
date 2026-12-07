package admin

import (
	"errors"
	"testing"
	"time"
)

func TestLoginLimiterIPBackoff(t *testing.T) {
	l := NewLoginLimiter()
	ip := "192.168.1.1"

	// First 4 failures should not lock.
	for i := 0; i < ipMaxFailures-1; i++ {
		l.FailIP(ip)
		if err := l.CheckIP(ip); err != nil {
			t.Fatalf("locked too early at failure %d: %v", i+1, err)
		}
	}

	// 5th failure triggers lock.
	l.FailIP(ip)
	err := l.CheckIP(ip)
	if err == nil {
		t.Fatal("expected lockout after 5 failures")
	}
	var locked *ErrLockedOut
	if !errors.As(err, &locked) {
		t.Fatalf("expected ErrLockedOut, got %T: %v", err, err)
	}
	if locked.RetryAfter <= 0 {
		t.Fatal("RetryAfter should be positive")
	}
}

func TestLoginLimiterIPSuccessReset(t *testing.T) {
	l := NewLoginLimiter()
	ip := "10.0.0.1"
	for i := 0; i < ipMaxFailures; i++ {
		l.FailIP(ip)
	}
	l.SuccessIP(ip)
	if err := l.CheckIP(ip); err != nil {
		t.Fatalf("expected no lockout after success reset, got %v", err)
	}
}

func TestLoginLimiterAccountLock(t *testing.T) {
	l := NewLoginLimiter()
	account := "admin"

	for i := 0; i < accountMaxFailures-1; i++ {
		l.FailAccount(account)
		if err := l.CheckAccount(account); err != nil {
			t.Fatalf("account locked too early at failure %d: %v", i+1, err)
		}
	}

	l.FailAccount(account)
	err := l.CheckAccount(account)
	if err == nil {
		t.Fatal("expected account lockout after 10 failures")
	}
	var locked *ErrLockedOut
	if !errors.As(err, &locked) {
		t.Fatalf("expected ErrLockedOut, got %T: %v", err, err)
	}
	if locked.RetryAfter > accountLockDuration+time.Second {
		t.Fatalf("RetryAfter too large: %v", locked.RetryAfter)
	}
}

func TestLoginLimiterAccountSuccessReset(t *testing.T) {
	l := NewLoginLimiter()
	account := "admin"
	for i := 0; i < accountMaxFailures; i++ {
		l.FailAccount(account)
	}
	l.SuccessAccount(account)
	if err := l.CheckAccount(account); err != nil {
		t.Fatalf("expected no lockout after success reset, got %v", err)
	}
}

func TestLoginLimiterIPExponentialBackoff(t *testing.T) {
	fakeNow := time.Now()
	l := NewLoginLimiter()
	l.now = func() time.Time { return fakeNow }

	ip := "1.2.3.4"
	// Trigger first lockout (5 failures).
	for i := 0; i < ipMaxFailures; i++ {
		l.FailIP(ip)
	}
	err := l.CheckIP(ip)
	var locked1 *ErrLockedOut
	if !errors.As(err, &locked1) {
		t.Fatalf("expected lockout, got %v", err)
	}
	firstBackoff := locked1.RetryAfter

	// Advance past lockout, fail again → backoff should double.
	fakeNow = fakeNow.Add(firstBackoff + time.Second)
	l.FailIP(ip)
	err = l.CheckIP(ip)
	var locked2 *ErrLockedOut
	if !errors.As(err, &locked2) {
		t.Fatalf("expected second lockout, got %v", err)
	}
	if locked2.RetryAfter <= firstBackoff {
		t.Fatalf("backoff did not increase: first=%v second=%v", firstBackoff, locked2.RetryAfter)
	}
}

func TestLoginLimiterIPCappedBackoff(t *testing.T) {
	fakeNow := time.Now()
	l := NewLoginLimiter()
	l.now = func() time.Time { return fakeNow }

	ip := "5.6.7.8"
	// Trigger many failures to push backoff well beyond the cap.
	// Each failure advances time just enough to clear the previous lock
	// so FailIP keeps incrementing the counter.
	for i := 0; i < ipMaxFailures+10; i++ {
		l.FailIP(ip)
		// Advance past the current lock so the next FailIP is not blocked.
		err := l.CheckIP(ip)
		var locked *ErrLockedOut
		if errors.As(err, &locked) {
			fakeNow = fakeNow.Add(locked.RetryAfter + time.Second)
		} else if i >= ipMaxFailures-1 {
			// After reaching threshold, first lock is set; subsequent
			// failures without advancing would be blocked. We already
			// advanced above when locked.
		}
	}
	// Now fail one more time WITHOUT advancing — this should produce a
	// lockout with backoff capped at ipMaxBackoff.
	l.FailIP(ip)
	err := l.CheckIP(ip)
	var locked *ErrLockedOut
	if !errors.As(err, &locked) {
		t.Fatalf("expected lockout, got %v", err)
	}
	if locked.RetryAfter > ipMaxBackoff {
		t.Fatalf("backoff exceeded cap: %v > %v", locked.RetryAfter, ipMaxBackoff)
	}
}

func TestLoginLimiterIPResetAfterLockElapsed(t *testing.T) {
	fakeNow := time.Now()
	l := NewLoginLimiter()
	l.now = func() time.Time { return fakeNow }

	ip := "9.9.9.9"
	for i := 0; i < ipMaxFailures; i++ {
		l.FailIP(ip)
	}
	if err := l.CheckIP(ip); err == nil {
		t.Fatal("expected lockout before the lock elapsed")
	}

	// Advance past the lock and check: the failure counter resets.
	fakeNow = fakeNow.Add(ipBaseBackoff + time.Second)
	if err := l.CheckIP(ip); err != nil {
		t.Fatalf("expected no lockout after the lock elapsed, got %v", err)
	}

	// A single failure now must not lock: the IP has a fresh window.
	l.FailIP(ip)
	if err := l.CheckIP(ip); err != nil {
		t.Fatalf("expected a fresh window after reset, got %v", err)
	}
}

func TestLoginLimiterAccountResetAfterLockElapsed(t *testing.T) {
	fakeNow := time.Now()
	l := NewLoginLimiter()
	l.now = func() time.Time { return fakeNow }

	account := "admin"
	for i := 0; i < accountMaxFailures; i++ {
		l.FailAccount(account)
	}
	if err := l.CheckAccount(account); err == nil {
		t.Fatal("expected account lockout before the lock elapsed")
	}

	// Advance past the lock and check: the failure counter resets.
	fakeNow = fakeNow.Add(accountLockDuration + time.Second)
	if err := l.CheckAccount(account); err != nil {
		t.Fatalf("expected no lockout after the lock elapsed, got %v", err)
	}

	// A fresh window of accountMaxFailures-1 failures must not lock.
	for i := 0; i < accountMaxFailures-1; i++ {
		l.FailAccount(account)
		if err := l.CheckAccount(account); err != nil {
			t.Fatalf("fresh window locked too early at failure %d: %v", i+1, err)
		}
	}
	l.FailAccount(account)
	if err := l.CheckAccount(account); err == nil {
		t.Fatal("expected lockout after a full fresh window of failures")
	}
}
