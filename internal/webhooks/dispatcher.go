package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"syscall"
	"time"
)

const (
	attemptTimeout    = 5 * time.Second
	maxInFlightPerSub = 4
)

// errRedirect is what a redirecting target gets: redirects are never
// followed, so a subscription URL cannot be turned into an SSRF redirect
// chain.
var errRedirect = errors.New("webhooks: redirects are not followed")

// httpDelivery performs one signed HTTP attempt. No redirects are followed
// and the URL rules are re-checked on every attempt.
type httpDelivery struct {
	https *http.Client
	plain *http.Client // plain http: its dialer connects to loopback only
}

func newHTTPDelivery() *httpDelivery {
	newClient := func(tr *http.Transport) *http.Client {
		// A delivery is rare and its target arbitrary: no connection is kept
		// open between attempts, so nothing outlives the attempt.
		tr.DisableKeepAlives = true
		tr.TLSHandshakeTimeout = attemptTimeout
		tr.ResponseHeaderTimeout = attemptTimeout
		return &http.Client{
			Transport: tr,
			Timeout:   attemptTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errRedirect
			},
		}
	}
	return &httpDelivery{
		https: newClient(&http.Transport{
			Proxy:       http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{Timeout: attemptTimeout}).DialContext,
		}),
		// No proxy: a loopback target is reached directly or not at all.
		plain: newClient(&http.Transport{
			DialContext: (&net.Dialer{Timeout: attemptTimeout, Control: loopbackOnly}).DialContext,
		}),
	}
}

// loopbackOnly is the plain-http dialer's last check, made on the address the
// host name resolved to: ValidateURL trusts the name "localhost", and a hosts
// file or a resolver can point such a name anywhere.
func loopbackOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !ap.Addr().IsLoopback() {
		return ErrBadURL
	}
	return nil
}

