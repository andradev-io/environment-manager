package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	attemptTimeout    = 5 * time.Second
	maxInFlightPerSub = 4
)

// httpDelivery performs one signed HTTP attempt. No redirects are followed
// and the URL rules are re-checked on every attempt.
type httpDelivery struct {
	client *http.Client
}

func newHTTPDelivery() *httpDelivery {
	return &httpDelivery{client: &http.Client{
		Timeout: attemptTimeout,
		// Never follow redirects: a subscription URL cannot be turned into
		// an SSRF redirect chain.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("webhooks: redirects are not followed")
		},
	}}
}

// send posts payload to rawURL with the signature header. The URL rules
// (https, loopback http) are re-checked at send time, every attempt.
func (d *httpDelivery) send(rawURL, secret string, ts int64, payload []byte) (int, error) {
	if err := ValidateURL(rawURL); err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SignatureHeader, SignPayload(secret, ts, payload))
	ctx, cancel := context.WithTimeout(context.Background(), attemptTimeout)
	defer cancel()
	req = req.WithContext(ctx)
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// buildPayload renders the outbound body. Fields are ids and names only; the
// emit points guarantee they never carry values.
func buildPayload(event string, fields map[string]string, ts time.Time) ([]byte, error) {
	body := struct {
		Event    string `json:"event"`
		TS       string `json:"ts"`
		Machine  string `json:"machine,omitempty"`
		Profile  string `json:"profile,omitempty"`
		Variable string `json:"variable,omitempty"`
		User     string `json:"user,omitempty"`
		IP       string `json:"ip,omitempty"`
	}{
		Event:    event,
		TS:       ts.UTC().Format(time.RFC3339),
		Machine:  fields["machine"],
		Profile:  fields["profile"],
		Variable: fields["variable"],
		User:     fields["user"],
		IP:       fields["ip"],
	}
	return json.Marshal(body)
}

// deliverOnce runs one attempt and appends its log record.
func (d *dispatcher) deliverOnce(sub Subscription, ev queuedEvent, payload []byte, id string, attempt int) DeliveryAttempt {
	now := d.now()
	rec := DeliveryAttempt{
		ID: id, Subscription: sub.ID, Event: ev.event,
		Attempt: attempt, Status: StatusFailed,
		TS: now.UTC().Format(time.RFC3339), Payload: string(payload),
	}
	code, err := d.client.send(sub.URL, sub.Secret, now.Unix(), payload)
	switch {
	case err == nil && code >= 200 && code < 300:
		rec.Status = StatusDelivered
		rec.HTTPStatus = code
	case err == nil:
		rec.HTTPStatus = code
		rec.NextRetryAt = now.Add(d.backoff(attempt)).UTC().Format(time.RFC3339)
	default:
		rec.NextRetryAt = now.Add(d.backoff(attempt)).UTC().Format(time.RFC3339)
	}
	if aerr := d.st.appendDelivery(rec); aerr != nil {
		d.log.Printf("webhooks: could not record attempt of delivery %s: %v", id, aerr)
	}
	return rec
}

// runDelivery delivers one event with retries: exponential backoff (10 s
// doubling, capped at 5 min; shortened in tests via the injectable backoff)
// until the 24 h window closes since the first attempt, then the delivery
// stays failed.
func (d *dispatcher) runDelivery(sub Subscription, ev queuedEvent) {
	defer d.releaseFlight(sub.ID)
	payload, err := buildPayload(ev.event, ev.fields, ev.ts)
	if err != nil {
		d.log.Printf("webhooks: could not build payload for %s: %v", ev.event, err)
		return
	}
	id := "dl-" + randomHex(6)
	start := d.now()
	for attempt := 1; ; attempt++ {
		rec := d.deliverOnce(sub, ev, payload, id, attempt)
		if rec.Status == StatusDelivered {
			return
		}
		delay := d.backoff(attempt)
		if d.now().Sub(start)+delay > d.deadline {
			d.log.Printf("webhooks: delivery %s (%s, %s) failed after %d attempts; retry window closed", id, ev.event, sub.Name, attempt)
			return
		}
		if !d.sleep(delay) {
			return
		}
	}
}

// sleep waits for dur or until Stop; returns false when stopped.
func (d *dispatcher) sleep(dur time.Duration) bool {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-d.stop:
		return false
	case <-t.C:
		return true
	}
}

// flight accounting keeps at most maxInFlightPerSub deliveries running per
// subscription; a saturated subscription drops the event (logged).
func (d *dispatcher) acquireFlight(subID string) bool {
	d.subMu.Lock()
	defer d.subMu.Unlock()
	if d.inFlight[subID] >= maxInFlightPerSub {
		return false
	}
	d.inFlight[subID]++
	return true
}

func (d *dispatcher) releaseFlight(subID string) {
	d.subMu.Lock()
	d.inFlight[subID]--
	d.subMu.Unlock()
}

// subscriptionFor returns the subscription for the event, or nil when none
// lists it.
func (d *dispatcher) subscriptionFor(event string) *Subscription {
	d.subMu.Lock()
	subs := d.subs
	d.subMu.Unlock()
	for _, sub := range subs {
		for _, e := range sub.Events {
			if e == event {
				s := sub
				return &s
			}
		}
	}
	return nil
}

// refreshSubscriptions reloads the subscription cache so file edits take
// effect without a restart.
func (d *dispatcher) refreshSubscriptions() {
	subs, err := d.st.ListSubscriptions()
	if err != nil {
		d.log.Printf("webhooks: could not read subscriptions: %v", err)
		return
	}
	m := make(map[string]Subscription, len(subs))
	for _, s := range subs {
		m[s.ID] = s
	}
	d.subMu.Lock()
	d.subs = m
	d.subMu.Unlock()
}

// loop is the dispatcher goroutine.
func (d *dispatcher) loop() {
	for {
		select {
		case <-d.stop:
			return
		case ev := <-d.queue:
			d.refreshSubscriptions()
			sub := d.subscriptionFor(ev.event)
			if sub == nil {
				continue
			}
			if !d.acquireFlight(sub.ID) {
				d.log.Printf("webhooks: subscription %s has too many in-flight deliveries; dropped event %s", sub.Name, ev.event)
				continue
			}
			d.wg.Add(1)
			go d.runDelivery(*sub, ev)
		}
	}
}

// Stop ends the dispatcher.
func (d *dispatcher) Stop() {
	d.stopOnce.Do(func() { close(d.stop) })
}

// Wait blocks until all in-flight deliveries have finished.
func (d *dispatcher) Wait() { d.wg.Wait() }

// Resend re-delivers the stored payload of the last record of delivery id
// under a fresh timestamp and signature, as a NEW delivery (new id,
// attempt 1). The returned record is the fresh attempt's log record.
func (d *dispatcher) Resend(id string) (DeliveryAttempt, error) {
	old, err := d.st.findDelivery(id)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	d.refreshSubscriptions()
	d.subMu.Lock()
	sub, ok := d.subs[old.Subscription]
	d.subMu.Unlock()
	if !ok {
		return DeliveryAttempt{}, fmt.Errorf("%w: subscription %q of delivery %q", ErrNotFound, old.Subscription, id)
	}
	ev := queuedEvent{event: old.Event, ts: d.now()}
	newRec := d.deliverOnce(sub, ev, []byte(old.Payload), "dl-"+randomHex(6), 1)
	return newRec, nil
}
