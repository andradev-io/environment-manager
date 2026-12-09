package web

import (
	"sync"
	"testing"
	"time"
)

// totpTestClock replaces totpNow, the clock TOTP codes are verified against,
// until the test ends. It starts at the real time; each code it gives is for
// the step after the last one it gave, and it moves the clock to that step.
// The admin account accepts each step once (login and every re-check share
// it), so a test makes as many TOTP checks in a row as it needs without
// waiting for the next 30-second step. The tests of this package do not run
// in parallel.
type totpTestClock struct {
	mu   sync.Mutex
	step int64
}

func useTOTPTestClock(t *testing.T) *totpTestClock {
	t.Helper()
	c := &totpTestClock{step: time.Now().Unix() / 30}
	prev := totpNow
	totpNow = c.now
	t.Cleanup(func() { totpNow = prev })
	return c
}

// now returns the middle of the clock's step.
func (c *totpTestClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Unix(c.step*30+15, 0)
}

// current returns the clock's step.
func (c *totpTestClock) current() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.step
}

// code moves the clock to the next step and returns that step's code.
func (c *totpTestClock) code(t *testing.T, secret string) string {
	t.Helper()
	c.mu.Lock()
	c.step++
	step := c.step
	c.mu.Unlock()
	return coreTOTPCodeAt(t, secret, step)
}
