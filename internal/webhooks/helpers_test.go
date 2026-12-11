package webhooks

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// discardLogger returns a logger that discards everything (the remote package
// keeps its own; this leaf cannot import it).
func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// Emit queues one event through the notifier wrapper, so tests drive the
// dispatcher the same way production emit points do.
func (d *dispatcher) Emit(event string, fields map[string]string) {
	(&dispatcherNotifier{d}).Emit(event, fields)
}

// fakeClock is the dispatcher's clock in tests. In auto mode a retry wait is
// over as soon as it is asked: the clock jumps to the retry time and the
// retry runs, so a whole retry chain runs without a real wait and each
// attempt time is exact (for one chain at a time). In manual mode timers wait
// until the test calls Advance.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	auto   bool
	timers []*fakeTimer
}

func newFakeClock(auto bool) *fakeClock {
	return &fakeClock{now: time.Now().UTC().Truncate(time.Second), auto: auto}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	if c.auto {
		c.now = t.at
		t.fired = true
		go f() // like a real timer: never on the caller's goroutine
		return t
	}
	c.timers = append(c.timers, t)
	return t
}

// Advance moves the clock by d and runs every timer due by then, in time
// order, before it returns.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due, keep []*fakeTimer
	for _, t := range c.timers {
		switch {
		case t.stopped:
		case !t.at.After(c.now):
			t.fired = true
			due = append(due, t)
		default:
			keep = append(keep, t)
		}
	}
	c.timers = keep
	c.mu.Unlock()
	sort.SliceStable(due, func(i, j int) bool { return due[i].at.Before(due[j].at) })
	for _, t := range due {
		t.f()
	}
}

// pending returns how many timers wait for Advance.
func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

// use puts the dispatcher (and its store) on the fake clock. Call it before
// start.
func (c *fakeClock) use(d *dispatcher) {
	d.clock = c
	d.st.now = c.Now
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	f       func()
	fired   bool
	stopped bool
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	if t.fired || t.stopped {
		return false
	}
	t.stopped = true
	return true
}

// testDispatcher returns a started dispatcher on dir, on a fake clock, with
// its log in a buffer. opts adjust it before it starts.
func testDispatcher(dir string, auto bool, opts ...func(*dispatcher)) (*dispatcher, *fakeClock, *logBuffer) {
	logs := &logBuffer{}
	d := newDispatcher(dir, logs.logger())
	clock := newFakeClock(auto)
	clock.use(d)
	for _, o := range opts {
		o(d)
	}
	d.start()
	return d, clock, logs
}

// shortWindow keeps the production backoff but closes the retry window after
// a minute: attempts at 0 s, 10 s and 30 s, then failed.
func shortWindow(d *dispatcher) { d.deadline = time.Minute }

// attemptTimeoutOf gives the dispatcher a short per-attempt timeout.
func attemptTimeoutOf(timeout time.Duration) func(*dispatcher) {
	return func(d *dispatcher) { d.client = newHTTPDelivery(timeout) }
}

// attemptOffsets returns when each attempt of a delivery that never succeeds
// happens, counted from the first one, for a backoff and a retry window. It
// is written from the contract, not from the dispatcher: wait backoff(n)
// after attempt n, and give up when the next attempt would fall outside the
// window.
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

// readLog returns every record of the current deliveries.jsonl in file order
// (oldest first), read straight from the file.
func readLog(t *testing.T, dir string) []DeliveryAttempt {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read log: %v", err)
	}
	recs, _ := parseDeliveries(b, func(DeliveryAttempt) bool { return true })
	return recs
}

// byDelivery groups the records of the current log by delivery id, each
// delivery's attempts in file order.
func byDelivery(t *testing.T, dir string) map[string][]DeliveryAttempt {
	t.Helper()
	out := map[string][]DeliveryAttempt{}
	for _, rec := range readLog(t, dir) {
		out[rec.ID] = append(out[rec.ID], rec)
	}
	return out
}

// received is one request a countingServer got.
type received struct {
	body        string
	signature   string
	contentType string
}

// countingServer answers with its status and records the requests. It
// tracks how many requests it serves at once.
type countingServer struct {
	status  atomic.Int32
	hold    time.Duration // how long each answer takes
	mu      sync.Mutex
	reqs    []received
	active  atomic.Int32
	maxSeen atomic.Int32
}

func newCountingServer(status int) *countingServer {
	s := &countingServer{}
	s.status.Store(int32(status))
	return s
}

func (s *countingServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := s.active.Add(1)
		defer s.active.Add(-1)
		for {
			seen := s.maxSeen.Load()
			if now <= seen || s.maxSeen.CompareAndSwap(seen, now) {
				break
			}
		}
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, received{
			body:        string(b),
			signature:   r.Header.Get(SignatureHeader),
			contentType: r.Header.Get("Content-Type"),
		})
		s.mu.Unlock()
		if s.hold > 0 {
			time.Sleep(s.hold)
		}
		w.WriteHeader(int(s.status.Load()))
		// A body the hub must never copy anywhere.
		fmt.Fprint(w, "RESPONSE-BODY-MARKER")
	})
}

func (s *countingServer) requests() []received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]received(nil), s.reqs...)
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
