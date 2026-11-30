package secrets

import (
	"context"
	"os/signal"
)

// WithCancelSignals returns ctx cancelled on Ctrl-C (and on SIGTERM and SIGHUP
// on Unix, Ctrl-Break on Windows) while it is in use. A never-prompt gopass
// runs in its own session (Unix) or without a console (Windows), so
// those signals do not reach it and it would outlive envmgr: cancelling the
// context lets the provider stop what it started. The signals do not end
// envmgr while caught. Call the CancelFunc as soon as gopass is done: it
// restores the previous handling (default, or ignored as under nohup). The
// signals are those of internal/resolve (readSecrets).
func WithCancelSignals(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, cancelSignals...)
}
