//go:build unix

package proc

import (
	"os"
	"os/exec"
	"syscall"
)

// Tree controls a started program and what it starts (moved from
// internal/secrets). Detached commands run in their own session, so a kill
// reaches the whole process group. Attached commands stay in the terminal's
// foreground group so they can read the terminal; killing that group would
// kill envmgr and the shell's pipeline too, so only the program itself is
// killed (Ctrl-C reaches the group through the terminal).
type Tree struct {
	cmd      *exec.Cmd
	detached bool
}

// NewTree prepares cmd, before it starts, so that cancelling its context
// kills the tree: detached puts it in its own session, and cmd.Cancel becomes
// Kill. cmd must come from exec.CommandContext (exec refuses a Cancel
// otherwise). It is for callers that run cmd themselves: call Track right
// after a successful Start and Release after Wait.
func NewTree(cmd *exec.Cmd, detached bool) *Tree {
	tree := &Tree{cmd: cmd, detached: detached}
	if detached {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	cmd.Cancel = tree.Kill
	return tree
}

// Track is a no-op on Unix: the session is set when the process starts.
func (t *Tree) Track() error { return nil }

// Kill ends the program, and for a detached tree its whole process group.
func (t *Tree) Kill() error {
	if t.cmd.Process == nil {
		return os.ErrProcessDone
	}
	if t.detached {
		// The program is the session and group leader, so its group id is
		// its pid.
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	}
	return t.cmd.Process.Kill()
}

// Release frees what Track took; nothing on Unix.
func (t *Tree) Release() {}
