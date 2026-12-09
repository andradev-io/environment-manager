package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

// received is one request a countingServer got.
type received struct {
	body        string
	signature   string
	contentType string
}

// countingServer answers with the given status and records bodies.
type countingServer struct {
	mu     sync.Mutex
	status int32
	bodies []string
	reqs   []received
}

func (s *countingServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.reqs = append(s.reqs, received{
			body:        string(b),
			signature:   r.Header.Get(SignatureHeader),
			contentType: r.Header.Get("Content-Type"),
		})
		s.mu.Unlock()
		w.WriteHeader(int(atomic.LoadInt32(&s.status)))
	})
}

func (s *countingServer) requests() []received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]received(nil), s.reqs...)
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
	// The contract, computed here the way a receiver would: HMAC-SHA256 with
	// the secret as key over t + "." + the raw body, in hex.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(`1760000000.{"event":"machine.online"}`))
	if want := "t=1760000000,v1=" + hex.EncodeToString(mac.Sum(nil)); hdr != want {
		t.Fatalf("signature:\n got %s\nwant %s", hdr, want)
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
	early := time.Unix(ts, 0).Add(-StaleWindow - time.Minute)
	if err := VerifySignature(secret, hdr, body, early); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("t from the future not flagged: %v", err)
	}
	tampered := []byte(`{"event":"machine.offline"}`)
	if err := VerifySignature(secret, hdr, tampered, time.Unix(ts, 0)); err == nil {
		t.Fatal("tampered body accepted")
	}
	for _, bad := range []string{"", "t=1760000000", "v1=abcd", "garbage", "t=x,v1=abcd"} {
		if err := VerifySignature(secret, bad, body, time.Unix(ts, 0)); err == nil {
			t.Errorf("malformed header %q accepted", bad)
		}
	}
}

