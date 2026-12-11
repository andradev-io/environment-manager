package proc

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

// Tree puts a started program in a job object so that a kill ends it and
// every process it started (moved from internal/secrets). The job has no
// kill-on-close limit: an agent started by a successful run (gpg-agent, an
// age agent) must outlive envmgr. Known gap: Go cannot start a process
// suspended, so a child created before the job assignment escapes the job.
type Tree struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

// NewTree prepares cmd, before it starts, so that cancelling its context
// kills the tree: detached gives it no console window (CREATE_NO_WINDOW), and
// cmd.Cancel becomes Kill. cmd must come from exec.CommandContext (exec
// refuses a Cancel otherwise). It is for callers that run cmd themselves:
// call Track right after a successful Start and Release after Wait.
func NewTree(cmd *exec.Cmd, detached bool) *Tree {
	tree := &Tree{cmd: cmd}
	if detached {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	}
	cmd.Cancel = tree.Kill
	return tree
}

// Track assigns the started process to a new job object. A program that has
// already ended by then (it was not started suspended, so a fast one can be
// gone before Track runs) is left without a job and is not an error: there
// is nothing left to contain, and Kill and Release work without a job.
func (t *Tree) Track() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	if err := assignToJob(job, t.cmd.Process.Pid); err != nil {
		_ = windows.CloseHandle(job)
		if errors.Is(err, errProcessEnded) {
			return nil
		}
		return err
	}
	t.mu.Lock()
	t.job = job
	t.mu.Unlock()
	return nil
}

// errProcessEnded: the process had ended, or was ending, when it was to be
// assigned to the job.
var errProcessEnded = errors.New("the process has already ended")

// assignToJob puts the process pid in job. Windows refuses a process that
// has ended or is ending with ERROR_ACCESS_DENIED, which is also the error of
// a real refusal, so the process is then asked whether it ended: that case is
// errProcessEnded. pid still names the process after it ended: Track runs
// before Wait, while exec still holds the process handle.
func assignToJob(job windows.Handle, pid int) error {
	const access = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE |
		windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
	process, err := windows.OpenProcess(access, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	err = windows.AssignProcessToJobObject(job, process)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) && processEnded(process) {
		return errProcessEnded
	}
	return err
}

// stillActive is STILL_ACTIVE (defined as STATUS_PENDING, 259), the exit code
// GetExitCodeProcess reports for a process that has not ended.
const stillActive = uint32(windows.STATUS_PENDING)

// processEnded reports whether process has ended or is ending. Its exit code
// is set while it is still ending, before its handle is signaled (and the
// job assignment is refused already then), so the exit code is read first; a
// program whose own exit code is STILL_ACTIVE is seen once it is signaled.
func processEnded(process windows.Handle) bool {
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err == nil && code != stillActive {
		return true
	}
	event, err := windows.WaitForSingleObject(process, 0)
	return err == nil && event == windows.WAIT_OBJECT_0
}

// Kill ends the whole job when Track made one, and the program itself.
func (t *Tree) Kill() error {
	if t.cmd.Process == nil {
		return os.ErrProcessDone
	}
	t.mu.Lock()
	job := t.job
	t.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	return t.cmd.Process.Kill()
}

// Release closes the job handle; without kill-on-close this ends nothing.
func (t *Tree) Release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
