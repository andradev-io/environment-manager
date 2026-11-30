package prompt

import (
	"errors"
	"fmt"
)

// ErrStaleInput is matched by DiscardTypedAhead's error: input typed before
// the question could not be thrown away, so an answer read now might not be
// one given to the question. A caller that must not act on such an answer
// asks nothing and changes nothing.
var ErrStaleInput = errors.New("input typed before the question could not be discarded")

// discardTerminal is the terminal side of DiscardTypedAhead (tests replace
// it): the queue of a Unix tty or the Windows console input buffer, through
// the same discardInput SecretReader uses. On a file that is not a
// terminal it touches nothing and reports nothing.
var discardTerminal = discardInput

// DiscardTypedAhead throws away what was typed or pasted before a question
// is asked, so that it cannot answer the question: the bytes this Reader
// kept from a cancelled read, and what the terminal has queued for its file
// (a Unix tty's input queue, the Windows console input buffer). It returns
// how many were thrown away (a partial line may not be counted). Call it
// right before printing the question. Echo is left as it is, so the answer
// typed afterwards stays visible; on a Unix tty text typed ahead was
// already echoed and cannot be taken back from the screen.
//
// On a file that is not a terminal (a pipe, a file: tests and scripts)
// nothing is discarded but what the Reader kept. The error matches
// ErrStaleInput when the queue could not be flushed, or when a cancelled
// read is still waiting (Windows console, see Reader) and would take the
// next input itself. SecretReader is unchanged; it discards on its own.
func (r *Reader) DiscardTypedAhead() (int, error) {
	if r == nil || r.f == nil {
		return 0, nil
	}
	if r.Pending() {
		return 0, fmt.Errorf("%w: an earlier read of this input is still waiting", ErrStaleInput)
	}
	n := r.discardHeld()
	queued, err := discardTerminal(r.f)
	if err != nil {
		return n + queued, fmt.Errorf("%w: %v", ErrStaleInput, err)
	}
	return n + queued, nil
}
