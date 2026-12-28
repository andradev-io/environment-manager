//go:build !windows

package agentproc

import "syscall"

type attributes = *syscall.SysProcAttr

// detached puts the agent in a session of its own: closing the terminal sends
// it no hangup, and Ctrl+C there does not reach it.
func detached() []attributes { return []attributes{{Setsid: true}} }
