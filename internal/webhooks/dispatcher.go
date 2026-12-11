package webhooks

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

const (
	// intakeCap bounds the events between Emit and the dispatcher loop. Emit
	// never blocks the hub: a full intake drops the event (logged).
	intakeCap = 256
	// queueCap bounds the deliveries one subscription holds waiting, for a
	// slot or for their retry time (decision D13). A full queue drops the
	// event for that subscription only (logged).
	queueCap = 256
	// maxInFlightPerSub bounds the attempts one subscription has running at
	// once. A delivery waiting for its retry holds no slot.
	maxInFlightPerSub = 4
	backoffBase       = 10 * time.Second
	backoffCap        = 5 * time.Minute
	retryWindow       = 24 * time.Hour
)

// ErrNotRunning is what Resend answers once the dispatcher is stopped (or was
// never started). It matches ErrQueueFull: no delivery can be taken now.
var ErrNotRunning error = refinedError{"webhooks: webhook delivery is not running", ErrQueueFull}

// clock is the dispatcher's time source: tests replace it, so a day of
// retries runs without waiting and the schedule they see is exact.
type clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) timer
}

// timer is a scheduled retry. Stop reports false when f has run or will run.
type timer interface{ Stop() bool }

type realClock struct{}

func (realClock) Now() time.Time                            { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) timer { return time.AfterFunc(d, f) }

// defaultBackoff is exponential: 10 s, 20 s, 40 s, ... capped at 5 min.
func defaultBackoff(attempt int) time.Duration {
	d := backoffBase
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= backoffCap {
			return backoffCap
		}
	}
	return d
}

// queuedEvent is one event between Emit and the dispatcher loop. fields hold
// the allowed payload fields only, already cleaned.
type queuedEvent struct {
	event  string
	fields map[string]string
	ts     time.Time
}

// deliveryState says where a delivery is; it changes only under
// dispatcher.mu, and whoever sets stateDone ends the delivery: writes its
// last record (unless the attempt goroutine already did) and calls live.Done.
type deliveryState int

const (
	stateReady   deliveryState = iota // in its queue's ready list, waiting for a slot
	stateRunning                      // an attempt is in flight; it holds a slot
	stateWaiting                      // waiting for its retry time; it holds no slot
	stateDone
)

// delivery is one event on its way to one subscription, through all of its
// attempts.
type delivery struct {
	id       string
	event    string
	resendOf string
	payload  []byte
	sub      Subscription // as last read: re-read before every attempt
	attempt  int          // the number of the next attempt, from 1
	firstAt  time.Time    // when attempt 1 was made: the retry window starts there
	queue    *subQueue
	state    deliveryState
	timer    timer // while waiting for a retry
}

// record returns the log record of attempt dl.attempt, made or due at at.
func (dl *delivery) record(at time.Time) DeliveryAttempt {
	return DeliveryAttempt{
		ID: dl.id, Subscription: dl.sub.ID, Event: dl.event, Attempt: dl.attempt,
		TS: at.UTC().Format(time.RFC3339), Payload: string(dl.payload), ResendOf: dl.resendOf,
	}
}

// ended returns the record that ends dl without making the attempt that was
// due, for reason. It has no HTTP status: nothing was sent.
func (dl *delivery) ended(at time.Time, reason string) DeliveryAttempt {
	rec := dl.record(at)
	rec.Status = StatusFailed
	rec.Error = reason
	return rec
}

// subQueue holds the unfinished deliveries of one subscription.
type subQueue struct {
	id      string
	ready   []*delivery            // waiting for a slot, oldest first
	waiting map[*delivery]struct{} // waiting for their retry time
	running int                    // attempts in flight, at most maxInFlightPerSub
}

// held counts the deliveries waiting in the queue, for a slot or for a
// retry: what queueCap bounds.
func (q *subQueue) held() int { return len(q.ready) + len(q.waiting) }

func (q *subQueue) idle() bool { return q.held() == 0 && q.running == 0 }

// dispatcher turns emitted events into signed deliveries: one per
// subscription that lists the event, each with its own retry chain. It is
// created by New; Stop ends it.
type dispatcher struct {
	st       *store
	client   *httpDelivery
	log      *log.Logger
	clock    clock
	backoff  func(attempt int) time.Duration
	deadline time.Duration // the retry window (24 h; shortened in tests)

	intake    chan queuedEvent
	quit      chan struct{} // closed by Stop: the loop returns
	loopDone  chan struct{} // closed when the loop has returned
	startOnce sync.Once
	stopOnce  sync.Once

	// live counts what Stop and Wait wait for: each event Emit took until it
	// is dispatched, and each delivery until its last record is written.
	live sync.WaitGroup

	mu       sync.Mutex
	stopping bool                 // set by Stop: nothing is taken or started any more
	queues   map[string]*subQueue // per subscription id, while it holds deliveries
	subs     []Subscription       // the last good read of subscriptions.json
	stopped  int                  // deliveries ended by the stop before an attempt
}

