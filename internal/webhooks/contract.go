package webhooks

import "errors"

// Resender re-queues a logged delivery through the running dispatcher. The
// stored payload is sent again as a NEW delivery (new id, attempt 1, a fresh
// timestamp and signature, the full retry policy); Resend returns that new
// id at once and the attempts run in the background.
//
// Errors: ErrNotFound (unknown delivery id, or its subscription was removed)
// and ErrQueueFull (the dispatcher cannot take more work right now).
type Resender interface {
	Resend(deliveryID string) (newDeliveryID string, err error)
}

// Errors of the subscription store and the dispatcher, wrapped with %w. The
// validation ones (ErrBadName, ErrBadURL, ErrNoEvents, ErrBadEvent) map to
// 400, ErrDuplicateName and ErrTooMany to 409, ErrNotFound to 404 and
// ErrQueueFull to 503. Their text is safe to show: no path, no secret.
var (
	ErrBadName       = errors.New("webhooks: invalid subscription name")
	ErrDuplicateName = errors.New("webhooks: a subscription with this name already exists")
	ErrTooMany       = errors.New("webhooks: too many subscriptions")
	ErrQueueFull     = errors.New("webhooks: delivery queue is full, try again later")
)
