package secrets

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/andradev-io/environment-manager/internal/proc"
)

const (
	maxValueBytes   = 1 << 20
	maxListingBytes = 32 << 20
	maxStderrBytes  = 4 << 10
)

// Context causes that tell a command limit from the batch budget.
var (
	errCommandLimit = errors.New("gopass command time limit")
	errBatchLimit   = errors.New("never-prompt batch budget")
)

// batch holds what the commands of one Read, Missing, Probe or Verify call
// share.
type batch struct {
	ctx          context.Context
	cancel       context.CancelFunc
	exe          string
	env          []string
	opts         Options
	commandLimit time.Duration
	batchLimit   time.Duration
	// callerDeadlineIsBudget: Options.BatchLimit was set and the caller's
	// deadline comes first, so reaching it is ErrBatchBudget.
	callerDeadlineIsBudget bool
	waitDelay              time.Duration
	// readValues are scrubbed from every error detail.
	readValues []string
}

func (b *batch) finish() { b.cancel() }

type commandResult struct {
	stdout         []byte
	stdoutTooLarge bool
	exitCode       int
	// stderr is what gopass printed (at most maxStderrBytes), nil when it went
	// to the terminal. Never copy it into an error as is: see exitDetail and
	// classifyShow.
	stderr []byte
}

// failure is a command that did not run to an exit code.
type failure struct {
	cause  error
	detail string
}

// run runs gopass once with args. attach connects the terminal (Interactive
// show); otherwise stdin is the null device and stderr is captured. A
// non-zero exit is a result, not a failure: callers decide what it means.
func (b *batch) run(args []string, attach bool, stdoutLimit int) (commandResult, *failure) {
	ctx, cancel := context.WithTimeoutCause(b.ctx, b.commandLimit, errCommandLimit)
	defer cancel()
	stdout := &cappedBuffer{limit: stdoutLimit}
	stderr := &cappedBuffer{limit: maxStderrBytes}
	cmd := exec.CommandContext(ctx, b.exe, args...)
	cmd.Env = b.env
	cmd.WaitDelay = b.waitDelay
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if attach {
		b.attachTerminal(cmd)
	}
	// A detached command gets its own session (Unix) or a hidden window
	// (Windows); an attached one stays in the terminal's group. Either way a
	// cancel or the time limit kills it through the tree (see proc.Tree).
	tree := proc.NewTree(cmd, !attach)
	if err := cmd.Start(); err != nil {
		return commandResult{}, b.startFailure(ctx, err)
	}
	if err := tree.Track(); err != nil {
		_ = tree.Kill()
		_ = cmd.Wait()
		tree.Release()
		return commandResult{}, &failure{cause: ErrStartFailed, detail: "could not put gopass under process control: " + err.Error()}
	}
	waitErr := cmd.Wait()
	tree.Release()
	result := commandResult{stdout: stdout.data, stdoutTooLarge: stdout.overflow}
	if !attach {
		result.stderr = stderr.data
	}
	return b.classify(ctx, result, waitErr)
}

func (b *batch) attachTerminal(cmd *exec.Cmd) {
	cmd.Stdin = nil
	cmd.Stderr = nil
	if b.opts.Stdin != nil {
		cmd.Stdin = b.opts.Stdin
	}
	if b.opts.Stderr != nil {
		cmd.Stderr = b.opts.Stderr
	}
}

func (b *batch) classify(ctx context.Context, result commandResult, waitErr error) (commandResult, *failure) {
	if waitErr == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		return result, b.contextFailure(ctx)
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		return result, &failure{cause: ErrReadFailed, detail: "gopass exited but a process it started kept its output open"}
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		result.exitCode = exitErr.ExitCode()
		return result, nil
	}
	return result, &failure{cause: ErrReadFailed, detail: waitErr.Error()}
}

// startFailure classifies a failed Start. exec refuses to start once the
// context is done, so an expired limit or a cancel is reported as such, not as
// a broken installation.
func (b *batch) startFailure(ctx context.Context, startErr error) *failure {
	if ctx.Err() != nil {
		return b.contextFailure(ctx)
	}
	return &failure{cause: ErrStartFailed, detail: startErr.Error()}
}

// contextFailure classifies a command whose context ended (ctx is that
// command's context).
func (b *batch) contextFailure(ctx context.Context) *failure {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errCommandLimit):
		return &failure{cause: ErrTimeout, detail: fmt.Sprintf("no answer after %s, gopass and what it started were stopped", b.commandLimit)}
	case errors.Is(cause, errBatchLimit), b.callerBudgetOver(ctx):
		return &failure{cause: ErrBatchBudget, detail: fmt.Sprintf("%s for all references", b.batchLimit)}
	default:
		return &failure{cause: cause, detail: "reading secrets was stopped"}
	}
}

// callerBudgetOver: ctx ended because the caller's deadline, which is the
// budget (Options.BatchLimit), passed.
func (b *batch) callerBudgetOver(ctx context.Context) bool {
	return b.callerDeadlineIsBudget && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// cappedBuffer keeps at most limit bytes and swallows the rest, so gopass
// never blocks or fails on a full pipe.
type cappedBuffer struct {
	limit    int
	data     []byte
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	kept := p
	if room := c.limit - len(c.data); len(p) > room {
		c.overflow = true
		kept = p[:max(room, 0)]
	}
	c.data = append(c.data, kept...)
	return len(p), nil
}
