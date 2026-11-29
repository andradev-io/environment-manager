//go:build unix

package synccmd_test

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
)

// Ctrl-C during the hook's read skips it: nothing on stdout, the "Run:"
// retry, and gopass with what it started is killed. The signal is caught
// while sync runs, so it does not end the test process.
func TestCtrlCSkipsTheHookRead(t *testing.T) {
	budgetSelection(t)
	t.Setenv(synccmd.EnvHookTimeout, "10s")
	rule, pidFile := hangingPassword(t, "detached")
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), rule)
	sent := make(chan int, 1)
	go func() {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(pidFile); err == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
				sent <- 1
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		sent <- 0
	}()
	out, errOut, err, elapsed := syncTimed(t)
	if <-sent == 0 {
		t.Fatal("gopass never reached the read")
	}
	if err == nil || out != "" || !strings.Contains(err.Error(), `NOT applied (interrupted)`) || !strings.Contains(err.Error(), bashFollow) {
		t.Fatalf("err=%v out=%q stderr=%q", err, out, errOut)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("took %s after Ctrl-C", elapsed)
	}
	pid := resolvetest.ReadPID(t, pidFile, time.Second)
	resolvetest.WaitGone(t, pid, 10*time.Second)
	script.AllGone(10 * time.Second)
}