// send posts payload to rawURL with the signature header. The URL rules
// (https, loopback http) are re-checked at send time, every attempt. The
// status code is returned with the error too when the target answered (a
// refused redirect), so the log can show it.
func (d *httpDelivery) send(ctx context.Context, rawURL, secret string, ts int64, payload []byte) (int, error) {
	if err := ValidateURL(rawURL); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SignatureHeader, SignPayload(secret, ts, payload))
	client := d.https
	if req.URL.Scheme == "http" {
		client = d.plain
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil {
			return resp.StatusCode, err
		}
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// buildPayload renders the outbound body. Fields are ids and names only; the
// emit points guarantee they never carry values, and a field that is not
// listed here never leaves. Op and Error belong to operation.failed (the
// child's error text quotes names only).
func buildPayload(event string, fields map[string]string, ts time.Time) ([]byte, error) {
	body := struct {
		Event    string `json:"event"`
		TS       string `json:"ts"`
		Machine  string `json:"machine,omitempty"`
		Op       string `json:"op,omitempty"`
		Profile  string `json:"profile,omitempty"`
		Variable string `json:"variable,omitempty"`
		Error    string `json:"error,omitempty"`
		User     string `json:"user,omitempty"`
		IP       string `json:"ip,omitempty"`
	}{
		Event:    event,
		TS:       ts.UTC().Format(time.RFC3339),
		Machine:  fields["machine"],
		Op:       fields["op"],
		Profile:  fields["profile"],
		Variable: fields["variable"],
		Error:    fields["error"],
		User:     fields["user"],
		IP:       fields["ip"],
	}
	return json.Marshal(body)
}

// attemptOnce runs one signed attempt at time now and returns its log
// record, not yet stored: delivered on a 2xx answer, failed otherwise (the
// caller turns failed into pending when a retry follows). The error is the
// transport's, for the hub log only.
func attemptOnce(ctx context.Context, client *httpDelivery, sub Subscription, event string, payload []byte, id string, attempt int, now time.Time) (DeliveryAttempt, error) {
	rec := DeliveryAttempt{
		ID: id, Subscription: sub.ID, Event: event,
		Attempt: attempt, Status: StatusFailed,
		TS: now.UTC().Format(time.RFC3339), Payload: string(payload),
	}
	code, err := client.send(ctx, sub.URL, sub.Secret, now.Unix(), payload)
	rec.HTTPStatus = code
	if err == nil && code >= 200 && code < 300 {
		rec.Status = StatusDelivered
	}
	return rec, err
}

// failureText says why an attempt failed without the target URL, which may
// hold a credential (a *url.Error prints it).
func failureText(rec DeliveryAttempt, err error) string {
	if err == nil {
		return fmt.Sprintf("HTTP %d", rec.HTTPStatus)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

// record appends rec to the delivery log; a storage failure is logged, never
// fatal to the delivery.
func (d *dispatcher) record(rec DeliveryAttempt) {
	if err := d.st.appendDelivery(rec); err != nil {
		d.log.Printf("webhooks: could not record attempt %d of delivery %s: %v", rec.Attempt, rec.ID, err)
	}
}

// runDelivery delivers one event to one subscription with retries:
// exponential backoff (10 s doubling, capped at 5 min) until the next retry
// would fall outside the window (24 h since the first attempt), then the
// delivery is failed. Each attempt is logged: pending with its retry time
// while one follows, failed when none does.
func (d *dispatcher) runDelivery(sub Subscription, event string, payload []byte) {
	defer d.finishDelivery(sub.ID)
	id := "dl-" + randomHex(6)
	start := d.now()
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			// The wait was long: the subscription may be gone by now, and a
			// removed subscription must not be called for the rest of the day.
			cur, err := d.st.subscriptionByID(sub.ID)
			if errors.Is(err, ErrNotFound) {
				d.log.Printf("webhooks: delivery %s (%s) stopped after %d attempts: subscription %s was removed", id, event, attempt-1, sub.Name)
				return
			}
			if err == nil {
				sub = cur
			}
		}
		rec, serr := attemptOnce(d.ctx, d.client, sub, event, payload, id, attempt, d.now())
		if rec.Status == StatusDelivered {
			d.record(rec)
			return
		}
		if d.ctx.Err() != nil {
			// Stop cut the attempt short; that says nothing about the target.
			return
		}
		delay := d.backoff(attempt)
		next := d.now().Add(delay)
		if next.Sub(start) > d.deadline {
			d.record(rec)
			d.log.Printf("webhooks: delivery %s (%s, %s) failed after %d attempts; retry window closed (last: %s)", id, event, sub.Name, attempt, failureText(rec, serr))
			return
		}
		rec.Status = StatusPending
		rec.NextRetryAt = next.UTC().Format(time.RFC3339)
		d.record(rec)
		if !d.sleep(d.ctx, delay) {
			return
		}
	}
}

// realSleep waits for dur or until ctx ends; it reports false when ctx ended
// first.
func realSleep(ctx context.Context, dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// startDelivery reserves one of the subscription's maxInFlightPerSub slots
// (a delivery holds it through its whole retry chain) and counts the
// delivery as pending. It reports false when the subscription is saturated.
func (d *dispatcher) startDelivery(subID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inFlight[subID] >= maxInFlightPerSub {
		return false
	}
	d.inFlight[subID]++
	d.pending++
	return true
}

// finishDelivery gives the slot back.
func (d *dispatcher) finishDelivery(subID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inFlight[subID]--; d.inFlight[subID] <= 0 {
		delete(d.inFlight, subID)
	}
	d.donePendingLocked()
}

// donePendingLocked takes one event or delivery off the pending count and
// wakes Wait when nothing is left.
func (d *dispatcher) donePendingLocked() {
	if d.pending--; d.pending == 0 {
		d.idle.Broadcast()
	}
}

// subscriptionsFor returns every subscription that lists the event, in id
// order: each of them gets its own delivery.
func (d *dispatcher) subscriptionsFor(event string) []Subscription {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Subscription
	for _, sub := range d.subs {
		for _, e := range sub.Events {
			if e == event {
				out = append(out, sub)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// refreshSubscriptions reloads the subscription cache so file edits take
// effect without a restart. When the file cannot be read the last good list
// stays in use.
func (d *dispatcher) refreshSubscriptions() {
	subs, err := d.st.ListSubscriptions()
	if err != nil {
		d.log.Printf("webhooks: could not read subscriptions: %v", err)
		return
	}
	d.mu.Lock()
	d.subs = subs
	d.mu.Unlock()
}

// enqueue queues one event without blocking: a full queue drops it (logged,
// best-effort by design) and so does a stopped dispatcher.
func (d *dispatcher) enqueue(ev queuedEvent) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	select {
	case d.queue <- ev:
		d.pending++
	default:
		d.log.Printf("webhooks: queue is full; dropped event %s (best-effort by design)", ev.event)
	}
}

// dispatch starts one delivery per subscription that lists the event.
func (d *dispatcher) dispatch(ev queuedEvent) {
	defer func() {
		d.mu.Lock()
		d.donePendingLocked() // the queued event itself; its deliveries count on their own
		d.mu.Unlock()
	}()
	d.refreshSubscriptions()
	subs := d.subscriptionsFor(ev.event)
	if len(subs) == 0 {
		return
	}
	payload, err := buildPayload(ev.event, ev.fields, ev.ts)
	if err != nil {
		d.log.Printf("webhooks: could not build payload for %s: %v", ev.event, err)
		return
	}
	for _, sub := range subs {
		if !d.startDelivery(sub.ID) {
			d.log.Printf("webhooks: subscription %s has too many in-flight deliveries; dropped event %s", sub.Name, ev.event)
			continue
		}
		go d.runDelivery(sub, ev.event, payload)
	}
}

// discardQueued drops every event still in the queue (shutdown).
func (d *dispatcher) discardQueued() {
	for {
		select {
		case <-d.queue:
			d.mu.Lock()
			d.donePendingLocked()
			d.mu.Unlock()
		default:
			return
		}
	}
}

// loop is the dispatcher goroutine.
func (d *dispatcher) loop() {
	defer close(d.loopDone)
	for {
		select {
		case <-d.ctx.Done():
			return
		case ev := <-d.queue:
			if d.ctx.Err() != nil {
				// Stop won the race for this event: nothing new starts.
				d.mu.Lock()
				d.donePendingLocked()
				d.mu.Unlock()
				return
			}
			d.dispatch(ev)
		}
	}
}

// start runs the dispatcher goroutine (once).
func (d *dispatcher) start() {
	d.startOnce.Do(func() { go d.loop() })
}

// Stop ends the dispatcher and returns when nothing of it is left running:
// queued events are discarded, attempts in flight are cut short and waiting
// retries are abandoned (the retry chain lives in memory only).
func (d *dispatcher) Stop() {
	d.stopOnce.Do(func() {
		d.mu.Lock()
		d.stopped = true // from here on enqueue refuses, so the queue only shrinks
		d.mu.Unlock()
		d.cancel()
	})
	d.startOnce.Do(func() { close(d.loopDone) }) // never started: no loop to wait for
	<-d.loopDone
	d.discardQueued()
	d.Wait()
}

// Wait blocks until every queued event has been dispatched and every
// delivery has finished (delivered, failed for good, or stopped).
func (d *dispatcher) Wait() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.pending > 0 {
		d.idle.Wait()
	}
}

// Resend re-delivers the stored payload of the last record of delivery id
// under a fresh timestamp and signature, as a NEW delivery (new id,
// attempt 1). The returned record is the fresh attempt's log record.
func (d *dispatcher) Resend(id string) (DeliveryAttempt, error) {
	return d.st.resend(d.ctx, d.client, id)
}
