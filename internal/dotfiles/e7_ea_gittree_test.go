package dotfiles

// E7 fix round, finding 1: a hardened git run is killed as a whole process
// tree at its deadline, also after git itself exited while a process it
// started still holds its output open, and returns only after that process
// is gone, without waiting for git's wait delay. The fake git (see
// git_remote_test.go) starts that process at the command fakeGitHoldEnv
// names.

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// fakeGitHoldEnv names the command at which the fake git starts a
	// process that inherits its stdout and stderr and keeps them open for a
	// minute ("status", "rev-parse", "config-regexp", "config-ssh",
	// "version", "pull"), see fakeGitHold.
	fakeGitHoldEnv = "ENVMGR_DOTFILES_FAKE_GIT_HOLD"
	// fakeGitHoldDirEnv is the folder where the fake git then writes git.pid
	// (its own pid) and child.pid (the pid of the process it started).
	fakeGitHoldDirEnv = "ENVMGR_DOTFILES_FAKE_GIT_HOLD_DIR"
	// fakeGitHoldExitEnv "1": the fake git exits 0 right after starting that
	// process (else it sleeps for a minute).
	fakeGitHoldExitEnv = "ENVMGR_DOTFILES_FAKE_GIT_HOLD_EXIT"
	// fakeGitChildEnv makes the test binary that process: it sleeps for a
	// minute, holding the output it inherited (TestMain).
	fakeGitChildEnv = "ENVMGR_DOTFILES_FAKE_GIT_CHILD"
)

// fakeGitHold is what the fake git does at the command fakeGitHoldEnv names:
// it writes its pid, starts a process that inherits its stdout and stderr
// and holds them open for a minute, writes that process's pid, and then
// sleeps for a minute, or exits 0 at once when fakeGitHoldExitEnv is "1". ok
// is false at any other command.
func fakeGitHold(args []string) (code int, ok bool) {
	hold := os.Getenv(fakeGitHoldEnv)
	if hold == "" || hold != fakeGitHoldTarget(args) {
		return 0, false
	}
	dir := os.Getenv(fakeGitHoldDirEnv)
	if err := writePIDFile(filepath.Join(dir, "git.pid"), os.Getpid()); err != nil {
		return 96, true
	}
	self, err := os.Executable()
	if err != nil {
		return 97, true
	}
	child := exec.Command(self, "-test.run=^$")
	child.Env = append(os.Environ(), fakeGitChildEnv+"=1")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		return 98, true
	}
	if err := writePIDFile(filepath.Join(dir, "child.pid"), child.Process.Pid); err != nil {
		return 99, true
	}
	if os.Getenv(fakeGitHoldExitEnv) == "1" {
		return 0, true
	}
	time.Sleep(time.Minute)
	return 0, true
}

// fakeGitHoldTarget names the git command in args the way fakeGitHoldEnv
// does: the two configuration queries apart.
func fakeGitHoldTarget(args []string) string {
	cmd := fakeGitCommand(args)
	if cmd == "config" {
		if slices.Contains(args, "--get-regexp") {
			return "config-regexp"
		}
		return "config-ssh"
	}
	return cmd
}

// writePIDFile writes pid to path whole (a temp file renamed into place).
func writePIDFile(path string, pid int) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readPID reads a pid file; 0 when there is none.
func readPID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return pid
}

