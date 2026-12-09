package webhooks

import (
	"io"
	"log"
)

// discardLogger returns a logger that discards everything (the remote package
// keeps its own; this leaf cannot import it).
func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// Emit queues one event through the notifier wrapper, so tests can drive the
// dispatcher the same way production emit points do.
func (d *dispatcher) Emit(event string, fields map[string]string) {
	(&dispatcherNotifier{d}).Emit(event, fields)
}
