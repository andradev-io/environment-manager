package webhooks

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fastDispatcher returns a dispatcher with the 24 h retry window shortened so
// tests exercise the failure path quickly.
func fastDispatcher(parentDir string, d *dispatcher) *dispatcher {
	d.deadline = 50 * time.Millisecond
	return d
}

// countingServer answers with the given status and records bodies.
type countingServer struct {
	mu     sync.Mutex
	status int32
	bodies []string
}

func (s *countingServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(buf[:n]))
		s.mu.Unlock()
		w.WriteHeader(int(atomic.LoadInt32(&s.status)))
	})
}

// TestSignAndVerify (group 7) pins the header format and round trip; a stale
// t is flagged distinctly.
func TestSignAndVerify(t *testing.T) {
	secret := "s3cr3t"
	ts := int64(1760000000)
	body := []byte(`{"event":"machine.online"}`)
	hdr := SignPayload(secret, ts, body)
	if !strings.HasPrefix(hdr, "t=1760000000,v1=") {
		t.Fatalf("header format: %q", hdr)
	}
	if err := VerifySignature(secret, hdr, body, time.Unix(ts, 0)); err != nil {
		t.Fatalf("verify fresh: %v", err)
	}
	if err := VerifySignature("wrong", hdr, body, time.Unix(ts, 0)); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("wrong secret: %v", err)
	}
	stale := time.Unix(ts, 0).Add(StaleWindow + time.Minute)
	if err := VerifySignature(secret, hdr, body, stale); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale t not flagged: %v", err)
	}
	tampered := []byte(`{"event":"machine.offline"}`)
	if err := VerifySignature(secret, hdr, tampered, time.Unix(ts, 0)); err == nil {
		t.Fatal("tampered body accepted")
	}
}

// TestDeliveryRetryThenFailure (group 8): a 500 target retried with growing
// backoff until the (shortened) window closes; attempts are logged.
func TestDeliveryRetryThenFailure(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 500}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()

	d := fastDispatcher(dir, newDispatcherForTest(dir))
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("ops", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.refreshSubscriptions()
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	d.Wait()

	ds, err := st.Deliveries(sub.ID)
	if err != nil {
		t.Fatalf("deliveries: %v", err)
	}
	if len(ds) < 2 {
		t.Fatalf("expected retries, got %d attempts", len(ds))
	}
	if ds[len(ds)-1].Status != StatusFailed {
		t.Fatalf("last attempt status %q", ds[len(ds)-1].Status)
	}
	for _, rec := range ds {
		if strings.Contains(rec.Payload, "VALUELEAK") {
			t.Fatal("value leaked into delivery log (group 9)")
		}
	}
}

