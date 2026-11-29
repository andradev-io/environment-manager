package secrets

import (
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

// processTree puts gopass in a job object so that a kill ends gopass and every
// process it started (pinentry, gpg). The job has no kill-on-close limit: a
// gpg-agent or age agent started by a successful read must outlive envmgr.
// Known gap: Go cannot start a process suspended, so a child created before
// the job assignment escapes the job.
type processTree struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

func newProcessTree(cmd *exec.Cmd, detached bool) *processTree {
	tree := &processTree{cmd: cmd}
	if detached {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	}
	cmd.Cancel = tree.kill
	return tree
}

// track assigns the started process to a new job object.
func (t *processTree) track() error {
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

func (t *processTree) kill() error {
	t.mu.Lock()
	job := t.job
	t.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	return t.cmd.Process.Kill()
}

// release closes the job handle; without kill-on-close this ends nothing.
func (t *processTree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job != 0 {
		_ = windows.CloseHandle(t.job)
		t.job = 0
	}
}
