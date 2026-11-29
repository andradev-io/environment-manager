//go:build unix

package realgopass_test

import (
	"os/exec"
	"syscall"
)

// detach runs cmd in its own session, without a controlling terminal, so
// gopass can never fall back to prompting on the developer's terminal.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
