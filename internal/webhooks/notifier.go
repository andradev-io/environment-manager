package webhooks

import (
	"context"
	"log"
	"sync"
	"time"
)

// Notifier is the emit-side API the hub uses. All methods are nil-safe at
// the call site: a nil *Notifier is valid and drops events silently, so the
// hub works with no notifier configured.
type Notifier interface {
	Emit(event string, fields map[string]string)
}

// queuedEvent is one event waiting in the dispatcher queue.
type queuedEvent struct {
	event  string
	fields map[string]string
	ts     time.Time
}

// dispatcher consumes the event queue, matches events to subscriptions and
// runs deliveries with retries. It is created by New; Stop ends it.
type dispatcher struct {
	st     *store
	client *httpDelivery
	queue  chan queuedEvent

	// ctx ends at Stop: it stops the loop, cuts attempts in flight short and
	// wakes deliveries waiting for a retry.
	ctx       context.Context
	cancel    context.CancelFunc
	startOnce sync.Once
	stopOnce  sync.Once
	loopDone  chan struct{} // closed when the loop goroutine has returned

	mu       sync.Mutex
	idle     *sync.Cond     // signalled when pending drops to zero
	stopped  bool           // set by Stop; enqueue refuses from then on
	pending  int            // events in the queue plus deliveries not yet finished
	subs     []Subscription // cache of subscriptions.json
	inFlight map[string]int // running deliveries per subscription id

	log      *log.Logger
	now      func() time.Time
	sleep    func(ctx context.Context, dur time.Duration) bool // false: ctx ended first
	backoff  func(attempt int) time.Duration
	deadline time.Duration // total retry window (24h; shortened in tests)
}

const (
	queueCap    = 256
	backoffBase = 10 * time.Second
	backoffCap  = 5 * time.Minute
	retryWindow = 24 * time.Hour
)

// newDispatcher builds a dispatcher on parentDir's storage with the
// production timings; start runs it.
func newDispatcher(parentDir string, logger *log.Logger) *dispatcher {
	if logger == nil {
		logger = log.Default()
	}
	d := &dispatcher{
		st:       newStore(parentDir, nil),
		client:   newHTTPDelivery(),
		queue:    make(chan queuedEvent, queueCap),
		loopDone: make(chan struct{}),
		inFlight: map[string]int{},
		log:      logger,
		now:      time.Now,
		sleep:    realSleep,
		backoff:  defaultBackoff,
		deadline: retryWindow,
	}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	d.idle = sync.NewCond(&d.mu)
	return d
}

// New creates the notifier and starts the dispatcher goroutine reading
// parentDir's storage. Full queue drops the event (logged, best-effort by
// design). Call Stop on shutdown.
func New(parentDir string, logger *log.Logger) *dispatcherNotifier {
	d := newDispatcher(parentDir, logger)
	d.start()
	return &dispatcherNotifier{d}
}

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

// dispatcherNotifier is the exported Notifier handed to the hub and the web
// layer; it hides the dispatcher internals.
type dispatcherNotifier struct {
	d *dispatcher
}

// Emit queues one event (non-blocking; a full queue drops it). A nil
// notifier is valid and does nothing.
func (n *dispatcherNotifier) Emit(event string, fields map[string]string) {
	if n == nil || n.d == nil {
		return
	}
	ev := queuedEvent{event: event, ts: n.d.now()}
	if fields != nil {
		ev.fields = make(map[string]string, len(fields))
		for k, v := range fields {
			ev.fields[k] = v // copy: emit points may reuse the map
		}
	}
	n.d.enqueue(ev)
}

// Stop ends the dispatcher goroutine and the deliveries in flight, and
// returns when they are gone.
func (n *dispatcherNotifier) Stop() {
	if n == nil || n.d == nil {
		return
	}
	n.d.Stop()
}

// Resend re-delivers the stored payload of delivery id with a fresh
// timestamp and signature and logs the new attempt (the panel's
// "send again"; phase D design note section 4).
func (n *dispatcherNotifier) Resend(id string) (DeliveryAttempt, error) {
	if n == nil || n.d == nil {
		return DeliveryAttempt{}, ErrNotFound
	}
	return n.d.Resend(id)
}
