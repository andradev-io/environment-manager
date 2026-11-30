// Package exitcode is the typed exit error that commands return when they need
// an exit code other than 1 (the setup wizard, later `packages install` and
// `secrets install`). main.go honours it; any other error still exits 1.
package exitcode

import (
	"errors"
	"fmt"
	"io"
)

// Exit codes shared by the setup wizard and the install commands.
const (
	OK          = 0   // nothing failed and nothing is waiting
	Failed      = 1   // at least one part failed (the others still ran)
	Refused     = 2   // refused before doing anything (bad flags, no terminal, sudo, lock)
	NeedsPerson = 3   // no failure, but something needs a person
	Interrupted = 130 // Ctrl-C or a termination signal
)

// Error carries an exit code. Err nil means the command already printed its
// report and main prints nothing.
type Error struct {
	Code int
	Err  error
}

// New returns an *Error with the code and error (err may be nil).
func New(code int, err error) *Error { return &Error{Code: code, Err: err} }

// nilErrorText is the text of a nil *Error (a typed nil returned as an
// error): a programming mistake, reported as a failure.
const nilErrorText = "internal error: nil exit error"

func (e *Error) Error() string {
	if e == nil {
		return nilErrorText
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit code %d", e.Code)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Code is the process exit code for err: 0 for nil, the code of an *Error
// found with errors.As (codes outside 0..255 become Failed), else Failed. A
// nil *Error inside a non-nil error is Failed.
func Code(err error) int {
	if err == nil {
		return OK
	}
	var xe *Error
	if errors.As(err, &xe) && xe != nil {
		if xe.Code < 0 || xe.Code > 255 {
			return Failed
		}
		return xe.Code
	}
	return Failed
}

// Report prints err for main and returns the exit code. An ordinary error is
// printed as before this package existed: its text and a newline. An *Error
// (found with errors.As) with a nil Err prints nothing; otherwise the full
// text of err is printed. A nil *Error is printed (as an internal error) and
// gives Failed.
func Report(w io.Writer, err error) int {
	if err == nil {
		return OK
	}
	var xe *Error
	if !errors.As(err, &xe) || xe == nil || xe.Err != nil {
		_, _ = fmt.Fprintln(w, err)
	}
	return Code(err)
}