// newDispatcher builds a dispatcher on parentDir's storage with the
// production timings; start runs it.
func newDispatcher(parentDir string, logger *log.Logger) *dispatcher {
	if logger == nil {
		logger = log.Default()
	}
	st := newStore(parentDir, nil)
	st.log = logger
	return &dispatcher{
		st:       st,
		client:   newHTTPDelivery(attemptTimeout),
		log:      logger,
		clock:    realClock{},
		backoff:  defaultBackoff,
		deadline: retryWindow,
		intake:   make(chan queuedEvent, intakeCap),
		quit:     make(chan struct{}),
		loopDone: make(chan struct{}),
		queues:   map[string]*subQueue{},
	}
}

// start runs the dispatcher loop (once).
func (d *dispatcher) start() {
	d.startOnce.Do(func() { go d.loop() })
}

// emit takes one event without blocking the hub. Only the allowed payload
// fields are kept, cleaned (decision D15). A stopped dispatcher ignores the
// event; a full intake drops it (logged).
func (d *dispatcher) emit(event string, fields map[string]string) {
	ev := queuedEvent{event: event, fields: allowedFields(fields), ts: d.clock.Now()}
	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		return
	}
	d.live.Add(1) // before the send: the loop may take the event at once
	select {
	case d.intake <- ev:
		d.mu.Unlock()
		return
	default:
	}
	d.live.Done()
	d.mu.Unlock()
	d.log.Printf("webhooks: event queue is full; dropped event %q", event)
}

// loop is the dispatcher goroutine: it turns events into deliveries.
func (d *dispatcher) loop() {
	defer close(d.loopDone)
	for {
		select {
		case <-d.quit:
			return
		case ev := <-d.intake:
			d.dispatch(append([]queuedEvent{ev}, d.drainIntake()...))
		}
	}
}

// drainIntake takes the events waiting in the intake, without blocking.
func (d *dispatcher) drainIntake() []queuedEvent {
	var out []queuedEvent
	for len(out) < intakeCap {
		select {
		case ev := <-d.intake:
			out = append(out, ev)
		default:
			return out
		}
	}
	return out
}

// dispatch turns a batch of events into deliveries: one for every
// subscription that lists the event (decision D13). Subscriptions are read
// once per batch, so one created a moment ago gets the next event.
func (d *dispatcher) dispatch(batch []queuedEvent) {
	if len(batch) == 0 {
		return
	}
	subs := d.refreshSubscriptions()
	var notes []string
	for _, ev := range batch {
		notes = append(notes, d.fanOut(subs, ev)...)
	}
	for range batch {
		d.live.Done() // the event's deliveries are counted by now
	}
	for _, n := range notes {
		d.log.Print(n)
	}
}

