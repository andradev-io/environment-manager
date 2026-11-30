package proc

import (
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

// Track assigns the started process to a new job object.
func (t *Tree) Track() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	if err := assignToJob(job, t.cmd.Process.Pid); err != nil {
		_ = windows.CloseHandle(job)
		return err
	}
	t.mu.Lock()
	t.job = job
	t.mu.Unlock()
	return nil
}

func assignToJob(job windows.Handle, pid int) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	return windows.AssignProcessToJobObject(job, process)
}

// Kill ends the whole job when Track succeeded, and the program itself.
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
