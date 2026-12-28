package agentproc

import (
	"syscall"

	"golang.org/x/sys/windows"
)

type attributes = *syscall.SysProcAttr

// detached gives the agent a console of its own that is never shown: closing
// the terminal does not end it, and the programs it runs (git, package
// managers) open no window. Some terminals and ssh sessions end every process
// of their job when they close, so the first try leaves the job; a job may
// forbid that, and then the second try stays in it.
func detached() []attributes {
	const flags = windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP
	return []attributes{
		{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB},
		{CreationFlags: flags},
	}
}
