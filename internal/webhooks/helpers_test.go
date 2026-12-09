package webhooks

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// discardLogger returns a logger that discards everything (the remote package
// keeps its own; this leaf cannot import it).
func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// Emit queues one event through the notifier wrapper, so tests can drive the
// dispatcher the same way production emit points do.
func (d *dispatcher) Emit(event string, fields map[string]string) {
	(&dispatcherNotifier{d}).Emit(event, fields)
}

// fakeClock is the dispatcher's clock in tests: waiting for a retry moves it
// forward at once, so a whole retry chain runs without a real wait and its
// attempt count does not depend on how fast the machine is.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Now().UTC().Truncate(time.Second)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// sleep is the dispatcher's sleep: the wait is over as soon as it is asked.
func (c *fakeClock) sleep(ctx context.Context, dur time.Duration) bool {
	c.mu.Lock()
	c.t = c.t.Add(dur)
	c.mu.Unlock()
	return ctx.Err() == nil
}

// use puts the dispatcher (and its store) on the fake clock. Call it before
// start.
func (c *fakeClock) use(d *dispatcher) {
	d.now = c.Now
	d.st.now = c.Now
	d.sleep = c.sleep
}

// attemptOffsets returns when each attempt of a delivery that never succeeds
// happens, counted from the first one, for a backoff and a retry window. It
// is written from the contract, not from runDelivery: wait backoff(n) after
// attempt n, and give up when the next attempt would fall outside the window.
func attemptOffsets(backoff func(int) time.Duration, window time.Duration) []time.Duration {
	offsets := []time.Duration{0}
	for at, n := time.Duration(0), 1; ; n++ {
		at += backoff(n)
		if at > window {
			return offsets
		}
		offsets = append(offsets, at)
	}
}

// logBuffer collects the dispatcher's log lines.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *logBuffer) count(substr string) int { return strings.Count(l.String(), substr) }

func (l *logBuffer) logger() *log.Logger { return log.New(l, "", 0) }

// waitFor polls cond until it holds; a condition that never holds fails the
// test after a generous deadline instead of hanging it.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// within fails the test when fn has not returned in time (a hang would
// otherwise only show as the package timeout).
func within(t *testing.T, limit time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s did not return within %s", what, limit)
	}
}

// readLog returns every record of the current deliveries.jsonl, read
// straight from the file (Deliveries refuses an unknown subscription).
func readLog(t *testing.T, dir string) []DeliveryAttempt {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read log: %v", err)
	}
	return parseDeliveries(b, func(DeliveryAttempt) bool { return true })
}

// TestMain fails the package when a goroutine of this package or of net/http
// is still alive after the tests: every dispatcher must be stopped and every
// connection closed by the test that made it.
func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 {
		if left := leftoverGoroutines(); left != "" {
			fmt.Fprintf(os.Stderr, "goroutines outlived the tests:\n\n%s\n", left)
			code = 1
		}
	}
	os.Exit(code)
}

// leftoverGoroutines returns the stacks of the goroutines that should be
// gone, after giving them a moment to finish returning.
func leftoverGoroutines() string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		var left []string
		for _, g := range strings.Split(string(buf), "\n\n") {
			if strings.Contains(g, "leftoverGoroutines") {
				continue // this goroutine
			}
			if strings.Contains(g, "/internal/webhooks.") || strings.Contains(g, "net/http") {
				left = append(left, g)
			}
		}
		if len(left) == 0 {
			return ""
		}
		if time.Now().After(deadline) {
			return strings.Join(left, "\n\n")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
