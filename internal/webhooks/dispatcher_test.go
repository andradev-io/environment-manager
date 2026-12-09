package webhooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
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

// oldestFirst returns a newest-first listing in the order the attempts were
// made.
func oldestFirst(ds []DeliveryAttempt) []DeliveryAttempt {
	out := make([]DeliveryAttempt, len(ds))
	for i, d := range ds {
		out[len(ds)-1-i] = d
	}
	return out
}

// held returns how many deliveries the queue of subscription subID holds
// waiting, for a slot or for a retry.
func (d *dispatcher) held(subID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if q := d.queues[subID]; q != nil {
		return q.held()
	}
	return 0
}

// inFlight returns how many attempts subscription subID has running.
func (d *dispatcher) inFlight(subID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if q := d.queues[subID]; q != nil {
		return q.running
	}
	return 0
}

// queuesLeft returns how many subscriptions still hold a queue.
func (d *dispatcher) queuesLeft() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.queues)
}

// TestDeliverySigned (group 7): the header the target really receives parses
// and verifies with the subscription secret over the raw body it got.
func TestDeliverySigned(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(204)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, clock, _ := testDispatcher(dir, true)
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
	if want := fmt.Sprintf("t=%d,", clock.Now().Unix()); !strings.HasPrefix(got.signature, want) {
		t.Errorf("signature %q is not made for the attempt time %s", got.signature, want)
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
	if r := ds[0]; r.Status != StatusDelivered || r.HTTPStatus != 204 || r.Attempt != 1 || r.NextRetryAt != "" || r.Error != "" || r.ResendOf != "" {
		t.Errorf("record: %+v", r)
	}
	if ds[0].Payload != got.body {
		t.Errorf("logged payload differs from the delivered body:\n log %s\nsent %s", ds[0].Payload, got.body)
	}
	if !strings.HasPrefix(ds[0].ID, "dl-") || ds[0].Event != "profile.changed" || ds[0].Subscription != sub.ID {
		t.Errorf("record identity: %+v", ds[0])
	}
}

// TestPendingThenDelivered (D13): every attempt that will be retried is
// pending with its retry time; the 2xx that ends the delivery is delivered.
func TestPendingThenDelivered(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hs.Close()
	d, clock, _ := testDispatcher(dir, true)
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("flaky", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	first := clock.Now()
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	d.Wait()
	ds, err := st.Deliveries(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 3 || ds[0].Attempt != 3 {
		t.Fatalf("listing (newest first): %+v", ds)
	}
	chain := oldestFirst(ds)
	at := func(d time.Duration) string { return first.Add(d).Format(time.RFC3339) }
	for i, want := range []DeliveryAttempt{
		{Attempt: 1, Status: StatusPending, HTTPStatus: 500, NextRetryAt: at(10 * time.Second), TS: at(0), Error: "HTTP 500"},
		{Attempt: 2, Status: StatusPending, HTTPStatus: 500, NextRetryAt: at(30 * time.Second), TS: at(10 * time.Second), Error: "HTTP 500"},
		{Attempt: 3, Status: StatusDelivered, HTTPStatus: 200, TS: at(30 * time.Second)},
	} {
		got := chain[i]
		want.ID, want.Subscription, want.Event, want.Payload = chain[0].ID, sub.ID, "machine.online", chain[0].Payload
		if got != want {
			t.Errorf("attempt %d:\n got %+v\nwant %+v", i+1, got, want)
		}
	}
}

// TestDeliveryRetryThenFailure (group 8): a 500 target is retried with
// growing backoff until the (shortened) window closes; every attempt is
// logged with its reason, the last one failed without a retry time.
func TestDeliveryRetryThenFailure(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(500)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, _, logs := testDispatcher(dir, true, shortWindow)
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("ops", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// A careless emit point passes a value too; no attempt may carry it.
	d.Emit("machine.online", map[string]string{"machine": "laptop", "value": "VALUELEAK"})
	d.Wait()

	ds, err := st.Deliveries(sub.ID)
	if err != nil {
		t.Fatalf("deliveries: %v", err)
	}
	for _, rec := range ds {
		if strings.Contains(rec.Payload, "VALUELEAK") {
			t.Fatal("value leaked into delivery log (group 9)")
		}
	}
	// On the test clock the chain is exact: one attempt per backoff step
	// until the next one would fall outside the window (0 s, 10 s, 30 s).
	want := len(attemptOffsets(d.backoff, d.deadline))
	if want != 3 || len(ds) != want {
		t.Fatalf("got %d attempts, want %d", len(ds), want)
	}
	if got := len(srv.requests()); got != len(ds) {
		t.Fatalf("target got %d requests, the log has %d attempts", got, len(ds))
	}
	chain := oldestFirst(ds)
	for i, rec := range chain {
		if rec.ID != chain[0].ID || rec.Attempt != i+1 || rec.HTTPStatus != 500 || rec.Error != "HTTP 500" || rec.Payload != chain[0].Payload {
			t.Errorf("attempt %d: %+v", i+1, rec)
		}
		last := i == len(chain)-1
		switch {
		case !last && (rec.Status != StatusPending || rec.NextRetryAt == ""):
			t.Errorf("attempt %d is followed by a retry, want pending with a retry time: %+v", i+1, rec)
		case last && (rec.Status != StatusFailed || rec.NextRetryAt != ""):
			t.Errorf("the last attempt: %+v", rec)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if strings.Contains(string(raw), "RESPONSE-BODY-MARKER") {
		t.Error("the receiver's response body reached the delivery log")
	}
	if logs.count(`to subscription "ops" failed after 3 attempt(s): HTTP 500`) != 1 {
		t.Errorf("the final failure was not logged: %s", logs.String())
	}
}

// TestRetrySchedule (group 8) runs the production schedule on the test clock:
// 10 s, 20 s, ... capped at 5 min, until 24 h after the first attempt, then
// failed.
func TestRetrySchedule(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(503)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, clock, _ := testDispatcher(dir, true)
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
	for i, rec := range oldestFirst(ds) {
		at := first.Add(offsets[i])
		if rec.TS != at.Format(time.RFC3339) {
			t.Fatalf("attempt %d at %s, want %s (first + %s)", i+1, rec.TS, at.Format(time.RFC3339), offsets[i])
		}
		if i == len(ds)-1 {
			if rec.Status != StatusFailed || rec.NextRetryAt != "" || rec.Error != "HTTP 503" {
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

// TestDefaultBackoff pins the production backoff and limits.
func TestDefaultBackoff(t *testing.T) {
	for attempt, want := range map[int]time.Duration{
		1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: 80 * time.Second,
		5: 160 * time.Second, 6: 5 * time.Minute, 7: 5 * time.Minute, 400: 5 * time.Minute,
	} {
		if got := defaultBackoff(attempt); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempt, got, want)
		}
	}
	if retryWindow != 24*time.Hour || attemptTimeout != 5*time.Second || queueCap != 256 || intakeCap != 256 || maxInFlightPerSub != 4 {
		t.Errorf("limits moved: window %s, attempt timeout %s, queue %d, intake %d, in flight %d", retryWindow, attemptTimeout, queueCap, intakeCap, maxInFlightPerSub)
	}
}

// TestFanOut (D13): every subscription that lists the event gets its own
// delivery, and only those.
func TestFanOut(t *testing.T) {
	dir := t.TempDir()
	one, two, other := newCountingServer(200), newCountingServer(200), newCountingServer(200)
	st := NewStore(dir)
	d, _, _ := testDispatcher(dir, true)
	defer d.Stop()
	ids := map[*countingServer]string{}
	for i, tc := range []struct {
		srv    *countingServer
		events []string
	}{
		{one, []string{"machine.online", "machine.offline"}},
		{two, []string{"profile.changed", "machine.online"}},
		{other, []string{"machine.offline"}},
	} {
		hs := httptest.NewServer(tc.srv.handler())
		defer hs.Close()
		sub, _, err := st.AddSubscription(fmt.Sprintf("fan-%d", i), hs.URL, tc.events)
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		ids[tc.srv] = sub.ID
	}
	for i := 0; i < 5; i++ {
		d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
	}
	d.Emit("hosts.changed", map[string]string{"machine": "laptop"}) // nobody listens
	d.Wait()
	for srv, want := range map[*countingServer]int{one: 5, two: 5, other: 0} {
		if got := len(srv.requests()); got != want {
			t.Errorf("subscription %s got %d requests, want %d", ids[srv], got, want)
		}
		ds, err := st.Deliveries(ids[srv])
		if err != nil || len(ds) != want {
			t.Errorf("subscription %s has %d deliveries (%v), want %d", ids[srv], len(ds), err, want)
		}
	}
	all := readLog(t, dir)
	seen := map[string]bool{}
	perPayload := map[string]map[string]bool{} // payload -> subscriptions it went to
	for _, rec := range all {
		if seen[rec.ID] {
			t.Errorf("delivery id %s used twice", rec.ID)
		}
		seen[rec.ID] = true
		if perPayload[rec.Payload] == nil {
			perPayload[rec.Payload] = map[string]bool{}
		}
		perPayload[rec.Payload][rec.Subscription] = true
	}
	if len(all) != 10 {
		t.Fatalf("log: %+v", all)
	}
	// Each event is one payload, delivered to both subscriptions that list it.
	if len(perPayload) != 5 {
		t.Fatalf("%d distinct payloads for 5 events", len(perPayload))
	}
	for p, subs := range perPayload {
		if len(subs) != 2 || !subs[ids[one]] || !subs[ids[two]] {
			t.Errorf("payload %s went to %v", p, subs)
		}
	}
}

// TestSlotsNotHeldWhileWaiting (D13): a delivery waiting for its retry holds
// no slot, so more than four failing deliveries all get their attempts and
// are all delivered once the receiver recovers, never more than four at once;
// another subscription is not held back meanwhile.
func TestSlotsNotHeldWhileWaiting(t *testing.T) {
	dir := t.TempDir()
	slow := newCountingServer(500)
	slow.hold = 20 * time.Millisecond // answers overlap, so a missing cap would show
	slowSrv := httptest.NewServer(slow.handler())
	defer slowSrv.Close()
	quick := newCountingServer(200)
	quickSrv := httptest.NewServer(quick.handler())
	defer quickSrv.Close()
	d, clock, _ := testDispatcher(dir, false)
	defer d.Stop()
	st := NewStore(dir)
	slowSub, _, err := st.AddSubscription("slow", slowSrv.URL, []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	quickSub, _, err := st.AddSubscription("quick", quickSrv.URL, []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	const events = 3*maxInFlightPerSub + 1
	for i := 0; i < events; i++ {
		d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
	}
	waitFor(t, "a first attempt of every delivery while the receiver is down", func() bool {
		ds, _ := st.Deliveries(slowSub.ID)
		return len(ds) == events && clock.pending() == events
	})
	ds, _ := st.Deliveries(slowSub.ID)
	for _, rec := range ds {
		if rec.Attempt != 1 || rec.Status != StatusPending {
			t.Fatalf("first attempt: %+v", rec)
		}
	}
	if got := slow.maxSeen.Load(); got > maxInFlightPerSub {
		t.Fatalf("%d requests at once, the cap is %d", got, maxInFlightPerSub)
	}
	waitFor(t, "the other subscription", func() bool { return len(quick.requests()) == events })

	// The receiver recovers and the retries come due together.
	slow.status.Store(200)
	clock.Advance(backoffBase)
	within(t, 30*time.Second, "the retries", d.Wait)
	ds, _ = st.Deliveries(slowSub.ID)
	delivered := map[string]bool{}
	for _, rec := range ds {
		if rec.Status == StatusDelivered && rec.Attempt == 2 {
			delivered[rec.ID] = true
		}
	}
	if len(ds) != 2*events || len(delivered) != events {
		t.Fatalf("%d records, %d deliveries delivered on their retry, want %d and %d", len(ds), len(delivered), 2*events, events)
	}
	if got := len(slow.requests()); got != 2*events {
		t.Fatalf("the receiver got %d requests, want %d", got, 2*events)
	}
	if got := slow.maxSeen.Load(); got > maxInFlightPerSub {
		t.Fatalf("%d requests at once, the cap is %d", got, maxInFlightPerSub)
	}
	if qs, _ := st.Deliveries(quickSub.ID); len(qs) != events {
		t.Fatalf("the other subscription has %d deliveries, want %d", len(qs), events)
	}
	if left := d.queuesLeft(); left != 0 {
		t.Fatalf("%d queues left after every delivery ended", left)
	}
}

// TestQueueFullDrops (D13): a subscription holds at most queueCap waiting
// deliveries besides the four in flight; an event on top is dropped for it
// and logged by name, and a resend is refused with ErrQueueFull.
func TestQueueFullDrops(t *testing.T) {
	dir := t.TempDir()
	// The attempts held by the target must not time out while the queue
	// fills, however slow the machine.
	d, _, logs := testDispatcher(dir, false, attemptTimeoutOf(time.Minute))
	defer d.Stop()
	arrived := make(chan struct{}, 2*queueCap)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	defer blocked.Close()
	defer free() // runs first: Close waits for the handlers
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("full", blocked.URL, []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	// An earlier delivery the admin may want to send again.
	payload, _ := buildPayload("machine.online", map[string]string{"machine": "old"}, time.Now())
	old := DeliveryAttempt{ID: "dl-old000000001", Subscription: sub.ID, Event: "machine.online", Attempt: 1,
		Status: StatusFailed, HTTPStatus: 500, TS: "2026-12-01T10:00:00Z", Payload: string(payload), Error: "HTTP 500"}
	if err := st.s.appendDelivery(old); err != nil {
		t.Fatal(err)
	}
	emit := func(n int) {
		for i := 0; i < n; i++ {
			d.Emit("machine.online", map[string]string{"machine": "laptop"})
		}
	}
	// Four attempts in flight hold the four slots.
	emit(maxInFlightPerSub)
	for i := 0; i < maxInFlightPerSub; i++ {
		select {
		case <-arrived:
		case <-time.After(20 * time.Second):
			t.Fatalf("only %d attempts reached the target", i)
		}
	}
	// The queue takes queueCap more, in chunks the intake holds.
	for held := 0; held < queueCap; {
		n := min(64, queueCap-held)
		emit(n)
		held += n
		waitFor(t, "the queue to fill", func() bool { return d.held(sub.ID) == held })
	}
	const extra = 3
	emit(extra)
	want := fmt.Sprintf("webhooks: subscription %q already holds %d waiting deliveries; dropped event %q", "full", queueCap, "machine.online")
	waitFor(t, "the drops", func() bool { return logs.count(want) == extra })
	if _, err := (&dispatcherNotifier{d}).Resend(old.ID); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("resend into a full queue: %v", err)
	}
	if n := len(arrived); n != 0 {
		t.Fatalf("%d attempts went past the slot cap", n)
	}
	if got, running := d.held(sub.ID), d.inFlight(sub.ID); got != queueCap || running != maxInFlightPerSub {
		t.Fatalf("the queue holds %d with %d in flight, want %d and %d", got, running, queueCap, maxInFlightPerSub)
	}

	// The receiver answers: every delivery the queue took is delivered.
	free()
	within(t, 60*time.Second, "draining the queue", d.Wait)
	ds, err := st.Deliveries(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != maxInFlightPerSub+queueCap+1 {
		t.Fatalf("%d records, want %d", len(ds), maxInFlightPerSub+queueCap+1)
	}
	for _, rec := range ds {
		if rec.ID != old.ID && rec.Status != StatusDelivered {
			t.Fatalf("delivery: %+v", rec)
		}
	}
	// The drained queue takes deliveries again, and is gone once idle.
	if left := d.queuesLeft(); left != 0 {
		t.Fatalf("%d queues left after the drain", left)
	}
	d.Emit("machine.online", map[string]string{"machine": "again"})
	within(t, 20*time.Second, "one more delivery", d.Wait)
	ds, _ = st.Deliveries(sub.ID)
	if len(ds) != maxInFlightPerSub+queueCap+2 {
		t.Fatalf("after the drain: %d records, want %d", len(ds), maxInFlightPerSub+queueCap+2)
	}
	if ds[0].Status != StatusDelivered || ds[0].Payload == ds[1].Payload {
		t.Fatalf("the delivery after the drain: %+v", ds[0])
	}
	if got := logs.count("dropped event"); got != extra {
		t.Fatalf("%d drops logged in all, want %d", got, extra)
	}
}

// TestIntakeFullDrops: Emit never blocks the hub; when the intake is full
// the event is dropped and logged.
func TestIntakeFullDrops(t *testing.T) {
	dir := t.TempDir()
	var logs logBuffer
	// Not started yet: nothing takes events off the intake, so it fills.
	d := newDispatcher(dir, logs.logger())
	defer d.Stop()
	const extra = 50
	within(t, 10*time.Second, "emitting into a full intake", func() {
		for i := 0; i < intakeCap+extra; i++ {
			d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
		}
	})
	if got := len(d.intake); got != intakeCap {
		t.Fatalf("intake holds %d events, want %d", got, intakeCap)
	}
	if got := logs.count(`event queue is full; dropped event "machine.online"`); got != extra {
		t.Fatalf("%d drops logged, want %d", got, extra)
	}
	// With no subscription every queued event is dispatched to nobody.
	d.start()
	within(t, 20*time.Second, "draining the intake", d.Wait)
	if got := len(d.intake); got != 0 {
		t.Fatalf("%d events left in the intake", got)
	}
	if got := len(readLog(t, dir)); got != 0 {
		t.Fatalf("%d deliveries logged with no subscription", got)
	}
}

// TestRemovedSubscriptionEndsRetries (D13): before every retry the
// subscription must still exist; a removed one ends the delivery failed with
// "subscription removed" and is never called again.
func TestRemovedSubscriptionEndsRetries(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(500)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, clock, logs := testDispatcher(dir, false)
	defer d.Stop()
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("gone", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	waitFor(t, "the first attempt", func() bool { return clock.pending() == 1 })
	if err := st.RemoveSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	clock.Advance(backoffBase)
	within(t, 10*time.Second, "the delivery to end", d.Wait)
	if got := len(srv.requests()); got != 1 {
		t.Fatalf("target got %d requests, want 1 (none after the removal)", got)
	}
	recs := readLog(t, dir)
	if len(recs) != 2 || recs[0].Status != StatusPending || recs[0].ID != recs[1].ID {
		t.Fatalf("log: %+v", recs)
	}
	if end := recs[1]; end.Attempt != 2 || end.Status != StatusFailed || end.Error != reasonRemoved || end.HTTPStatus != 0 || end.NextRetryAt != "" {
		t.Fatalf("the record that ends the delivery: %+v", end)
	}
	if logs.count(`subscription "gone" was removed`) != 1 {
		t.Fatalf("the end was not logged: %s", logs.String())
	}
	if clock.pending() != 0 {
		t.Fatal("a retry is still scheduled")
	}
}

// TestStopRecordsWaitingRetries (D13): Stop does not wait out a backoff; the
// delivery waiting for its retry is recorded failed "hub stopped before the
// next attempt"; afterwards nothing is taken, and Stop may be called again.
func TestStopRecordsWaitingRetries(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(500)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	var logs logBuffer
	d := newDispatcher(dir, logs.logger()) // the real clock: the retry is 10 s away
	d.start()
	defer d.Stop()
	st := NewStore(dir)
	if _, _, err := st.AddSubscription("down", hs.URL, []string{"machine.online"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	waitFor(t, "the first attempt", func() bool { return len(readLog(t, dir)) == 1 })
	within(t, 5*time.Second, "Stop", d.Stop)

	recs := readLog(t, dir)
	if len(recs) != 2 || recs[0].ID != recs[1].ID {
		t.Fatalf("log after Stop: %+v", recs)
	}
	if first := recs[0]; first.Attempt != 1 || first.Status != StatusPending || first.NextRetryAt == "" || first.Error != "HTTP 500" {
		t.Fatalf("first attempt: %+v", first)
	}
	if end := recs[1]; end.Attempt != 2 || end.Status != StatusFailed || end.Error != reasonHubStopped || end.HTTPStatus != 0 || end.NextRetryAt != "" {
		t.Fatalf("the record Stop wrote: %+v", end)
	}
	if logs.count("1 delivery(ies) waiting for an attempt recorded as failed") != 1 {
		t.Fatalf("the stop was not logged: %s", logs.String())
	}
	// Stopped: an emit is ignored, a resend refused, nothing is left to wait for.
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	if n := len(d.intake); n != 0 {
		t.Fatalf("a stopped dispatcher queued %d events", n)
	}
	if _, err := d.Resend(recs[0].ID); !errors.Is(err, ErrNotRunning) || !errors.Is(err, ErrQueueFull) {
		t.Fatalf("resend after Stop: %v", err)
	}
	within(t, 5*time.Second, "Wait after Stop", d.Wait)
	within(t, 5*time.Second, "a second Stop", d.Stop)
	if got := len(srv.requests()); got != 1 {
		t.Fatalf("target got %d requests, want 1", got)
	}
	if got := len(readLog(t, dir)); got != 2 {
		t.Fatalf("%d records after Stop returned, want 2", got)
	}
}

// TestStopWaitsForAttemptsInFlight (D13): Stop records a delivery waiting
// for a slot at once and waits for the attempts in flight, whose outcome is
// recorded; it returns as soon as they end.
func TestStopWaitsForAttemptsInFlight(t *testing.T) {
	dir := t.TempDir()
	// The held attempts must not time out on a slow machine: Stop waits for
	// them, not for a timeout.
	d, _, _ := testDispatcher(dir, false, attemptTimeoutOf(time.Minute))
	defer d.Stop()
	arrived := make(chan struct{}, 8)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	defer hs.Close()
	defer free() // runs first: Close waits for the handlers
	st := NewStore(dir)
	sub, _, err := st.AddSubscription("busy", hs.URL, []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= maxInFlightPerSub; i++ {
		d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("m%d", i)})
	}
	for i := 0; i < maxInFlightPerSub; i++ {
		select {
		case <-arrived:
		case <-time.After(20 * time.Second):
			t.Fatalf("only %d attempts reached the target", i)
		}
	}
	waitFor(t, "the fifth delivery to wait for a slot", func() bool { return d.held(sub.ID) == 1 })

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		d.Stop()
	}()
	waitFor(t, "the waiting delivery to be recorded", func() bool { return len(readLog(t, dir)) == 1 })
	if rec := readLog(t, dir)[0]; rec.Attempt != 1 || rec.Status != StatusFailed || rec.Error != reasonHubStopped || rec.HTTPStatus != 0 {
		t.Fatalf("the delivery that never got a slot: %+v", rec)
	}
	select {
	case <-stopped:
		t.Fatal("Stop returned with attempts in flight")
	case <-time.After(200 * time.Millisecond):
	}
	free()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return once the attempts ended")
	}
	recs := readLog(t, dir)
	delivered := 0
	for _, rec := range recs[1:] {
		if rec.Status == StatusDelivered && rec.Attempt == 1 {
			delivered++
		}
	}
	if len(recs) != maxInFlightPerSub+1 || delivered != maxInFlightPerSub {
		t.Fatalf("log after Stop: %+v", recs)
	}
}

// TestEmitRacesStop (D13): Emit from many goroutines while Stop runs neither
// panics nor loses a delivery: every delivery taken ends delivered or
// recorded as stopped, once, and nothing is left running or queued.
func TestEmitRacesStop(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(200)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, _, _ := testDispatcher(dir, false)
	defer d.Stop()
	if _, _, err := NewStore(dir).AddSubscription("race", hs.URL, []string{"machine.online"}); err != nil {
		t.Fatal(err)
	}
	// The emitters run before, during and after Stop.
	var wg sync.WaitGroup
	var done atomic.Bool
	defer done.Store(true) // a failed wait must not leave emitters running
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; !done.Load(); i++ {
				d.Emit("machine.online", map[string]string{"machine": fmt.Sprintf("g%d-%d", g, i)})
				time.Sleep(50 * time.Microsecond)
			}
		}()
	}
	waitFor(t, "deliveries under way", func() bool { return len(srv.requests()) >= 8 })
	within(t, 30*time.Second, "Stop while emitting", d.Stop)
	time.Sleep(10 * time.Millisecond) // emits after Stop
	done.Store(true)
	wg.Wait()
	within(t, 5*time.Second, "Wait after Stop", d.Wait)
	if n, left := len(d.intake), d.queuesLeft(); n != 0 || left != 0 {
		t.Fatalf("after Stop: %d events in the intake, %d queues", n, left)
	}
	seen := map[string]bool{}
	delivered := 0
	for _, rec := range readLog(t, dir) {
		if seen[rec.ID] {
			t.Fatalf("delivery %s has two records", rec.ID)
		}
		seen[rec.ID] = true
		switch {
		case rec.Status == StatusDelivered && rec.Attempt == 1:
			delivered++
		case rec.Status == StatusFailed && rec.Error == reasonHubStopped && rec.HTTPStatus == 0:
		default:
			t.Fatalf("record: %+v", rec)
		}
	}
	if got := len(srv.requests()); got != delivered {
		t.Fatalf("the target got %d requests, %d deliveries are recorded delivered", got, delivered)
	}
}

// TestNoValuesReachTheLogOrTheWire (group 9, D15): a secret put under a key
// the payload does not know goes nowhere, not even into the queue; a secret
// put inside an allowed field reaches the receiver and the log only cleaned
// and cut to 256 bytes; the signing secret and the receiver's answer never
// reach the log.
func TestNoValuesReachTheLogOrTheWire(t *testing.T) {
	const unknown = "SECRET-UNKNOWN-FIELD-6f1c"
	inside := "SECRET-IN-ERROR-" + strings.Repeat("v", 300) + "-TAIL-9d2e"
	fields := func() map[string]string {
		return map[string]string{
			"machine": "laptop", "op": "set", "profile": "dev",
			"error": "set failed:\n" + inside,
			"value": unknown, "secret": unknown, "token": unknown, "variable\n": unknown, "Error": unknown,
		}
	}

	// The queue: Emit keeps only the allowed fields.
	q := newDispatcher(t.TempDir(), discardLogger()) // not started: the event stays in the intake
	q.Emit("operation.failed", fields())
	ev := <-q.intake
	if dump := fmt.Sprintf("%+v", ev); strings.Contains(dump, unknown) || strings.Contains(dump, "-TAIL-9d2e") {
		t.Errorf("the queued event holds more than the allowed fields: %s", dump)
	}
	q.intake <- ev
	q.Stop()

	dir := t.TempDir()
	srv := newCountingServer(200)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, _, logs := testDispatcher(dir, true)
	defer d.Stop()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("n", hs.URL, []string{"operation.failed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("operation.failed", fields())
	d.Wait()

	reqs := srv.requests()
	if len(reqs) != 1 {
		t.Fatalf("target got %d requests, want 1", len(reqs))
	}
	var onDisk strings.Builder
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "deliveries") {
			b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			onDisk.Write(b)
		}
	}
	for where, text := range map[string]string{"deliveries.jsonl": onDisk.String(), "the delivered body": reqs[0].body, "the hub log": logs.String()} {
		// The line break inside the error, raw or JSON-escaped, must be gone.
		for _, bad := range []string{unknown, "-TAIL-9d2e", `failed:\n`, "failed:\n", secret, "RESPONSE-BODY-MARKER"} {
			if strings.Contains(text, bad) {
				t.Errorf("%q reached %s", bad, where)
			}
		}
	}
	if !strings.Contains(onDisk.String(), "set failed: SECRET-IN-ERROR-") {
		t.Errorf("the cleaned error is not in the log: %s", onDisk.String())
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(reqs[0].body), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"event": "operation.failed", "ts": body["ts"], "machine": "laptop", "op": "set", "profile": "dev",
		"error": cleanField("set failed:\n" + inside),
	}
	if fmt.Sprint(body) != fmt.Sprint(want) {
		t.Errorf("delivered body:\n got %v\nwant %v", body, want)
	}
	if len(body["error"]) != maxFieldBytes || !strings.HasPrefix(body["error"], "set failed: SECRET-IN-ERROR-") {
		t.Errorf("error field: %d bytes: %q", len(body["error"]), body["error"])
	}
	ds, _ := st.Deliveries(sub.ID)
	if len(ds) != 1 || ds[0].Payload != reqs[0].body {
		t.Fatalf("the log keeps exactly what was sent: %+v", ds)
	}
}

// TestResend (group 10, D14): resend re-queues the stored payload as a new
// delivery: new id, attempt 1, resendOf, a fresh timestamp and signature,
// the full retry policy.
func TestResend(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(200)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	d, clock, _ := testDispatcher(dir, false)
	defer d.Stop()
	var r Resender = &dispatcherNotifier{d}
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("resend", hs.URL, []string{"hosts.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	d.Emit("hosts.changed", map[string]string{"machine": "laptop", "profile": "dev"})
	d.Wait()
	first := readLog(t, dir)[0]
	sentAt := clock.Now()

	// An hour later the admin sends it again, while the receiver is down.
	clock.Advance(time.Hour)
	srv.status.Store(503)
	newID, err := r.Resend(first.ID)
	if err != nil || newID == first.ID || !strings.HasPrefix(newID, "dl-") {
		t.Fatalf("resend: %q, %v", newID, err)
	}
	waitFor(t, "the resent attempt to wait for its retry", func() bool { return clock.pending() == 1 })
	srv.status.Store(200)
	clock.Advance(backoffBase)
	within(t, 10*time.Second, "the resend", d.Wait)

	chain := byDelivery(t, dir)[newID]
	if len(chain) != 2 {
		t.Fatalf("the resend's attempts: %+v", chain)
	}
	for i, rec := range chain {
		if rec.ResendOf != first.ID || rec.Attempt != i+1 || rec.Payload != first.Payload || rec.Event != first.Event || rec.Subscription != sub.ID {
			t.Errorf("attempt %d of the resend: %+v", i+1, rec)
		}
	}
	if chain[0].Status != StatusPending || chain[0].HTTPStatus != 503 || chain[0].NextRetryAt == "" || chain[1].Status != StatusDelivered {
		t.Fatalf("the resend's retry chain: %+v", chain)
	}
	if want := sentAt.Add(time.Hour).Format(time.RFC3339); chain[0].TS != want {
		t.Errorf("the resend's first attempt at %s, want %s", chain[0].TS, want)
	}
	// The same body under a fresh timestamp and signature.
	reqs := srv.requests()
	if len(reqs) != 3 {
		t.Fatalf("target got %d requests, want 3", len(reqs))
	}
	resent := reqs[1]
	if resent.body != reqs[0].body || resent.signature == reqs[0].signature {
		t.Fatalf("resent request:\n%+v\noriginal:\n%+v", resent, reqs[0])
	}
	if err := VerifySignature(secret, resent.signature, []byte(resent.body), sentAt.Add(time.Hour)); err != nil {
		t.Fatalf("resent signature: %v", err)
	}
	if err := VerifySignature(secret, resent.signature, []byte(resent.body), sentAt); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("the resend reused the old timestamp: %v", err)
	}

	if _, err := r.Resend("dl-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend of an unknown delivery: %v", err)
	}
	if err := st.RemoveSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resend(first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend to a removed subscription: %v", err)
	}
	if got := len(srv.requests()); got != 3 {
		t.Fatalf("a refused resend reached the target (%d requests)", got)
	}
}

// TestNotifier: the notifier New hands to the hub delivers and resends, a
// nil one is harmless, and nothing is taken after Stop.
func TestNotifier(t *testing.T) {
	var none *dispatcherNotifier
	none.Emit("machine.online", map[string]string{"machine": "laptop"})
	none.Stop()
	if _, err := none.Resend("dl-nope"); !errors.Is(err, ErrNotRunning) || !errors.Is(err, ErrQueueFull) {
		t.Fatalf("resend on a nil notifier: %v", err)
	}

	dir := t.TempDir()
	srv := newCountingServer(200)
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
	newID, err := n.Resend(readLog(t, dir)[0].ID)
	if err != nil {
		t.Fatalf("resend through the notifier: %v", err)
	}
	n.d.Wait()
	ds, err := st.Deliveries(sub.ID)
	if err != nil || len(ds) != 2 || ds[0].ID != newID || ds[0].Status != StatusDelivered {
		t.Fatalf("deliveries: %+v, %v", ds, err)
	}
	n.Stop()
	n.Emit("machine.online", fields) // after Stop: ignored
	if _, err := n.Resend(newID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("resend after Stop: %v", err)
	}
	if ds, _ := st.Deliveries(sub.ID); len(ds) != 2 {
		t.Fatalf("deliveries after Stop: %d", len(ds))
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
