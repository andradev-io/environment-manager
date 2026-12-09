package admin

import (
	"errors"
	"fmt"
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

// The lock end is the same for every refused attempt of one lock, so the web
// login can report a lock once; a new lock has a new end.
func TestLoginLimiterLockedOutUntilIsStable(t *testing.T) {
	fakeNow := time.Unix(1_700_000_000, 0)
	l := NewLoginLimiter()
	l.now = func() time.Time { return fakeNow }
	for i := 0; i < accountMaxFailures; i++ {
		l.FailAccount("admin")
	}
	var first, second *ErrLockedOut
	if !errors.As(l.CheckAccount("admin"), &first) {
		t.Fatal("expected an account lock")
	}
	fakeNow = fakeNow.Add(time.Minute)
	if !errors.As(l.CheckAccount("admin"), &second) {
		t.Fatal("expected the lock to hold")
	}
	if !first.Until.Equal(second.Until) || first.Until.IsZero() {
		t.Fatalf("lock end moved within one lock: %v then %v", first.Until, second.Until)
	}
	if second.RetryAfter != first.RetryAfter-time.Minute {
		t.Fatalf("RetryAfter %v, want %v", second.RetryAfter, first.RetryAfter-time.Minute)
	}
	for i := 0; i < ipMaxFailures; i++ {
		l.FailIP("10.1.1.1")
	}
	var ipLock *ErrLockedOut
	if !errors.As(l.CheckIP("10.1.1.1"), &ipLock) || !ipLock.Until.Equal(fakeNow.Add(ipBaseBackoff)) {
		t.Fatalf("ip lock end %+v, want %v", ipLock, fakeNow.Add(ipBaseBackoff))
	}
}

// WindowLimiter: max failures inside the window lock the key for the lock
// time; failures that fall out of the window do not count; a lock ends.
func TestWindowLimiterLocksAfterMaxFailuresInWindow(t *testing.T) {
	fakeNow := time.Unix(1_700_000_000, 0)
	l := NewWindowLimiter(10, 5*time.Minute, 5*time.Minute)
	l.now = func() time.Time { return fakeNow }
	for i := 1; i < 10; i++ {
		if l.Fail("ip") {
			t.Fatalf("locked at failure %d, want at 10", i)
		}
		if d := l.Check("ip"); d != 0 {
			t.Fatalf("locked after %d failures: %v", i, d)
		}
		fakeNow = fakeNow.Add(time.Second)
	}
	if !l.Fail("ip") {
		t.Fatal("10th failure did not lock")
	}
	if d := l.Check("ip"); d != 5*time.Minute {
		t.Fatalf("lock %v, want 5m", d)
	}
	if d := l.Check("other"); d != 0 {
		t.Fatalf("another key is locked: %v", d)
	}
	fakeNow = fakeNow.Add(5*time.Minute + time.Second)
	if d := l.Check("ip"); d != 0 {
		t.Fatalf("lock did not end: %v", d)
	}
	// After the lock the count starts again.
	if l.Fail("ip") {
		t.Fatal("first failure after the lock locked again")
	}
}

func TestWindowLimiterForgetsFailuresOutsideTheWindow(t *testing.T) {
	fakeNow := time.Unix(1_700_000_000, 0)
	l := NewWindowLimiter(3, time.Minute, time.Hour)
	l.now = func() time.Time { return fakeNow }
	l.Fail("ip")
	l.Fail("ip")
	fakeNow = fakeNow.Add(time.Minute) // both failures leave the window
	if l.Fail("ip") {
		t.Fatal("failures older than the window were counted")
	}
	fakeNow = fakeNow.Add(time.Second)
	l.Fail("ip")
	if !l.Fail("ip") {
		t.Fatal("three failures inside the window did not lock")
	}
}

// The table stays bounded: idle keys are dropped to make room, and when every
// key is locked a new key is simply not tracked.
func TestWindowLimiterTableIsBounded(t *testing.T) {
	fakeNow := time.Unix(1_700_000_000, 0)
	l := NewWindowLimiter(1, time.Minute, time.Hour)
	l.now = func() time.Time { return fakeNow }
	for i := 0; i < windowLimiterMaxKeys; i++ {
		l.Fail(fmt.Sprintf("k%d", i)) // max 1: every key locks
	}
	if l.Fail("new") {
		t.Fatal("a new key was tracked although every key is locked")
	}
	if len(l.entries) != windowLimiterMaxKeys {
		t.Fatalf("table holds %d keys, want %d", len(l.entries), windowLimiterMaxKeys)
	}
	fakeNow = fakeNow.Add(2 * time.Hour) // every lock ended, nothing in the window
	if !l.Fail("new") {
		t.Fatal("new key not tracked after the table emptied")
	}
	if len(l.entries) != 1 {
		t.Fatalf("idle keys were not dropped: %d left", len(l.entries))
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
