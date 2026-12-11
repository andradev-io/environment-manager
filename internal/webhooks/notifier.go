package webhooks

import "log"

// Notifier is the emit-side API the hub uses. All methods are nil-safe at
// the call site: a nil *Notifier is valid and drops events silently, so the
// hub works with no notifier configured.
type Notifier interface {
	Emit(event string, fields map[string]string)
}

// The notifier New returns is the one the hub holds and the one the web API
// re-queues deliveries through.
var (
	_ Notifier = (*dispatcherNotifier)(nil)
	_ Resender = (*dispatcherNotifier)(nil)
)

// New creates the notifier and starts the dispatcher goroutine reading
// parentDir's storage. Delivery is best-effort: a full queue drops the event
// (logged). Call Stop on shutdown.
func New(parentDir string, logger *log.Logger) *dispatcherNotifier {
	d := newDispatcher(parentDir, logger)
	d.start()
	return &dispatcherNotifier{d}
}

// dispatcherNotifier is the Notifier handed to the hub and the Resender the
// web layer reaches through it; it hides the dispatcher internals.
type dispatcherNotifier struct {
	d *dispatcher
}

// Emit queues one event without blocking. Fields carry ids and names only;
// any field other than machine, profile, variable, op, error, user and ip is
// dropped at once (decision D15). A nil or stopped notifier does nothing.
func (n *dispatcherNotifier) Emit(event string, fields map[string]string) {
	if n == nil || n.d == nil {
		return
	}
	n.d.emit(event, fields)
}

// Stop ends the dispatcher: no event is taken any more, attempts in flight
// finish, deliveries waiting for an attempt are recorded as failed "hub
// stopped before the next attempt". It returns when nothing is left running
// and may be called more than once.
func (n *dispatcherNotifier) Stop() {
	if n == nil || n.d == nil {
		return
	}
	n.d.Stop()
}

// Resend re-queues a logged delivery as a new one through the running
// dispatcher and returns its id (the panel's "send again"; decision D14).
func (n *dispatcherNotifier) Resend(deliveryID string) (string, error) {
	if n == nil || n.d == nil {
		return "", ErrNotRunning
	}
	return n.d.Resend(deliveryID)
}
