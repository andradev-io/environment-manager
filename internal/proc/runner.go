package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// OS returns the Runner that starts real programs.
//
// Both methods first refuse a Spec that would let exec choose the program or
// the environment (ErrInvalidSpec; see checkSpec): Path must be absolute and
// is never searched for, Env must not be nil, and on Windows only an .exe
// that is not cmd.exe runs.
//
// Query: the program runs detached (Unix: its own session; Windows: no
// console window, and a job object holding it and what it starts), standard
// input is the null device unless Spec.Stdin is set, standard output is
// captured up to QueryOutputCap (Result.Overflow when cut; Spec.Stdout is
// ignored), standard error goes to Spec.Stderr. When limit passes
// (ErrTimeLimit) or ctx ends (ErrCanceled) the whole tree is killed: the
// process group on Unix, the job on Windows. A limit of zero or less is
// refused. A non-zero exit is a Result with no error.
//
// Attach: the program is started as is, with nothing set that would take it
// away from the terminal: no session, process group, job or hidden window,
// no context and no time limit, and nothing ever kills it. Ctrl-C reaches it
// through the terminal (Unix foreground process group, Windows console).
// Spec.Stdin, Stdout and Stderr that are *os.File are passed to the child
// unwrapped, so it gets the terminal itself; a nil Stdin is the null device.
// It returns the exit code: non-zero is (code, nil); a program ended by a
// signal (Unix) is (-1, ErrSignaled); a start failure is (-1, ErrStart).
//
// For both, the wait delay (Spec.WaitDelay, else DefaultWaitDelay) bounds how
// long output pipes are read after the program exits; a pipe still open then
// (held by a process the program started) is closed and reported as
// ErrOutputKeptOpen together with the program's real exit code. Output
// passed as an *os.File has no pipe and is never waited for.
func OS() Runner { return osRunner{} }

type osRunner struct{}

var _ Runner = osRunner{}

func (osRunner) Query(ctx context.Context, s Spec, limit time.Duration) (Result, error) {
	if err := checkSpec(s); err != nil {
		return Result{}, err
	}
	if limit <= 0 {
		return Result{}, fmt.Errorf("%w: %s: a query needs a time limit", ErrInvalidSpec, s.Path)
	}
	qctx, cancel := context.WithTimeoutCause(ctx, limit, ErrTimeLimit)
	defer cancel()

	cmd := exec.CommandContext(qctx, s.Path, s.Args...)
	cmd.Env = s.Env
	cmd.Dir = s.Dir
	delay := waitDelay(s)
	// After a kill, exec waits this long and then kills the program itself.
	cmd.WaitDelay = delay
	if s.Stdin != nil {
		cmd.Stdin = s.Stdin
	}
	stdout := &cappedBuffer{limit: QueryOutputCap}
	var out outputs
	if err := out.connect(cmd, stdout, s.Stderr); err != nil {
		return Result{}, fmt.Errorf("%w: %s: %w", ErrStart, s.Path, err)
	}
	tree := NewTree(cmd, true)

	startErr := cmd.Start()
	out.closeChildEnds()
	if startErr != nil {
		out.wait(delay)
		// exec refuses to start once the context is done: report the cause,
		// not a broken program.
		if qctx.Err() != nil {
			return Result{}, contextError(qctx, s.Path, limit)
		}
		return Result{}, fmt.Errorf("%w: %s: %w", ErrStart, s.Path, startErr)
	}
	if err := tree.Track(); err != nil {
		_ = tree.Kill()
		_ = cmd.Wait()
		tree.Release()
		out.wait(delay)
		return Result{}, fmt.Errorf("%w: %s: could not put it under process control: %w", ErrStart, s.Path, err)
	}
	waitErr := cmd.Wait()
	tree.Release()
	keptOpen := out.wait(delay)

	if qctx.Err() != nil && (waitErr != nil || keptOpen) {
		return Result{}, contextError(qctx, s.Path, limit)
	}
	code, err := exitStatus(waitErr, s.Path)
	if err != nil {
		return Result{}, err
	}
	result := Result{ExitCode: code, Stdout: stdout.data, Overflow: stdout.overflow}
	if keptOpen {
		return result, fmt.Errorf("%w: %s", ErrOutputKeptOpen, s.Path)
	}
	return result, nil
}

func (osRunner) Attach(s Spec) (int, error) {
	if err := checkSpec(s); err != nil {
		return -1, err
	}
	// exec.Command, not CommandContext, and no SysProcAttr: nothing can
	// cancel or detach the installer.
	cmd := exec.Command(s.Path, s.Args...)
	cmd.Env = s.Env
	cmd.Dir = s.Dir
	if s.Stdin != nil {
		cmd.Stdin = s.Stdin
	}
	var out outputs
	if err := out.connect(cmd, s.Stdout, s.Stderr); err != nil {
		return -1, fmt.Errorf("%w: %s: %w", ErrStart, s.Path, err)
	}
	startErr := cmd.Start()
	out.closeChildEnds()
	delay := waitDelay(s)
	if startErr != nil {
		out.wait(delay)
		return -1, fmt.Errorf("%w: %s: %w", ErrStart, s.Path, startErr)
	}
	waitErr := cmd.Wait()
	keptOpen := out.wait(delay)
	code, err := exitStatus(waitErr, s.Path)
	if err != nil {
		return code, err
	}
	if keptOpen {
		return code, fmt.Errorf("%w: %s", ErrOutputKeptOpen, s.Path)
	}
	return code, nil
}

// connect gives cmd its standard output and error.
func (o *outputs) connect(cmd *exec.Cmd, stdout, stderr io.Writer) error {
	for i, w := range []io.Writer{stdout, stderr} {
		f, err := o.add(w)
		if err != nil {
			o.closeChildEnds()
			o.wait(0)
			return err
		}
		if f == nil {
			continue
		}
		if i == 0 {
			cmd.Stdout = f
		} else {
			cmd.Stderr = f
		}
	}
	return nil
}

// exitStatus turns Wait's error into an exit code.
func exitStatus(waitErr error, path string) (int, error) {
	if waitErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		if sig, ok := signaled(exitErr.ProcessState); ok {
			return -1, fmt.Errorf("%w: %s: %s", ErrSignaled, path, sig)
		}
		return exitErr.ExitCode(), nil
	}
	return -1, fmt.Errorf("waiting for %s: %w", path, waitErr)
}

// contextError reports why a query's context (qctx) ended: its own limit, or
// the caller's context, whose cause it wraps.
func contextError(qctx context.Context, path string, limit time.Duration) error {
	cause := context.Cause(qctx)
	if errors.Is(cause, ErrTimeLimit) {
		return fmt.Errorf("%w: %s: no answer after %s, it and what it started were stopped", ErrTimeLimit, path, limit)
	}
	// qctx.Err() is context.Canceled or DeadlineExceeded even when the caller
	// gave a cause of its own; wrap both so either can be tested for.
	if err := qctx.Err(); cause != nil && !errors.Is(cause, err) {
		return fmt.Errorf("%w: %s: %w (%w)", ErrCanceled, path, err, cause)
	}
	return fmt.Errorf("%w: %s: %w", ErrCanceled, path, qctx.Err())
}
