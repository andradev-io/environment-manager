//go:build unix

package secrets

import (
	"os/exec"
	"syscall"
)

// processTree controls gopass and what it starts. Detached commands run in
// their own session, so a kill reaches the whole process group. Attached
// (Interactive) commands stay in the terminal's foreground group so they can
// read the terminal; killing that group would kill envmgr and the shell's
// pipeline too, so only gopass itself is killed (Ctrl-C reaches the group
// through the terminal).
type processTree struct {
	cmd      *exec.Cmd
	detached bool
}

func newProcessTree(cmd *exec.Cmd, detached bool) *processTree {
	tree := &processTree{cmd: cmd, detached: detached}
	if detached {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	cmd.Cancel = tree.kill
	return tree
}

// track is a no-op on Unix: the session is set when the process starts.
func (t *processTree) track() error { return nil }

func (t *processTree) kill() error {
	if t.detached {
		// gopass is the session and group leader, so its group id is its pid.
		_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	}
	return t.cmd.Process.Kill()
}

func (t *processTree) release() {}
