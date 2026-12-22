package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/mcpview"
)

// guard runs f with the per-call deadline, in its own goroutine, so a handler
// that ignores its context or panics still yields an answer in time. A late
// handler is abandoned: its result is dropped (every handler is read-only).
// The returned error is a *mcpview.ToolError for a timeout, a cancellation or
// a panic, otherwise whatever f returned.
func guard[T any](s *server, ctx context.Context, what string, f func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	type outcome struct {
		v   T
		err error
	}
	done := make(chan outcome, 1) // buffered: an abandoned handler never blocks
	go func() {
		defer func() {
			if r := recover(); r != nil {
				// Only the type: a panic value may carry data from a file.
				s.log.Error("handler panicked", "call", what, "panic", fmt.Sprintf("%T", r))
				var zero T
				done <- outcome{zero, mcpview.Err(mcpview.CodeInternal, "internal error")}
			}
		}()
		v, err := f(ctx)
		if te, ok := err.(*mcpview.ToolError); ok && te == nil {
			// A collector's nil *ToolError passed on as an error is no error.
			err = nil
		}
		done <- outcome{v, err}
	}()
	select {
	case o := <-done:
		return o.v, o.err
	case <-ctx.Done():
		var zero T
		return zero, timeoutErr()
	}
}

func isContextErr(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func timeoutErr() *mcpview.ToolError {
	e := mcpview.Err(mcpview.CodeTimeout, "the call took too long or was cancelled")
	e.Hint = "the deadline is set by " + TimeoutEnv
	return e
}

// toolError turns any handler error into the ToolError sent to the client.
// Only a *mcpview.ToolError keeps its text (escaped); anything else becomes a
// bare internal error, because its text may hold paths or file contents.
func (s *server) toolError(what string, err error) *mcpview.ToolError {
	var te *mcpview.ToolError
	if errors.As(err, &te) && te != nil {
		return &mcpview.ToolError{
			Code:    mcpview.Escape(te.Code, 64),
			Message: mcpview.Escape(te.Message, 1024),
			Hint:    mcpview.Escape(te.Hint, 1024),
		}
	}
	if isContextErr(err) {
		return timeoutErr()
	}
	s.log.Error("handler failed", "call", what, "error", fmt.Sprintf("%T", err))
	return mcpview.Err(mcpview.CodeInternal, "internal error")
}