// TestDeliverySigned (group 7): the header the target really receives parses
// and verifies with the subscription secret over the raw body it got.
func TestDeliverySigned(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 204}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, clock := newClockedDispatcherForTest(dir)
	defer d.Stop()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("signed", hs.URL, []string{"profile.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("profile.changed", map[string]string{"machine": "laptop", "profile": "dev", "variable": "API_URL"})
	d.Wait()

	reqs := srv.requests()
	if len(reqs) != 1 {
		t.Fatalf("target got %d requests, want 1", len(reqs))
	}
	got := reqs[0]
	if got.contentType != "application/json" {
		t.Errorf("content type %q", got.contentType)
	}
	if err := VerifySignature(secret, got.signature, []byte(got.body), clock.Now()); err != nil {
		t.Fatalf("received signature %q does not verify: %v", got.signature, err)
	}
	if err := VerifySignature(secret+"x", got.signature, []byte(got.body), clock.Now()); err == nil {
		t.Fatal("received signature verifies with another secret")
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatalf("body is not a JSON object of strings: %v: %s", err, got.body)
	}
	want := map[string]string{
		"event": "profile.changed", "ts": clock.Now().Format(time.RFC3339),
		"machine": "laptop", "profile": "dev", "variable": "API_URL",
	}
	if fmt.Sprint(body) != fmt.Sprint(want) {
		t.Errorf("body:\n got %v\nwant %v", body, want)
	}
	ds, err := st.Deliveries(sub.ID)
	if err != nil || len(ds) != 1 {
		t.Fatalf("deliveries: %v, %d", err, len(ds))
	}
	if ds[0].Status != StatusDelivered || ds[0].HTTPStatus != 204 || ds[0].Attempt != 1 || ds[0].NextRetryAt != "" {
		t.Errorf("record: %+v", ds[0])
	}
	if ds[0].Payload != got.body {
		t.Errorf("logged payload differs from the delivered body:\n log %s\nsent %s", ds[0].Payload, got.body)
	}
	if !strings.HasPrefix(ds[0].ID, "dl-") || ds[0].Event != "profile.changed" || ds[0].Subscription != sub.ID {
		t.Errorf("record identity: %+v", ds[0])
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
	// On the test clock the chain is exact: one attempt per backoff step
	// until the next one would fall outside the window.
	if want := len(attemptOffsets(d.backoff, d.deadline)); len(ds) != want {
		t.Fatalf("got %d attempts, want %d", len(ds), want)
	}
	if got := len(srv.requests()); got != len(ds) {
		t.Fatalf("target got %d requests, the log has %d attempts", got, len(ds))
	}
	for i, rec := range ds {
		if rec.ID != ds[0].ID || rec.Attempt != i+1 || rec.HTTPStatus != 500 || rec.Payload != ds[0].Payload {
			t.Errorf("attempt %d: %+v", i+1, rec)
		}
		last := i == len(ds)-1
		switch {
		case !last && (rec.Status != StatusPending || rec.NextRetryAt == ""):
			t.Errorf("attempt %d is followed by a retry, want pending with a retry time: %+v", i+1, rec)
		case last && rec.NextRetryAt != "":
			t.Errorf("the last attempt promises a retry at %s", rec.NextRetryAt)
		}
	}
}

// TestRetrySchedule (group 8) runs the production schedule on the test clock:
// 10 s, 20 s, ... capped at 5 min, until 24 h after the first attempt, then
// failed.
func TestRetrySchedule(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 503}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()

	d := newDispatcher(dir, discardLogger())
	clock := newFakeClock()
	clock.use(d)
	d.start()
	defer d.Stop()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("schedule", hs.URL, []string{"machine.offline"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	first := clock.Now()
	d.Emit("machine.offline", map[string]string{"machine": "laptop"})
	d.Wait()

	// The contract, spelled out: 10 s doubling to a 5 min cap, 24 h window.
	contract := func(attempt int) time.Duration {
		wait := 10 * time.Second
		for i := 1; i < attempt && wait < 5*time.Minute; i++ {
			wait *= 2
		}
		if wait > 5*time.Minute {
			wait = 5 * time.Minute
		}
		return wait
	}
	offsets := attemptOffsets(contract, 24*time.Hour)
	if head := fmt.Sprint(offsets[:8]); head != "[0s 10s 30s 1m10s 2m30s 5m10s 10m10s 15m10s]" {
		t.Fatalf("test schedule is off: %s", head)
	}
	ds, err := st.Deliveries(sub.ID)
	if err != nil {
		t.Fatalf("deliveries: %v", err)
	}
	if len(ds) != len(offsets) {
		t.Fatalf("got %d attempts, want %d", len(ds), len(offsets))
	}
	for i, rec := range ds {
		at := first.Add(offsets[i])
		if rec.TS != at.Format(time.RFC3339) {
			t.Fatalf("attempt %d at %s, want %s (first + %s)", i+1, rec.TS, at.Format(time.RFC3339), offsets[i])
		}
		if i == len(ds)-1 {
			if rec.Status != StatusFailed || rec.NextRetryAt != "" {
				t.Fatalf("last attempt: %+v", rec)
			}
			continue
		}
		if next := first.Add(offsets[i+1]).Format(time.RFC3339); rec.Status != StatusPending || rec.NextRetryAt != next {
			t.Fatalf("attempt %d: status %q, next retry %q, want pending and %s", i+1, rec.Status, rec.NextRetryAt, next)
		}
	}
	last := offsets[len(offsets)-1]
	if last > 24*time.Hour || last+5*time.Minute <= 24*time.Hour {
		t.Fatalf("last attempt %s after the first: the window is 24 h", last)
	}
	// Every attempt is signed afresh with its own time.
	reqs := srv.requests()
	if len(reqs) != len(ds) {
		t.Fatalf("target got %d requests, the log has %d attempts", len(reqs), len(ds))
	}
	for i, r := range reqs {
		if err := VerifySignature(secret, r.signature, []byte(r.body), first.Add(offsets[i])); err != nil {
			t.Fatalf("attempt %d signature: %v", i+1, err)
		}
	}
}

// TestDefaultBackoff pins the production backoff.
func TestDefaultBackoff(t *testing.T) {
	for attempt, want := range map[int]time.Duration{
		1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: 80 * time.Second,
		5: 160 * time.Second, 6: 5 * time.Minute, 7: 5 * time.Minute, 400: 5 * time.Minute,
	} {
		if got := defaultBackoff(attempt); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempt, got, want)
		}
	}
	if retryWindow != 24*time.Hour || attemptTimeout != 5*time.Second || queueCap != 256 || maxInFlightPerSub != 4 {
		t.Errorf("limits moved: window %s, attempt timeout %s, queue %d, in flight %d", retryWindow, attemptTimeout, queueCap, maxInFlightPerSub)
	}
}

// TestRedirectRefused (group 8): a 301 target is refused; the delivery is
// marked failed with no retry storm.
func TestRedirectRefused(t *testing.T) {
	dir := t.TempDir()
	var followed atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Add(1)
	}))
	defer elsewhere.Close()
	var hits atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		// A loopback target the client could reach, so only the no-redirect
		// rule keeps it away.
		http.Redirect(w, r, elsewhere.URL+"/hook", http.StatusMovedPermanently)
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
	if n := followed.Load(); n != 0 {
		t.Fatalf("the redirect was followed %d times", n)
	}
	// No storm: the redirecting target is retried on the ordinary backoff
	// like any other failing target, never faster.
	if want := len(attemptOffsets(d.backoff, d.deadline)); len(ds) != want || int(hits.Load()) != want {
		t.Fatalf("%d attempts logged, %d requests made, want %d of each", len(ds), hits.Load(), want)
	}
	for _, rec := range ds {
		if rec.Status == StatusDelivered || rec.HTTPStatus != http.StatusMovedPermanently {
			t.Errorf("redirect attempt: %+v", rec)
		}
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
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"http://[::1]:8080/hook", true},
		{"http://127.9.9.9/hook", true},
		{"https://10.0.0.5:8443/hook", true},
		{"http://10.0.0.5/hook", false},
		{"http://192.168.1.10:8080/hook", false},
		{"http://localhost.example.com/hook", false},
		{"http://127.0.0.1.example.com/hook", false},
		{"ftp://127.0.0.1/hook", false},
		{"file:///etc/passwd", false},
		{"//127.0.0.1/hook", false},
		{"127.0.0.1:8080/hook", false},
		{"https://", false},
		{"", false},
	} {
		err := ValidateURL(tc.url)
		if tc.ok && err != nil {
			t.Errorf("%q refused: %v", tc.url, err)
		}
		if !tc.ok && !errors.Is(err, ErrBadURL) {
			t.Errorf("%q: got %v, want ErrBadURL", tc.url, err)
		}
	}
}

