package proc

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Go cannot start a process suspended, so a program that exits at once (the
// fake gopass answering "no store" with exit 6) can be gone before Track
// assigns it to its job. Windows then refuses the assignment with
// ERROR_ACCESS_DENIED; that must not turn a program that ran into one that
// "could not be started".
func TestTrackLeavesAProgramThatAlreadyEndedWithoutAJob(t *testing.T) {
	// 259 is STILL_ACTIVE: that exit code cannot tell an ended program, its
	// signaled handle does.
	for _, code := range []int{6, 259} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			cmd, tree := startUntracked(t, "exit", strconv.Itoa(code))
			waitForEnd(t, cmd.Process.Pid, 30*time.Second)

			if err := tree.Track(); err != nil {
				t.Fatalf("Track = %v; a program that already ended has nothing left to contain", err)
			}
			if tree.job != 0 {
				t.Fatal("Track kept a job for a program that already ended")
			}
			// What a cancel would do now: there is no job, and the program
			// has ended, so nothing changes.
			_ = tree.Kill()
			err := cmd.Wait()
			tree.Release()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != code {
				t.Fatalf("Wait = %v; want the program's own exit code %d", err, code)
			}
		})
	}
}

func TestTrackPutsARunningProgramInItsJob(t *testing.T) {
	cmd, tree := startUntracked(t, "sleep", "60000")
	if err := tree.Track(); err != nil {
		t.Fatal(err)
	}
	if tree.job == 0 || !inJob(t, cmd.Process.Pid, tree.job) {
		t.Fatal("Track did not put the running program in its job")
	}
	_ = tree.Kill()
	err := cmd.Wait()
	tree.Release()
	// Killed (exit code 1), not ended by itself after its 60 s.
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("Wait = %v; want the program killed with exit code 1", err)
	}
	if tree.job != 0 {
		t.Fatal("Release kept the job handle")
	}
}

// Only an ended program is let through without a job: a refusal for one that
// is still running stays an error, even with the same error code.
func TestAssignToJobRefusedForARunningProgramIsAnError(t *testing.T) {
	cmd, _ := startUntracked(t, "sleep", "60000")
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	// A handle that may only query the job: Windows refuses the assignment
	// with ERROR_ACCESS_DENIED, as it does for an ended program.
	const jobObjectQuery = 0x0004 // JOB_OBJECT_QUERY
	self := windows.CurrentProcess()
	var queryOnly windows.Handle
	if err := windows.DuplicateHandle(self, job, self, &queryOnly, jobObjectQuery, false, 0); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(queryOnly)

	err = assignToJob(queryOnly, cmd.Process.Pid)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, errProcessEnded) {
		t.Fatalf("assignToJob = %v; want ERROR_ACCESS_DENIED for a program that is still running", err)
	}
	if inJob(t, cmd.Process.Pid, job) {
		t.Fatal("the program was put in the job")
	}
}

// startUntracked starts the helper (see helperMain) the way Query does, but
// leaves Track to the test. Cleanup kills it and releases the tree.
func startUntracked(t *testing.T, args ...string) (*exec.Cmd, *Tree) {
	t.Helper()
	s := helperSpec(t, args...)
	cmd := exec.CommandContext(context.Background(), s.Path, s.Args...)
	cmd.Env = s.Env
	tree := NewTree(cmd, true)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = tree.Kill()
			_ = cmd.Wait()
		}
		tree.Release()
	})
	return cmd, tree
}

// waitForEnd waits until pid has ended without cmd.Wait, which would release
// the process before Track could see it.
func waitForEnd(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	event, err := windows.WaitForSingleObject(process, uint32(within.Milliseconds()))
	if err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("process %d did not end within %s: %d, %v", pid, within, event, err)
	}
}

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// inJob reports whether process pid is in job.
func inJob(t *testing.T, pid int, job windows.Handle) bool {
	t.Helper()
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	var result int32 // BOOL
	if ok, _, callErr := procIsProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&result))); ok == 0 {
		t.Fatalf("IsProcessInJob: %v", callErr)
	}
	return result != 0
}