// fanOut admits ev into the queue of every subscription in subs that lists
// it, and returns the log lines for the queues that were full.
func (d *dispatcher) fanOut(subs []Subscription, ev queuedEvent) []string {
	var targets []Subscription
	for _, sub := range subs {
		if lists(sub, ev.event) {
			targets = append(targets, sub)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	payload, err := buildPayload(ev.event, ev.fields, ev.ts)
	if err != nil {
		return []string{fmt.Sprintf("webhooks: could not build the payload of event %q: %v", ev.event, err)}
	}
	var drops []string
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, sub := range targets {
		if _, err := d.admitLocked(sub, ev.event, payload, ""); err != nil {
			drops = append(drops, fmt.Sprintf("webhooks: subscription %q already holds %d waiting deliveries; dropped event %q", sub.Name, queueCap, ev.event))
		}
	}
	return drops
}

// lists reports whether sub subscribes to event.
func lists(sub Subscription, event string) bool {
	for _, e := range sub.Events {
		if e == event {
			return true
		}
	}
	return false
}

// refreshSubscriptions reads subscriptions.json, so a change made by the
// panel or the CLI applies without a restart. When the file cannot be read
// the last good list stays in use.
func (d *dispatcher) refreshSubscriptions() []Subscription {
	subs, err := d.st.ListSubscriptions()
	d.mu.Lock()
	if err == nil {
		d.subs = subs
	} else {
		subs = d.subs
	}
	d.mu.Unlock()
	if err != nil {
		d.log.Printf("webhooks: could not read the subscriptions; using the last good list: %v", err)
	}
	return subs
}

// admitLocked queues a new delivery of payload to sub and starts it if a
// slot is free. A queue that already holds queueCap waiting deliveries
// refuses with ErrQueueFull. A delivery admitted while stopping is not
// started: Stop records it as not sent.
func (d *dispatcher) admitLocked(sub Subscription, event string, payload []byte, resendOf string) (string, error) {
	q := d.queues[sub.ID]
	if q == nil {
		q = &subQueue{id: sub.ID, waiting: map[*delivery]struct{}{}}
		d.queues[sub.ID] = q
	}
	if q.held() >= queueCap {
		return "", ErrQueueFull
	}
	dl := &delivery{id: newDeliveryID(), event: event, resendOf: resendOf, payload: payload,
		sub: sub, attempt: 1, queue: q, state: stateReady}
	q.ready = append(q.ready, dl)
	d.live.Add(1)
	d.startLocked(q)
	return dl.id, nil
}

// startLocked gives the free slots of q to its oldest ready deliveries.
func (d *dispatcher) startLocked(q *subQueue) {
	for !d.stopping && q.running < maxInFlightPerSub && len(q.ready) > 0 {
		dl := q.ready[0]
		q.ready[0] = nil
		q.ready = q.ready[1:]
		dl.state = stateRunning
		q.running++
		go d.run(dl)
	}
}

// forgetIfIdleLocked drops the queue of a subscription that holds nothing,
// so removed subscriptions leave nothing behind.
func (d *dispatcher) forgetIfIdleLocked(q *subQueue) {
	if q.idle() && d.queues[q.id] == q {
		delete(d.queues, q.id)
	}
}

// run makes one attempt of dl, records it and settles what comes next.
func (d *dispatcher) run(dl *delivery) {
	rec, wait, final := d.attempt(dl)
	d.record(rec)
	d.settle(dl, wait, final)
}

// attempt makes attempt dl.attempt and returns its record, how long to wait
// before the next attempt, and whether the delivery ends here (decision
// D13): delivered on a 2xx; failed on a redirect, a URL the rules refuse or
// when the next attempt would fall outside the retry window; pending with
// NextRetryAt otherwise. A subscription removed meanwhile ends the delivery
// before anything is sent.
func (d *dispatcher) attempt(dl *delivery) (DeliveryAttempt, time.Duration, bool) {
	if d.subscriptionGone(dl) {
		d.log.Printf("webhooks: delivery %s of %q ended before attempt %d: subscription %q was removed", dl.id, dl.event, dl.attempt, dl.sub.Name)
		return dl.ended(d.clock.Now(), reasonRemoved), 0, true
	}
	at := d.clock.Now()
	if dl.attempt == 1 {
		dl.firstAt = at
	}
	code, err := d.client.send(dl.sub.URL, dl.sub.Secret, at.Unix(), dl.payload)
	rec := dl.record(at)
	rec.HTTPStatus = code
	if err == nil && code >= 200 && code < 300 {
		rec.Status = StatusDelivered
		return rec, 0, true
	}
	rec.Status = StatusFailed
	rec.Error = failureReason(code, err)
	if !retryable(code, err) {
		d.logFailed(dl, rec.Error)
		return rec, 0, true
	}
	wait := d.backoff(dl.attempt)
	next := d.clock.Now().Add(wait)
	if next.Sub(dl.firstAt) > d.deadline {
		d.logFailed(dl, rec.Error)
		return rec, 0, true
	}
	rec.Status = StatusPending
	rec.NextRetryAt = next.UTC().Format(time.RFC3339)
	return rec, wait, false
}

func (d *dispatcher) logFailed(dl *delivery, reason string) {
	d.log.Printf("webhooks: delivery %s of %q to subscription %q failed after %d attempt(s): %s", dl.id, dl.event, dl.sub.Name, dl.attempt, reason)
}

// subscriptionGone re-reads dl's subscription before an attempt (decision
// D13): a removed one is never called again, and a changed URL or secret
// applies at once. When the file cannot be read the last copy is used.
func (d *dispatcher) subscriptionGone(dl *delivery) bool {
	sub, err := d.st.subscriptionByID(dl.sub.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		return true
	case err != nil:
		d.log.Printf("webhooks: could not re-read subscription %q before delivery %s; using the last copy: %v", dl.sub.Name, dl.id, err)
	default:
		dl.sub = sub
	}
	return false
}

// record appends records to the delivery log; a storage failure is logged,
// never fatal to the delivery.
func (d *dispatcher) record(recs ...DeliveryAttempt) {
	if err := d.st.appendDeliveries(recs...); err != nil {
		d.log.Printf("webhooks: could not record %d delivery attempt(s): %v", len(recs), err)
	}
}

// settle moves dl on after an attempt: it ends, or it waits for its retry
// time holding no slot (decision D13). The slot goes to the next ready
// delivery of the subscription.
func (d *dispatcher) settle(dl *delivery, wait time.Duration, final bool) {
	d.mu.Lock()
	q := dl.queue
	q.running--
	stopped := false
	switch {
	case final:
		dl.state = stateDone
	case d.stopping:
		// A retry was due; the hub stops first.
		dl.state = stateDone
		dl.attempt++
		d.stopped++
		stopped = true
	default:
		dl.attempt++
		dl.state = stateWaiting
		q.waiting[dl] = struct{}{}
		dl.timer = d.clock.AfterFunc(wait, func() { d.retryDue(dl) })
	}
	d.startLocked(q)
	d.forgetIfIdleLocked(q)
	d.mu.Unlock()
	switch {
	case stopped:
		d.endStopped([]*delivery{dl})
	case final:
		d.live.Done()
	}
}

// retryDue runs when dl's retry time has come: dl waits for a slot again,
// or ends when the hub is stopping.
func (d *dispatcher) retryDue(dl *delivery) {
	d.mu.Lock()
	if dl.state != stateWaiting { // ended by Stop, which stopped the timer first
		d.mu.Unlock()
		return
	}
	q := dl.queue
	delete(q.waiting, dl)
	dl.timer = nil
	if d.stopping {
		dl.state = stateDone
		d.stopped++
		d.forgetIfIdleLocked(q)
		d.mu.Unlock()
		d.endStopped([]*delivery{dl})
		return
	}
	dl.state = stateReady
	q.ready = append(q.ready, dl)
	d.startLocked(q)
	d.mu.Unlock()
}

// Stop ends the dispatcher (decision D13). It stops taking events, lets the
// attempts in flight finish (each is bounded by attemptTimeout), records
// every delivery still waiting for an attempt, for a slot or for its retry,
// as failed "hub stopped before the next attempt", and returns when nothing
// of the dispatcher is left running. Later calls return at once once the
// first has finished.
func (d *dispatcher) Stop() {
	d.stopOnce.Do(d.stop)
}

func (d *dispatcher) stop() {
	d.mu.Lock()
	d.stopping = true // from here on Emit and Resend refuse and no attempt starts
	d.mu.Unlock()
	close(d.quit)
	d.startOnce.Do(func() { close(d.loopDone) }) // never started: no loop to wait for
	<-d.loopDone
	// Events taken before Stop that the loop did not reach become
	// deliveries too, so they are recorded as not sent instead of vanishing.
	for batch := d.drainIntake(); len(batch) > 0; batch = d.drainIntake() {
		d.dispatch(batch)
	}
	d.mu.Lock()
	ended := d.takeWaitingLocked()
	d.mu.Unlock()
	d.endStopped(ended)
	d.live.Wait()
	d.mu.Lock()
	n := d.stopped
	d.mu.Unlock()
	if n > 0 {
		d.log.Printf("webhooks: stopped; %d delivery(ies) waiting for an attempt recorded as failed: %s", n, reasonHubStopped)
	}
}

// takeWaitingLocked takes every delivery waiting for an attempt off its
// queue for Stop: the ready ones, and the ones waiting for a retry whose
// timer it stops before it fires. A timer that already fired leaves its
// delivery to retryDue, which ends it the same way.
func (d *dispatcher) takeWaitingLocked() []*delivery {
	var out []*delivery
	for _, q := range d.queues {
		for _, dl := range q.ready {
			dl.state = stateDone
			out = append(out, dl)
		}
		q.ready = nil
		for dl := range q.waiting {
			if dl.timer.Stop() {
				delete(q.waiting, dl)
				dl.timer = nil
				dl.state = stateDone
				out = append(out, dl)
			}
		}
		d.forgetIfIdleLocked(q)
	}
	d.stopped += len(out)
	return out
}

// endStopped records the deliveries the stop ended before their next
// attempt, in one write, and lets Stop go on.
func (d *dispatcher) endStopped(dls []*delivery) {
	if len(dls) == 0 {
		return
	}
	now := d.clock.Now()
	recs := make([]DeliveryAttempt, len(dls))
	for i, dl := range dls {
		recs[i] = dl.ended(now, reasonHubStopped)
	}
	d.record(recs...)
	for range dls {
		d.live.Done()
	}
}

// Wait blocks until every event taken has been dispatched and every
// delivery has ended (delivered, failed for good or stopped). A delivery
// waiting for its retry keeps it waiting until its timer fires.
func (d *dispatcher) Wait() { d.live.Wait() }

// Resend re-queues delivery id as a new delivery (decision D14): new id,
// attempt 1, ResendOf set, a fresh timestamp and signature, the full retry
// policy. It returns the new id at once; the attempts run in the
// background. An unknown delivery or a removed subscription is ErrNotFound,
// a full queue ErrQueueFull and a stopped dispatcher ErrNotRunning.
func (d *dispatcher) Resend(id string) (string, error) {
	if d.isStopping() {
		return "", ErrNotRunning
	}
	old, sub, payload, err := d.st.resendSource(id)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping {
		return "", ErrNotRunning
	}
	return d.admitLocked(sub, old.Event, payload, old.ID)
}

func (d *dispatcher) isStopping() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stopping
}