// TestPlainHTTPRecheckedAtSend (group 8): the rule holds at send time too,
// whatever subscriptions.json says, and on the resolved address, whatever the
// host name says. Nothing here opens a connection.
func TestPlainHTTPRecheckedAtSend(t *testing.T) {
	// 192.0.2.1 is TEST-NET-1; the send must stop before any dial.
	code, err := newHTTPDelivery().send(context.Background(), "http://192.0.2.1/hook", "secret", time.Now().Unix(), []byte(`{}`))
	if !errors.Is(err, ErrBadURL) || code != 0 {
		t.Fatalf("non-loopback http at send time: code %d, err %v", code, err)
	}
	for addr, ok := range map[string]bool{
		"127.0.0.1:8080":        true,
		"127.200.3.4:80":        true,
		"[::1]:8080":            true,
		"[::ffff:127.0.0.1]:80": true,
		"192.0.2.1:80":          false,
		"10.0.0.5:8080":         false,
		"[2001:db8::1]:80":      false,
		"[::ffff:192.0.2.1]:80": false,
		"0.0.0.0:80":            false,
		"localhost:80":          false, // the dialer hands over addresses, never names
		"":                      false,
	} {
		err := loopbackOnly("tcp", addr, nil)
		if ok && err != nil {
			t.Errorf("dial to %q refused: %v", addr, err)
		}
		if !ok && !errors.Is(err, ErrBadURL) {
			t.Errorf("dial to %q: got %v, want ErrBadURL", addr, err)
		}
	}
}

