package secrets

import (
	"context"
	"os"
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
//
// The cause is always context.Canceled. signal.NotifyContext would cancel
// with a per-signal cause ("interrupt signal received") on Go 1.25+, and
// callers classify an interruption by errors.Is(err, context.Canceled)
// (internal/secrets, internal/resolve, commands/envmgr/synccmd), so the
// notification is wired by hand to keep that contract stable across
// toolchains.
func WithCancelSignals(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx2, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, cancelSignals...)
	stop := func() {
		signal.Stop(ch)
		cancel()
	}
	go func() {
		select {
		case <-ch:
			cancel()
		case <-ctx2.Done():
		}
	}()
	return ctx2, stop
}
