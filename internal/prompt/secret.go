package prompt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
)

// ErrCannotHide: hidden input is not possible on this input (not a terminal,
// a mintty or Git Bash pty, a system without the needed terminal calls).
// ReadSecret then reads nothing and prints nothing: it never falls back to
// visible input.
var ErrCannotHide = errors.New("this terminal cannot hide what you type")

// ErrInterrupted: Ctrl-C or a termination signal (or Restore) ended a hidden
// read. errors.Is(err, context.Canceled) is also true, so code that treats a
// cancelled context as "interrupted" needs nothing more.
var ErrInterrupted error = interruptedError{}

type interruptedError struct{}

func (interruptedError) Error() string        { return "interrupted" }
func (interruptedError) Is(target error) bool { return target == context.Canceled }

// errSecretBusy: a second ReadSecret started while one was running.
var errSecretBusy = errors.New("prompt: a hidden read is already running")

// SecretReader reads one line of hidden input (an API key) through a Reader,
// normally the one Reader of the whole run, so the rules of Reader hold: no
// read-ahead, nothing pending after an answer.
//
// While it reads, echo is off and nothing else of the terminal is changed
// (line editing and Ctrl-C keep working). Echo is turned on again on every
// way out: an answer, an error, end of input, a cancelled context, Ctrl-C or
// a termination signal (caught only while the read runs; afterwards the
// process's own handling applies again), and Restore. The value is never
// printed, logged or put in an error.
//
// Where echo cannot be turned off (not a terminal, a mintty or Git Bash
// pty), ReadSecret refuses with ErrCannotHide before printing anything.
//
// Once echo is off, input typed before the prompt appeared is discarded
// (DiscardedNote says so): what the Reader kept and what the terminal queued
// (a Unix tty's input queue, the Windows console input buffer). A Unix tty
// echoes such text as it arrives, while echo is still on, and that cannot
// be taken back; the Windows console echoes only what a read takes, so text
// typed ahead there was not shown. A line at or above the terminal's line
// limit (hiddenLineLimit) may have been cut and is refused (ErrLineTooLong).
type SecretReader struct {
	In  *Reader
	Out io.Writer // the prompt (stderr); nil: io.Discard
	// Indent is printed before the prompt text (the wizard's "  ").
	Indent string

	mu      sync.Mutex
	active  bool
	restore func() error       // turns echo on again; nil when it is on
	cancel  context.CancelFunc // ends the running read
	hooked  bool               // Restore ended the running read

	// testing knobs; nil: the real ones
	check   func(*os.File) error
	hide    func(*os.File) (restore func() error, err error)
	discard func(*os.File) (int, error)
	notify  func(chan<- os.Signal)
	stop    func(chan<- os.Signal)
}

// DiscardedNote is printed before the hidden prompt when input typed before
// it was thrown away. Text the terminal already echoed cannot be taken back.
const DiscardedNote = "(what was typed before this prompt was discarded; type the key now)"

// NewSecretReader returns a SecretReader that reads through in (shared with
// the line and menu questions) and prompts on out.
func NewSecretReader(in *Reader, out io.Writer) *SecretReader {
	return &SecretReader{In: in, Out: out}
}

// CanHide reports whether typed input on f can be hidden: nil if so, else an
// error wrapping ErrCannotHide that says why.
func CanHide(f *os.File) error {
	if f == nil {
		return fmt.Errorf("%w: the input is not a terminal", ErrCannotHide)
	}
	if IsCygwinTerminal(f) {
		return fmt.Errorf("%w: mintty and Git Bash do not let a program turn off echo; use Windows Terminal or the Windows console", ErrCannotHide)
	}
	return canHide(f)
}