// TestNoValuesInLog (group 9): the delivery log carries names only.
func TestNoValuesInLog(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 200}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d := fastDispatcher(dir, newDispatcherForTest(dir))
	defer d.Stop()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("n", hs.URL, []string{"profile.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.refreshSubscriptions()
	// A careless emit point that passes a value: the field is not one the
	// payload knows, so it must go nowhere.
	d.Emit("profile.changed", map[string]string{"machine": "laptop", "profile": "dev", "value": "VALUELEAK", "s3cr3t": "s3cr3t"})
	d.Wait()
	b, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	s := string(b)
	for _, bad := range []string{"VALUELEAK", "s3cr3t", secret} {
		if strings.Contains(s, bad) {
			t.Errorf("value %q leaked into deliveries.jsonl", bad)
		}
	}
	if !strings.Contains(s, sub.ID) {
		t.Error("log lost subscription id")
	}
	reqs := srv.requests()
	if len(reqs) != 1 {
		t.Fatalf("target got %d requests, want 1", len(reqs))
	}
	for _, bad := range []string{"VALUELEAK", "s3cr3t", secret} {
		if strings.Contains(reqs[0].body, bad) {
			t.Errorf("value %q leaked into the delivered body", bad)
		}
	}
	for _, want := range []string{"laptop", "dev"} {
		if !strings.Contains(s, want) || !strings.Contains(reqs[0].body, want) {
			t.Errorf("name %q missing from the log or the body", want)
		}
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
	if rec.Status != StatusDelivered || rec.Payload != first.Payload || ds2[len(ds2)-1] != rec {
		t.Fatalf("resent record %+v, logged %+v", rec, ds2[len(ds2)-1])
	}
}

// TestStoreResend (group 10) covers the resend the panel and the API reach:
// Store.Resend, one synchronous attempt of the stored payload under a fresh
// signature.
func TestStoreResend(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 500}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("resend", hs.URL, []string{"hosts.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// A delivery from yesterday that ran out of retries.
	payload := `{"event":"hosts.changed","ts":"2026-12-01T10:00:00Z","machine":"laptop","profile":"dev"}`
	old := DeliveryAttempt{ID: "dl-000001", Subscription: sub.ID, Event: "hosts.changed", Attempt: 7,
		Status: StatusFailed, HTTPStatus: 500, TS: "2026-12-01T10:00:00Z", Payload: payload}
	if err := st.s.appendDelivery(old); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// The target is still down: the resend is failed at once, no retry.
	rec, err := st.Resend(old.ID)
	if err != nil {
		t.Fatalf("resend to a failing target: %v", err)
	}
	if rec.Status != StatusFailed || rec.HTTPStatus != 500 || rec.NextRetryAt != "" || rec.Attempt != 1 || rec.ID == old.ID {
		t.Fatalf("failed resend record: %+v", rec)
	}

	// The target is back.
	atomic.StoreInt32(&srv.status, 200)
	rec, err = st.Resend(old.ID)
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	if rec.Status != StatusDelivered || rec.HTTPStatus != 200 || rec.Attempt != 1 || rec.ID == old.ID ||
		rec.Subscription != sub.ID || rec.Event != old.Event || rec.Payload != payload {
		t.Fatalf("resend record: %+v", rec)
	}
	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("target got %d requests, want 2 (one per resend, no retry)", len(reqs))
	}
	for _, r := range reqs {
		if r.body != payload {
			t.Errorf("resent body differs from the stored payload: %s", r.body)
		}
		// Fresh: it verifies against the clock of now, not of the old attempt.
		if err := VerifySignature(secret, r.signature, []byte(r.body), time.Now()); err != nil {
			t.Errorf("resent signature: %v", err)
		}
	}
	ds, err := st.Deliveries(sub.ID)
	if err != nil || len(ds) != 3 {
		t.Fatalf("log after two resends: %v, %d records", err, len(ds))
	}
	if ds[0] != old || ds[2] != rec {
		t.Errorf("log: %+v", ds)
	}

	if _, err := st.Resend("dl-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend of an unknown delivery: %v", err)
	}
	if err := st.RemoveSubscription(sub.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := st.Resend(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend to a removed subscription: %v", err)
	}
	if got := len(srv.requests()); got != 2 {
		t.Fatalf("a refused resend still reached the target (%d requests)", got)
	}
}

// TestRotation (storage): appending past rotateAt rotates and keeps
// current+4.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	// Deliveries lists a known subscription only.
	sub, _, err := s.AddSubscription("rot", "https://example.com/hook", []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// Three records of this size fit under rotateAt, a fourth does not: 20
	// appends rotate six times, two more than are kept.
	const records = 20
	big := strings.Repeat("x", 256*1024)
	for i := 0; i < records; i++ {
		rec := DeliveryAttempt{ID: fmt.Sprintf("dl-%06d", i), Subscription: sub.ID, Event: "machine.online",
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
	ds, err := s.Deliveries(sub.ID)
	if err != nil || len(ds) == 0 {
		t.Fatalf("read after rotation: %v, %d", err, len(ds))
	}
	if n := len(jsonl); n != rotatedRetention+1 {
		t.Fatalf("rotation kept %d files %v, want exactly current+%d", n, jsonl, rotatedRetention)
	}
	// The newest record is always in the current file (what a listing shows
	// and a resend looks up), and no file grew past the limit.
	if got := ds[len(ds)-1].ID; got != fmt.Sprintf("dl-%06d", records-1) {
		t.Fatalf("newest record in the current file is %s", got)
	}
	if _, err := s.findDelivery(fmt.Sprintf("dl-%06d", records-1)); err != nil {
		t.Fatalf("newest delivery not found after rotation: %v", err)
	}
	var kept []string
	for _, name := range jsonl {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() > rotateAt {
			t.Errorf("%s is %d bytes, over the %d limit", name, fi.Size(), rotateAt)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, fi.Mode().Perm())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range parseDeliveries(b, func(DeliveryAttempt) bool { return true }) {
			kept = append(kept, rec.ID)
		}
	}
	// What is left on disk is the newest run of records, none lost between
	// files: only whole old files were dropped.
	if len(kept) == 0 || len(kept) >= records {
		t.Fatalf("%d of %d records left on disk", len(kept), records)
	}
	seen := map[string]bool{}
	for _, id := range kept {
		seen[id] = true
	}
	for i := records - len(kept); i < records; i++ {
		if id := fmt.Sprintf("dl-%06d", i); !seen[id] {
			t.Errorf("record %s is missing from the kept files", id)
		}
	}
	if seen["dl-000000"] {
		t.Error("the oldest record survived: old rotated files are not trimmed")
	}
}

// TestLogSkipsTornLine (storage): a line cut short by a crash hides neither
// the records around it nor the ones appended after it.
func TestLogSkipsTornLine(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	sub, _, err := s.AddSubscription("torn", "https://example.com/hook", []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	rec := DeliveryAttempt{ID: "dl-000001", Subscription: sub.ID, Event: "machine.online", Attempt: 1, Status: StatusDelivered, TS: "2026-12-01T10:00:00Z", Payload: "{}"}
	if err := s.appendDelivery(rec); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, deliveriesFile), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"dl-000002","subscription":"` + sub.ID + `","eve` + "\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rec.ID = "dl-000003"
	if err := s.appendDelivery(rec); err != nil {
		t.Fatal(err)
	}
	ds, err := s.Deliveries(sub.ID)
	if err != nil {
		t.Fatalf("deliveries with a torn line: %v", err)
	}
	if len(ds) != 2 || ds[0].ID != "dl-000001" || ds[1].ID != "dl-000003" {
		t.Fatalf("records around the torn line: %+v", ds)
	}
}

// TestSubscriptionStore (storage): create validates, the secret is random
// and returned once, the file is private, remove and the delivery listing
// know which subscriptions exist.
func TestSubscriptionStore(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	subs, err := st.ListSubscriptions()
	if err != nil || subs == nil || len(subs) != 0 {
		t.Fatalf("empty store lists %v, %v (want an empty list, not nil)", subs, err)
	}
	for _, tc := range []struct {
		why    string
		name   string
		url    string
		events []string
		want   error
	}{
		{"no name", "  ", "https://example.com/h", []string{"machine.online"}, nil},
		{"no events", "a", "https://example.com/h", nil, ErrNoEvents},
		{"unknown event", "a", "https://example.com/h", []string{"machine.exploded"}, ErrBadEvent},
		{"duplicate event", "a", "https://example.com/h", []string{"machine.online", "machine.online"}, ErrBadEvent},
		{"plain http", "a", "http://example.com/h", []string{"machine.online"}, ErrBadURL},
		{"no scheme", "a", "example.com/h", []string{"machine.online"}, ErrBadURL},
	} {
		_, secret, err := st.AddSubscription(tc.name, tc.url, tc.events)
		if err == nil || secret != "" || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s: err %v, secret %q", tc.why, err, secret)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, subsFile)); !os.IsNotExist(err) {
		t.Fatalf("a refused subscription left a file: %v", err)
	}

	// Every event of the vocabulary may be subscribed, the reserved ones too.
	a, secretA, err := st.AddSubscription("all", "https://example.com/a", Events)
	if err != nil {
		t.Fatalf("add with every event: %v", err)
	}
	b, secretB, err := st.AddSubscription("local", "http://127.0.0.1:9/b", []string{"admin.login_failed"})
	if err != nil {
		t.Fatalf("add loopback: %v", err)
	}
	for _, s := range []string{secretA, secretB} {
		if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
			t.Errorf("secret %q is not 64 hex chars", s)
		}
	}
	if secretA == secretB || a.ID == b.ID || !strings.HasPrefix(a.ID, "wh-") || a.Secret != secretA {
		t.Errorf("ids and secrets: %q %q", a.ID, b.ID)
	}
	if a.CreatedAt.IsZero() || a.CreatedAt.Location() != time.UTC {
		t.Errorf("createdAt %v", a.CreatedAt)
	}
	subs, err = st.ListSubscriptions()
	if err != nil || len(subs) != 2 || subs[0].ID != a.ID || subs[1].ID != b.ID || subs[1].Secret != secretB {
		t.Fatalf("list: %v, %+v", err, subs)
	}
	if len(subs[0].Events) != len(Events) || subs[0].URL != "https://example.com/a" || subs[0].Name != "all" || !subs[0].CreatedAt.Equal(a.CreatedAt) {
		t.Errorf("stored subscription: %+v", subs[0])
	}

	// The file holds the fields of the contract and is private.
	raw, err := os.ReadFile(filepath.Join(dir, subsFile))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk []map[string]any
	if err := json.Unmarshal(raw, &onDisk); err != nil || len(onDisk) != 2 {
		t.Fatalf("subscriptions.json: %v: %s", err, raw)
	}
	for _, key := range []string{"id", "name", "url", "events", "secret", "createdAt"} {
		if _, ok := onDisk[0][key]; !ok {
			t.Errorf("subscriptions.json has no %q field", key)
		}
	}
	if len(onDisk[0]) != 6 {
		t.Errorf("subscriptions.json fields: %v", onDisk[0])
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, subsFile))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("subscriptions.json mode %v, want 0600", fi.Mode().Perm())
		}
	}

	if ds, err := st.Deliveries(a.ID); err != nil || ds == nil || len(ds) != 0 {
		t.Fatalf("deliveries of a fresh subscription: %v, %v", ds, err)
	}
	if _, err := st.Deliveries("wh-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deliveries of an unknown subscription: %v", err)
	}
	if err := st.RemoveSubscription("wh-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove unknown: %v", err)
	}
	if err := st.RemoveSubscription(a.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	subs, err = st.ListSubscriptions()
	if err != nil || len(subs) != 1 || subs[0].ID != b.ID {
		t.Fatalf("list after remove: %v, %+v", err, subs)
	}
	if _, err := st.Deliveries(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deliveries of a removed subscription: %v", err)
	}
	// Nothing but the storage file is left behind: no lock, no temp file.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != subsFile {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}

// TestDeliveryLogFile (storage): one JSON line per attempt with the fields
// of the contract, in a private file.
func TestDeliveryLogFile(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	recs := []DeliveryAttempt{
		{ID: "dl-000001", Subscription: "wh-1", Event: "machine.online", Attempt: 1, Status: StatusPending, HTTPStatus: 500, NextRetryAt: "2026-12-01T10:00:10Z", TS: "2026-12-01T10:00:00Z", Payload: `{"event":"machine.online"}`},
		{ID: "dl-000001", Subscription: "wh-1", Event: "machine.online", Attempt: 2, Status: StatusDelivered, HTTPStatus: 200, TS: "2026-12-01T10:00:10Z", Payload: `{"event":"machine.online"}`},
	}
	for _, rec := range recs {
		if err := s.appendDelivery(rec); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(recs) {
		t.Fatalf("%d lines for %d attempts: %s", len(lines), len(recs), raw)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 1: %v", err)
	}
	for _, key := range []string{"id", "subscription", "event", "attempt", "status", "httpStatus", "nextRetryAt", "ts", "payload"} {
		if _, ok := first[key]; !ok {
			t.Errorf("record has no %q field: %s", key, lines[0])
		}
	}
	if len(first) != 9 {
		t.Errorf("record fields: %v", first)
	}
	if got := readLog(t, dir); len(got) != 2 || got[0] != recs[0] || got[1] != recs[1] {
		t.Errorf("round trip: %+v", got)
	}
	// findDelivery answers with the latest record of the delivery.
	if got, err := s.findDelivery("dl-000001"); err != nil || got != recs[1] {
		t.Errorf("findDelivery: %+v, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, deliveriesFile))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("deliveries.jsonl mode %v, want 0600", fi.Mode().Perm())
		}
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
	ran := false
	if err := s.withLock(func() error { ran = true; return nil }); err == nil {
		t.Fatal("held lock not respected")
	}
	if ran {
		t.Fatal("the function ran without the lock")
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("a waiter that gave up removed the holder's lock: %v", err)
	}
	// A stale lock (older than lockStaleAfter) is recovered.
	oldStale := lockStaleAfter
	lockStaleAfter = 1 * time.Millisecond
	defer func() { lockStaleAfter = oldStale }()
	// Age the lock file itself, so no wait depends on the clock's step.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, past, past); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.withLock(func() error { ran = true; return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stale lock not recovered: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale lock recovery timed out")
	}
	if !ran {
		t.Fatal("the function did not run under the recovered lock")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("the lock was not released: %v", err)
	}
}

// TestLockExcludes (storage): holders of the lock never overlap, across
// store handles on one directory (the hub, the panel and the CLI each open
// their own).
func TestLockExcludes(t *testing.T) {
	dir := t.TempDir()
	var inside, overlaps atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := newStore(dir, nil)
			for j := 0; j < 5; j++ {
				err := s.withLock(func() error {
					if inside.Add(1) != 1 {
						overlaps.Add(1)
					}
					runtime.Gosched()
					inside.Add(-1)
					return nil
				})
				if err != nil {
					t.Errorf("lock: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if n := overlaps.Load(); n != 0 {
		t.Fatalf("%d holders overlapped", n)
	}
}

// TestQueueFullDrops: a full queue drops the event instead of blocking.
func TestQueueFullDrops(t *testing.T) {
	dir := t.TempDir()
	var logs logBuffer
	// Not started yet: nothing takes events off the queue, so it fills.
	d := newDispatcher(dir, logs.logger())
	defer d.Stop()
	const extra = 50
	within(t, 10*time.Second, "emitting into a full queue", func() {
		for i := 0; i < queueCap+extra; i++ {
			d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
		}
	})
	// Nothing blocked; queue holds at most queueCap.
	if got := len(d.queue); got != queueCap {
		t.Fatalf("queue holds %d events, want %d", got, queueCap)
	}
	if got := logs.count("queue is full; dropped event machine.online"); got != extra {
		t.Fatalf("%d drops logged, want %d", got, extra)
	}
	// With no subscription every queued event is dispatched to nobody.
	d.start()
	within(t, 20*time.Second, "draining the queue", d.Wait)
	if got := len(d.queue); got != 0 {
		t.Fatalf("%d events left in the queue", got)
	}
	if got := len(readLog(t, dir)); got != 0 {
		t.Fatalf("%d deliveries logged with no subscription", got)
	}
}

// TestFanOut: every subscription that lists the event gets its own delivery,
// and only those.
func TestFanOut(t *testing.T) {
	dir := t.TempDir()
	one, two, other := &countingServer{status: 200}, &countingServer{status: 200}, &countingServer{status: 200}
	st := NewStore(dir)
	d, _ := newClockedDispatcherForTest(dir)
	defer d.Stop()
	ids := map[*countingServer]string{}
	for srv, events := range map[*countingServer][]string{
		one:   {"machine.online", "machine.offline"},
		two:   {"profile.changed", "machine.online"},
		other: {"machine.offline"},
	} {
		hs := httptest.NewServer(srv.handler())
		defer hs.Close()
		sub, _, err := st.AddSubscription("fan", hs.URL, events)
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		ids[srv] = sub.ID
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	d.Emit("hosts.changed", map[string]string{"machine": "laptop"}) // nobody listens
	d.Wait()
	for srv, want := range map[*countingServer]int{one: 1, two: 1, other: 0} {
		if got := len(srv.requests()); got != want {
			t.Errorf("subscription %s got %d requests, want %d", ids[srv], got, want)
		}
		ds, err := st.Deliveries(ids[srv])
		if err != nil || len(ds) != want {
			t.Errorf("subscription %s has %d deliveries (%v), want %d", ids[srv], len(ds), err, want)
		}
	}
	all := readLog(t, dir)
	if len(all) != 2 || all[0].ID == all[1].ID || all[0].Payload != all[1].Payload {
		t.Fatalf("log: %+v", all)
	}
}

// TestInFlightCap: at most maxInFlightPerSub deliveries run per subscription;
// what comes on top is dropped and logged, and another subscription is not
// held back.
func TestInFlightCap(t *testing.T) {
	dir := t.TempDir()
	arrived := make(chan struct{}, 64)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	defer slow.Close()
	quick := &countingServer{status: 200}
	quickSrv := httptest.NewServer(quick.handler())
	defer quickSrv.Close()
	released := false
	defer func() {
		if !released {
			close(release) // let the handlers go, or slow.Close waits forever
		}
	}()

	var logs logBuffer
	d := newDispatcher(dir, logs.logger())
	clock := newFakeClock()
	clock.use(d)
	d.start()
	defer d.Stop()
	st := NewStore(dir)
	slowSub, _, err := st.AddSubscription("slow", slow.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	quickSub, _, err := st.AddSubscription("quick", quickSrv.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	const extra = 3
	for i := 0; i < maxInFlightPerSub+extra; i++ {
		d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
	}
	for i := 0; i < maxInFlightPerSub; i++ {
		select {
		case <-arrived:
		case <-time.After(20 * time.Second):
			t.Fatalf("only %d deliveries reached the slow target", i)
		}
	}
	// Every event is accounted for once the drops are logged: the dispatcher
	// handles events in order and these are the last ones.
	waitFor(t, "the drops", func() bool {
		return logs.count("subscription slow has too many in-flight deliveries; dropped event machine.online") == extra
	})
	waitFor(t, "the quick subscription", func() bool { return len(quick.requests()) == maxInFlightPerSub+extra })
	if n := len(arrived); n != 0 {
		t.Fatalf("%d deliveries over the cap reached the slow target", n)
	}
	d.mu.Lock()
	running := d.inFlight[slowSub.ID]
	d.mu.Unlock()
	if running != maxInFlightPerSub {
		t.Fatalf("%d deliveries in flight, want %d", running, maxInFlightPerSub)
	}
	released = true
	close(release)
	d.Wait()
	ds, err := st.Deliveries(slowSub.ID)
	if err != nil || len(ds) != maxInFlightPerSub {
		t.Fatalf("slow subscription: %d deliveries (%v), want %d", len(ds), err, maxInFlightPerSub)
	}
	for _, rec := range ds {
		if rec.Status != StatusDelivered {
			t.Errorf("slow delivery: %+v", rec)
		}
	}
	if ds, err := st.Deliveries(quickSub.ID); err != nil || len(ds) != maxInFlightPerSub+extra {
		t.Fatalf("quick subscription: %d deliveries (%v), want %d", len(ds), err, maxInFlightPerSub+extra)
	}
	// The slots are free again.
	d.mu.Lock()
	left := len(d.inFlight)
	d.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d subscriptions still hold a slot", left)
	}
	d.Emit("machine.online", map[string]string{"machine": "again"})
	d.Wait()
	if ds, _ := st.Deliveries(slowSub.ID); len(ds) != maxInFlightPerSub+1 {
		t.Fatalf("after the slots were freed: %d deliveries", len(ds))
	}
}

// TestRemovedSubscriptionStopsRetries: a delivery waiting for its next retry
// gives up when its subscription is removed meanwhile.
func TestRemovedSubscriptionStopsRetries(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 500}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	var logs logBuffer
	d := newDispatcher(dir, logs.logger())
	clock := newFakeClock()
	clock.use(d)
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("gone", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// The subscription is removed during the second wait.
	waits := 0
	d.sleep = func(ctx context.Context, dur time.Duration) bool {
		if waits++; waits == 2 {
			if err := st.RemoveSubscription(sub.ID); err != nil {
				t.Errorf("remove: %v", err)
			}
		}
		return clock.sleep(ctx, dur)
	}
	d.start()
	defer d.Stop()
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	d.Wait()
	if got := len(srv.requests()); got != 2 {
		t.Fatalf("target got %d requests, want 2 (none after the removal)", got)
	}
	recs := readLog(t, dir)
	if len(recs) != 2 || recs[1].Attempt != 2 {
		t.Fatalf("log: %+v", recs)
	}
	if logs.count("subscription gone was removed") != 1 {
		t.Fatalf("the stop was not logged: %s", logs.String())
	}
}

// TestStopWakesWaitingRetry: Stop does not wait out a backoff; afterwards
// the notifier takes nothing more.
func TestStopWakesWaitingRetry(t *testing.T) {
	dir := t.TempDir()
	srv := &countingServer{status: 500}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d := newDispatcher(dir, discardLogger())
	waiting := make(chan struct{})
	d.sleep = func(ctx context.Context, dur time.Duration) bool {
		close(waiting) // the first attempt is logged by now
		return realSleep(ctx, dur)
	}
	d.start()
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("down", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	select {
	case <-waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the delivery never started waiting for its retry")
	}
	// The real backoff is 10 s; Stop must not sit through it.
	within(t, 5*time.Second, "Stop", d.Stop)
	ds, err := st.Deliveries(sub.ID)
	if err != nil || len(ds) != 1 || ds[0].Status != StatusPending || ds[0].NextRetryAt == "" {
		t.Fatalf("log after Stop: %v, %+v", err, ds)
	}
	// Stopped: an emit is ignored and nothing is left to wait for.
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	if n := len(d.queue); n != 0 {
		t.Fatalf("a stopped dispatcher queued %d events", n)
	}
	within(t, 5*time.Second, "Wait after Stop", d.Wait)
	within(t, 5*time.Second, "a second Stop", d.Stop)
	if got := len(srv.requests()); got != 1 {
		t.Fatalf("target got %d requests, want 1", got)
	}
}

// TestStopCutsAttemptShort: Stop does not wait for a target that holds the
// connection open, and the cut attempt is not logged as the target's failure.
func TestStopCutsAttemptShort(t *testing.T) {
	dir := t.TempDir()
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	defer hs.Close()
	defer close(release) // runs first: hs.Close waits for the handler
	d := newDispatcher(dir, discardLogger())
	d.start()
	defer d.Stop()
	st := NewStore(dir)
	if _, _, err := st.AddSubscription("stuck", hs.URL, []string{"machine.online"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	select {
	case <-arrived:
	case <-time.After(20 * time.Second):
		t.Fatal("the delivery never reached the target")
	}
	// An attempt may take attemptTimeout (5 s); Stop returns well before.
	within(t, attemptTimeout-time.Second, "Stop", d.Stop)
	if recs := readLog(t, dir); len(recs) != 0 {
		t.Fatalf("the cut attempt was logged: %+v", recs)
	}
}

// TestNotifier: the notifier New hands to the hub delivers, a nil one is
// harmless, and Stop leaves nothing behind in the directory's way.
func TestNotifier(t *testing.T) {
	var _ Notifier = (*dispatcherNotifier)(nil)
	var none *dispatcherNotifier
	none.Emit("machine.online", map[string]string{"machine": "laptop"})
	none.Stop()
	if _, err := none.Resend("dl-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend on a nil notifier: %v", err)
	}

	dir := t.TempDir()
	srv := &countingServer{status: 200}
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("hub", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	n := New(dir, discardLogger())
	defer n.Stop()
	fields := map[string]string{"machine": "laptop"}
	n.Emit("machine.online", fields)
	fields["machine"] = "reused" // the emit point may reuse its map
	n.d.Wait()
	reqs := srv.requests()
	if len(reqs) != 1 || !strings.Contains(reqs[0].body, `"machine":"laptop"`) {
		t.Fatalf("delivered: %+v", reqs)
	}
	rec, err := n.Resend(readLog(t, dir)[0].ID)
	if err != nil || rec.Status != StatusDelivered {
		t.Fatalf("resend through the notifier: %+v, %v", rec, err)
	}
	n.Stop()
	n.Emit("machine.online", fields) // after Stop: ignored
	if ds, err := st.Deliveries(sub.ID); err != nil || len(ds) != 2 {
		t.Fatalf("deliveries: %d, %v", len(ds), err)
	}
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
	if want := `{"event":"profile.changed","ts":"2025-10-09T08:53:20Z","machine":"laptop","profile":"dev","variable":"API_URL"}`; s != want {
		t.Errorf("payload:\n got %s\nwant %s", s, want)
	}
	// The fields each live event is emitted with (hub.go, api_login.go).
	for _, tc := range []struct {
		event  string
		fields map[string]string
		want   string
	}{
		{"machine.online", map[string]string{"machine": "laptop"},
			`{"event":"machine.online","ts":"2025-10-09T08:53:20Z","machine":"laptop"}`},
		{"operation.failed", map[string]string{"machine": "laptop", "op": "set", "profile": "dev", "error": `profile "dev" is read-only`},
			`{"event":"operation.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop","op":"set","profile":"dev","error":"profile \"dev\" is read-only"}`},
		{"admin.login_failed", map[string]string{"user": "admin", "ip": "203.0.113.7"},
			`{"event":"admin.login_failed","ts":"2025-10-09T08:53:20Z","user":"admin","ip":"203.0.113.7"}`},
		{"machine.offline", nil, `{"event":"machine.offline","ts":"2025-10-09T08:53:20Z"}`},
	} {
		b, err := buildPayload(tc.event, tc.fields, time.Unix(1760000000, 0))
		if err != nil || string(b) != tc.want {
			t.Errorf("%s:\n got %s (%v)\nwant %s", tc.event, b, err, tc.want)
		}
	}
}

// TestLeafPackage: this package is imported by internal/remote and
// internal/web, so it must import neither.
func TestLeafPackage(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source files: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(path, "environment-manager/") {
				t.Errorf("%s imports %s: the package must stay a leaf", f, path)
			}
		}
	}
}

// newDispatcherForTest builds a dispatcher with a short backoff so retry
// loops finish quickly in tests. It runs on a test clock: the waits between
// attempts pass at once, so the number of attempts in a window is exact
// whatever the machine's speed.
func newDispatcherForTest(dir string) *dispatcher {
	d, _ := newClockedDispatcherForTest(dir)
	return d
}

// newClockedDispatcherForTest is newDispatcherForTest handing out the clock
// too.
func newClockedDispatcherForTest(dir string) (*dispatcher, *fakeClock) {
	d := newDispatcher(dir, discardLogger())
	clock := newFakeClock()
	clock.use(d)
	d.backoff = func(int) time.Duration { return 5 * time.Millisecond }
	d.deadline = 200 * time.Millisecond
	d.start()
	return d, clock
}