// killPID kills pid if it still runs (cleanup after a failed test).
func killPID(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

// goneWithin reports whether pid stops running within d (a killed process
// is reaped, or its handle signaled, a moment after its output closed).
func goneWithin(pid int, d time.Duration) bool {
	for end := time.Now().Add(d); ; {
		if !processAlive(pid) {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// firedCtx is a context whose deadline passes when the test says so (fire):
// Done closes and Err is context.DeadlineExceeded, as for a real deadline,
// but at a moment the test chooses rather than after a fixed time.
type firedCtx struct {
	context.Context // Background: values
	done            chan struct{}
	once            sync.Once
	mu              sync.Mutex
	err             error
}

func newFiredCtx() *firedCtx {
	return &firedCtx{Context: context.Background(), done: make(chan struct{})}
}

func (c *firedCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *firedCtx) Done() <-chan struct{}       { return c.done }

func (c *firedCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *firedCtx) fire() {
	c.once.Do(func() {
		c.mu.Lock()
		c.err = context.DeadlineExceeded
		c.mu.Unlock()
		close(c.done)
	})
}

// fireWhen fires ctx as soon as cond holds (polled every few milliseconds).
// stop ends the polling and returns when ctx was fired (zero: not fired).
func fireWhen(ctx *firedCtx, cond func() bool) (stop func() time.Time) {
	quit := make(chan struct{})
	fired := make(chan time.Time, 1)
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			if cond() {
				at := time.Now()
				ctx.fire()
				fired <- at
				return
			}
			select {
			case <-quit:
				fired <- time.Time{}
				return
			case <-tick.C:
			}
		}
	}()
	var once sync.Once
	var at time.Time
	return func() time.Time {
		once.Do(func() {
			close(quit)
			at = <-fired
		})
		return at
	}
}

// started reports whether the fake git recorded at least n calls (complete
// lines only). It never fails the test: it runs while git writes.
func (r fakeGitRecorder) started(n int) bool {
	b, err := os.ReadFile(r.path)
	return err == nil && strings.Count(string(b), "\n") >= n
}

// The hardened runs, as a parent starts them.
var hardenedRuns = map[string]func(ctx context.Context, s Service) error{
	"RepoState": func(ctx context.Context, s Service) error {
		_, err := s.RepoState(ctx, "", GitOptions{})
		return err
	},
	"pull": func(ctx context.Context, s Service) error {
		_, err := s.Pull(ctx, "", io.Discard, GitOptions{Hardened: true, NoPrompt: true})
		return err
	},
	"plan id": func(ctx context.Context, s Service) error {
		_, err := s.Link(ctx, LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
		return err
	},
}

// A process git started that keeps git's output open does not outlive the
// run's deadline, at any hardened git command: the run kills git's whole
// tree, returns at once with ErrGitTimeout (not after git's wait delay), and
// that process is gone. Also when git itself has exited by then (exec alone
// would kill nothing at the deadline and wait the delay for the output).
func TestHardenedGitTreeKilledAtDeadline(t *testing.T) {
	for _, tc := range []struct {
		hold, mode, run string
	}{
		{"status", fakeGitClean, "RepoState"},
		{"rev-parse", fakeGitClean, "plan id"},
		{"config-regexp", fakeGitClean, "pull"},
		{"version", fakeGitHookCmd, "pull"}, // a hook in configuration: git version is asked
		{"config-ssh", fakeGitClean, "pull"},
		{"pull", fakeGitClean, "pull"},
	} {
		for _, gitExits := range []bool{false, true} {
			name := tc.hold + ", git still running"
			if gitExits {
				name = tc.hold + ", git exited"
			}
			t.Run(name, func(t *testing.T) {
				_, s := fakeRepo(t)
				fakeGit(t, tc.mode)
				hostileGitEnv(t) // no GIT_SSH_COMMAND or GIT_SSH: the ssh query runs
				dir := t.TempDir()
				t.Setenv(fakeGitHoldEnv, tc.hold)
				t.Setenv(fakeGitHoldDirEnv, dir)
				if gitExits {
					t.Setenv(fakeGitHoldExitEnv, "1")
				}
				gitPID, childPID := filepath.Join(dir, "git.pid"), filepath.Join(dir, "child.pid")
				t.Cleanup(func() {
					if pid := readPID(childPID); pid != 0 {
						killPID(pid)
					}
				})
				ctx := newFiredCtx()
				// the deadline passes once the process git started holds the
				// output (and git is gone, when it exits)
				stop := fireWhen(ctx, func() bool {
					if readPID(childPID) == 0 {
						return false
					}
					if !gitExits {
						return true
					}
					pid := readPID(gitPID)
					return pid != 0 && !processAlive(pid)
				})
				err := hardenedRuns[tc.run](ctx, s)
				returned := time.Now()
				firedAt := stop()
				if firedAt.IsZero() {
					t.Fatalf("git never got to %s: %v", tc.hold, err)
				}
				if !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("%s: %v, want ErrGitTimeout", tc.run, err)
				}
				if d := returned.Sub(firedAt); d > gitWaitDelay/2 {
					t.Fatalf("%s returned %v after its deadline (git's wait delay is %v)", tc.run, d, gitWaitDelay)
				}
				if pid := readPID(childPID); !goneWithin(pid, 2*time.Second) {
					t.Fatalf("the process git started still runs after %s returned", tc.run)
				}
			})
		}
	}
}

// A process git started that still holds git's output open after git
// exited, with no deadline, is ended when git's wait delay runs out: the run
// fails (ErrGitFailed) and leaves nothing running.
func TestHardenedGitTreeKilledAfterWaitDelay(t *testing.T) {
	if testing.Short() {
		t.Skip("waits git's wait delay")
	}
	_, s := fakeRepo(t)
	fakeGit(t, fakeGitClean)
	dir := t.TempDir()
	t.Setenv(fakeGitHoldEnv, "status")
	t.Setenv(fakeGitHoldDirEnv, dir)
	t.Setenv(fakeGitHoldExitEnv, "1")
	childPID := filepath.Join(dir, "child.pid")
	t.Cleanup(func() {
		if pid := readPID(childPID); pid != 0 {
			killPID(pid)
		}
	})
	_, err := s.RepoState(context.Background(), "", GitOptions{})
	if !errors.Is(err, ErrGitFailed) || !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("RepoState: %v, want ErrGitFailed after the wait delay", err)
	}
	pid := readPID(childPID)
	if pid == 0 {
		t.Fatal("git started no process")
	}
	if !goneWithin(pid, 2*time.Second) {
		t.Fatal("the process git started still runs after RepoState returned")
	}
}
