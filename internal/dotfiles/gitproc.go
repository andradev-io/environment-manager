package dotfiles

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync/atomic"

	"github.com/andradev-io/environment-manager/internal/proc"
)

// runTree runs cmd, made by exec.CommandContext(ctx, ...), as a process
// tree (proc.Tree): detached (Unix: its own session, so its whole process
// group can be killed; Windows: no console window, and a job object that
// holds what it starts). When ctx ends before the run is over, git and
// every process it started are killed, also when git itself has already
// exited and a process it started still holds its output open (exec alone
// kills only git, and then waits cmd.WaitDelay for the output). runTree
// returns only after git has been waited for and its output is closed, so
// after a kill no process of the tree that held the output still runs; then
// the job is released. A run whose output was still held open when
// cmd.WaitDelay ran out (exec.ErrWaitDelay) has its tree killed too. When
// the kill stopped a run, the error is ctx's even if git exited 0
// (gitRunError then reports the deadline).
//
// Hardened git runs use it. The local clone and pull keep git attached to
// the terminal, where git and ssh ask their questions, and run as before.
func runTree(ctx context.Context, cmd *exec.Cmd) error {
	tree := proc.NewTree(cmd, true)
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := tree.Track(); err != nil {
		_ = tree.Kill()
		_ = cmd.Wait()
		tree.Release()
		return fmt.Errorf("could not put git under process control: %w", err)
	}
	var over, killed atomic.Bool
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		if !over.Load() {
			_ = tree.Kill() // git and its whole tree, also after git exited
			killed.Store(true)
		}
	})
	err := cmd.Wait()
	over.Store(true)
	if !stop() {
		<-done // the kill has run: the job may be released now
	} else if errors.Is(err, exec.ErrWaitDelay) {
		_ = tree.Kill() // a process git started kept the output open past the delay
	}
	tree.Release()
	if killed.Load() && err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
	}
	return err
}

// gitRun runs cmd: a hardened run as a process tree (runTree), any other the
// way exec runs it.
func gitRun(ctx context.Context, cmd *exec.Cmd, hardened bool) error {
	if hardened {
		return runTree(ctx, cmd)
	}
	return cmd.Run()
}
