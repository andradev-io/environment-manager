//go:build !windows

package shellcmd

import (
	"os/exec"
	"syscall"
)

// detach starts the shell in its own session: with stdin a pipe, an
// interactive zsh would otherwise take over the terminal the tests run in.
func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