// ReadSecret prints Indent, text and " (input hidden): " on Out, reads one
// line with echo off and returns it without the line end (not trimmed).
// Errors: ErrCannotHide (nothing printed or read), ctx.Err(), ErrInterrupted,
// ErrEndOfInput, ErrLineTooLong, or a read error. None of them holds what was
// typed.
func (s *SecretReader) ReadSecret(ctx context.Context, text string) (string, error) {
	if s == nil || s.In == nil {
		return "", fmt.Errorf("%w: no input", ErrCannotHide)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f := s.In.File()
	check := s.check
	if check == nil {
		check = CanHide
	}
	if err := check(f); err != nil {
		return "", err
	}
	out := s.Out
	if out == nil {
		out = io.Discard
	}

	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := s.begin(cancel); err != nil {
		return "", err
	}
	if s.In.Pending() {
		// A read left waiting by a cancel (Windows console) would take what
		// is typed next, with echo as it was when it started. (Checked once
		// this read owns the reader: a running ReadLine holds its lock.)
		s.end()
		return "", fmt.Errorf("%w: an earlier read of this input is still waiting", ErrCannotHide)
	}
	// Signals are caught before echo goes off, so none can end the process
	// between the two; deferred calls run in reverse, so echo is on again
	// (end) before the subscription ends.
	sigc := make(chan os.Signal, 1)
	s.subscribe(sigc)
	defer s.unsubscribe(sigc)
	defer s.end()
	var interrupted atomic.Bool
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-sigc:
			interrupted.Store(true)
			cancel()
		case <-readCtx.Done():
		}
	}()
	defer func() {
		cancel()
		<-watchDone
	}()

	hide := s.hide
	if hide == nil {
		hide = hideInput
	}
	restore, err := hide(f)
	if err != nil {
		return "", fmt.Errorf("%w: cannot turn off echo (%v)", ErrCannotHide, err)
	}
	if !s.setRestore(restore) {
		// Restore ran between begin and here: put echo back, read nothing.
		_ = restore()
		return "", ErrInterrupted
	}

	// Echo is off now: throw away what was typed or pasted before the prompt
	// (what this Reader kept, and what the terminal queued), so a stray line
	// is never taken as the key. Before the prompt is printed, so nothing the
	// person types for it is lost.
	discard := s.discard
	if discard == nil {
		discard = discardInput
	}
	queued, _ := discard(f)
	if s.In.discardHeld()+queued > 0 {
		fmt.Fprintln(out, s.Indent+DiscardedNote)
	}

	fmt.Fprint(out, s.Indent+Printable(text)+" (input hidden): ")
	line, rerr := s.In.ReadLine(readCtx)
	if rerr == nil && len(line) >= hiddenLineLimit {
		// The terminal cuts a line at its limit: what was read may not be
		// what was typed.
		rerr = ErrLineTooLong
	}
	// Echo is off, so the Enter the person typed was not shown either.
	fmt.Fprintln(out)
	if err := s.restoreEcho(); err != nil {
		fmt.Fprintf(out, "envmgr: could not turn echo back on (%v); the terminal may not show what you type until it is reset\n", err)
	}

	switch {
	case interrupted.Load() || s.wasHooked():
		return "", ErrInterrupted
	case ctx.Err() != nil:
		return "", ctx.Err()
	case rerr == nil:
		return line, nil
	case errors.Is(rerr, io.EOF):
		return "", ErrEndOfInput
	case errors.Is(rerr, ErrLineTooLong):
		return "", ErrLineTooLong
	default:
		return "", rerr
	}
}

// Restore turns echo on again and ends a running ReadSecret (which then
// returns ErrInterrupted). It is safe to call at any time, from any
// goroutine, any number of times; without a running read it does nothing.
// Wire it to the setup runner's Options.BeforeExit so that a second Ctrl-C,
// which exits at once, leaves the terminal as it was.
func (s *SecretReader) Restore() {
	if s == nil {
		return
	}
	s.mu.Lock()
	restore, cancel := s.restore, s.cancel
	s.restore = nil
	if s.active {
		s.hooked = true
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if restore != nil {
		_ = restore()
	}
}

func (s *SecretReader) begin(cancel context.CancelFunc) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active {
		return errSecretBusy
	}
	s.active, s.hooked, s.cancel, s.restore = true, false, cancel, nil
	return nil
}

func (s *SecretReader) end() {
	s.mu.Lock()
	restore := s.restore
	s.active, s.cancel, s.restore = false, nil, nil
	s.mu.Unlock()
	if restore != nil { // only on a path that returned before restoreEcho
		_ = restore()
	}
}

// setRestore records how to turn echo on again; false when Restore already
// ended this read.
func (s *SecretReader) setRestore(restore func() error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hooked {
		return false
	}
	s.restore = restore
	return true
}

// restoreEcho turns echo on again unless Restore already did.
func (s *SecretReader) restoreEcho() error {
	s.mu.Lock()
	restore := s.restore
	s.restore = nil
	s.mu.Unlock()
	if restore == nil {
		return nil
	}
	return restore()
}

func (s *SecretReader) wasHooked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hooked
}

func (s *SecretReader) subscribe(c chan os.Signal) {
	if s.notify != nil {
		s.notify(c)
		return
	}
	signal.Notify(c, secretSignals...)
}

func (s *SecretReader) unsubscribe(c chan os.Signal) {
	if s.stop != nil {
		s.stop(c)
		return
	}
	signal.Stop(c)
}