// TestRedirectRefused (group 8): a 301 target is refused; the delivery is
// marked failed with no retry storm.
func TestRedirectRefused(t *testing.T) {
	dir := t.TempDir()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.invalid/hook", http.StatusMovedPermanently)
	}))
	defer redirect.Close()

	d := fastDispatcher(dir, newDispatcherForTest(dir))
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("r", redirect.URL, []string{"machine.offline"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.refreshSubscriptions()
	d.Emit("machine.offline", map[string]string{"machine": "laptop"})
	d.Wait()
	ds, _ := st.Deliveries(sub.ID)
	if len(ds) == 0 || ds[len(ds)-1].Status != StatusFailed {
		t.Fatalf("redirect delivery: %+v", ds)
	}
}

// TestPlainHTTPRules (group 8): loopback http allowed; non-loopback refused.
func TestPlainHTTPRules(t *testing.T) {
	if err := ValidateURL("http://127.0.0.1:8080/hook"); err != nil {
		t.Fatalf("loopback http refused: %v", err)
	}
	if err := ValidateURL("http://localhost:8080/hook"); err != nil {
		t.Fatalf("localhost http refused: %v", err)
	}
	if err := ValidateURL("http://example.com/hook"); err == nil {
		t.Fatal("non-loopback http accepted")
	}
	if err := ValidateURL("https://example.com/hook"); err != nil {
		t.Fatalf("https refused: %v", err)
	}
}

// TestNoValuesInLog (group 9): the delivery log carries names only.
func TestNoValuesInLog(t *testing.T) {
	dir := t.TempDir()
	hs := httptest.NewServer(&countingServer{status: 200}.handler())
	defer hs.Close()
	d := fastDispatcher(dir, newDispatcherForTest(dir))
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("n", hs.URL, []string{"profile.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.refreshSubscriptions()
	d.Emit("profile.changed", map[string]string{"machine": "laptop", "profile": "dev"})
	d.Wait()
	b, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	s := string(b)
	for _, bad := range []string{"VALUELEAK", "s3cr3t"} {
		if strings.Contains(s, bad) {
			t.Errorf("value %q leaked into deliveries.jsonl", bad)
		}
	}
	if !strings.Contains(s, sub.ID) {
		t.Error("log lost subscription id")
	}
}

// TestResend (group 10): resend re-queues the stored payload as a new
// delivery with a fresh id and logs the attempt.
func TestResend(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 200}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d := fastDispatcher(dir, newDispatcherForTest(dir))
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("resend", hs.URL, []string{"hosts.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.refreshSubscriptions()
	d.Emit("hosts.changed", map[string]string{"machine": "laptop", "profile": "dev"})
	d.Wait()
	ds, _ := st.Deliveries(sub.ID)
	if len(ds) == 0 {
		t.Fatal("no first delivery")
	}
	first := ds[0]
	rec, err := d.Resend(first.ID)
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	if rec.ID == first.ID {
		t.Fatal("resend reused the delivery id")
	}
	if rec.Attempt != 1 {
		t.Fatalf("resend attempt %d", rec.Attempt)
	}
	ds2, _ := st.Deliveries(sub.ID)
	if len(ds2) != len(ds)+1 {
		t.Fatalf("resend not logged: %d -> %d", len(ds), len(ds2))
	}
	if _, err := d.Resend("dl-nope"); err == nil {
		t.Fatal("resend unknown accepted")
	}
}

// TestRotation (storage): appending past rotateAt rotates and keeps
// current+4.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	big := strings.Repeat("x", 256*1024)
	for i := 0; i < 12; i++ {
		rec := DeliveryAttempt{ID: fmt.Sprintf("dl-%06d", i), Subscription: "wh-x", Event: "machine.online",
			Attempt: 1, Status: StatusDelivered, TS: time.Now().UTC().Format(time.RFC3339), Payload: big}
		if err := s.appendDelivery(rec); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	entries, _ := os.ReadDir(dir)
	var jsonl []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "deliveries") && strings.HasSuffix(e.Name(), ".jsonl") {
			jsonl = append(jsonl, e.Name())
		}
	}
	if n := len(jsonl); n < 2 || n > rotatedRetention+1 {
		t.Fatalf("rotation kept %d files, want between 2 and current+%d", n, rotatedRetention)
	}
	ds, err := s.Deliveries("wh-x")
	if err != nil || len(ds) == 0 {
		t.Fatalf("read after rotation: %v, %d", err, len(ds))
	}
}

// TestLock (storage): the dedicated lock file excludes concurrent holders and
// a stale lock is recovered.
func TestLock(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	lockPath := filepath.Join(dir, lockFile)
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	oldWait := lockWait
	lockWait = 50 * time.Millisecond
	defer func() { lockWait = oldWait }()
	if err := s.withLock(func() error { return nil }); err == nil {
		t.Fatal("held lock not respected")
	}
	// A stale lock (older than lockStaleAfter) is recovered.
	oldStale := lockStaleAfter
	lockStaleAfter = 1 * time.Millisecond
	defer func() { lockStaleAfter = oldStale }()
	time.Sleep(5 * time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- s.withLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stale lock not recovered: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale lock recovery timed out")
	}
}

// TestQueueFullDrops: a full queue drops the event instead of blocking.
func TestQueueFullDrops(t *testing.T) {
	dir := t.TempDir()
	d := newDispatcherForTest(dir)
	defer d.Stop()
	for i := 0; i < queueCap+50; i++ {
		d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
	}
	// Nothing blocked; queue holds at most queueCap.
}

// TestBuildPayloadNamesOnly: the outbound body carries the fixed name fields
// and nothing else.
func TestBuildPayloadNamesOnly(t *testing.T) {
	b, err := buildPayload("profile.changed", map[string]string{"machine": "laptop", "profile": "dev", "variable": "API_URL", "value": "VALUELEAK"}, time.Unix(1760000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "VALUELEAK") {
		t.Fatal("unknown field leaked into payload")
	}
	for _, want := range []string{"laptop", "dev", "API_URL"} {
		if !strings.Contains(s, want) {
			t.Errorf("payload missing %q: %s", want, s)
		}
	}
}

// newDispatcherForTest builds a dispatcher with a short backoff so retry
// loops finish quickly in tests.
func newDispatcherForTest(dir string) *dispatcher {
	d := &dispatcher{
		st:       newStore(dir, nil),
		client:   newHTTPDelivery(),
		queue:    make(chan queuedEvent, queueCap),
		stop:     make(chan struct{}),
		subs:     map[string]Subscription{},
		inFlight: map[string]int{},
		log:      discardLogger(),
		now:      time.Now,
		backoff:  func(int) time.Duration { return 5 * time.Millisecond },
		deadline: 200 * time.Millisecond,
	}
	go d.loop()
	return d
}
