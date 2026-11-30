package proc

import (
	"errors"
	"time"
)

// Errors of the OS runner. Every error it returns matches exactly one of
// these with errors.Is (a cancel also matches the context's own error, see
// ErrCanceled), except a failure of Wait itself, which is rare and wrapped
// as is.
var (
	// ErrInvalidSpec: the Spec was refused before anything started (relative
	// Path, nil Env, a batch file or cmd.exe on Windows, a Query without a
	// time limit). Nothing ran.
	ErrInvalidSpec = errors.New("refused to start the program")
	// ErrStart: the program could not be started, or could not be put under
	// process control (it was then killed before it did anything useful).
	ErrStart = errors.New("could not start the program")
	// ErrTimeLimit: Query's limit passed; the program and everything it
	// started were killed.
	ErrTimeLimit = errors.New("the program did not finish in time")
	// ErrCanceled: Query's context ended first; the program and everything
	// it started were killed. The error also wraps the context's cause, so
	// errors.Is(err, context.Canceled) (or context.DeadlineExceeded, for a
	// caller's deadline) holds.
	ErrCanceled = errors.New("the program was stopped")
	// ErrOutputKeptOpen: the program exited but a process it started kept
	// its standard output or error open past the wait delay. The returned
	// exit code (and Query's captured output) are still those of the
	// program.
	ErrOutputKeptOpen = errors.New("the program exited but a process it started kept its output open")
	// ErrSignaled (Unix only): the program was ended by a signal it did not
	// get from this runner, so there is no exit code; the code returned is
	// -1. On Windows there are no signals: a program ended by Ctrl-C exits
	// with the code 0xC000013A (STATUS_CONTROL_C_EXIT), returned as a code.
	ErrSignaled = errors.New("the program was ended by a signal")
)

const (
	// QueryOutputCap is how much standard output a Query keeps; the rest is
	// read and dropped (Result.Overflow). Listings such as
	// `apt-cache pkgnames` or `nix profile list --json` can be large.
	QueryOutputCap = 32 << 20
	// DefaultWaitDelay is used when Spec.WaitDelay is zero or negative. It
	// matches the gopass reader's default.
	DefaultWaitDelay = 2 * time.Second
)
