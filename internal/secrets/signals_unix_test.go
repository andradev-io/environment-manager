//go:build unix

package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C, SIGTERM and SIGHUP while gopass runs under WithCancelSignals cancel
// the call and kill gopass's whole session, which the signal itself would not
// reach. The signal is caught, so it does not end the test process; that the
// previous handling comes back after the CancelFunc is signal.NotifyContext's
// guarantee (tested end to end in internal/resolve).
func TestWithCancelSignalsStopsGopassAndWhatItStarted(t *testing.T) {
	for name, sig := range map[string]syscall.Signal{"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
			f := newFake(t, fakeRule{
				Args: []string{"--version"}, Stdout: goodVersion, SleepMS: 60000,
				Grandchild: "detached", GrandchildSeconds: 60, PIDFile: pidFile,
			})
			ctx, stop := WithCancelSignals(context.Background())
			defer stop()
			sent := make(chan int, 1)
			go func() {
				pid := waitForPIDFile(pidFile, 10*time.Second)
				_ = syscall.Kill(os.Getpid(), sig)
				sent <- pid
			}()

			start := time.Now()
			_, err := testGopass().Probe(ctx, Options{Env: f.env()})
			stop()

			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Probe = %v; want context.Canceled after SIG%s", err, name)
			}
			if elapsed := time.Since(start); elapsed > 15*time.Second {
				t.Fatalf("Probe took %s", elapsed)
			}
			grandchild := <-sent
			if grandchild == 0 {
				t.Fatal("the fake never started its grandchild")
			}
			t.Cleanup(func() { killProcess(grandchild) })
			waitUntilGone(t, grandchild, 10*time.Second)
		})
	}
}

// waitForPIDFile is waitForPID for a goroutine (no t.Fatal): 0 on timeout.
func waitForPIDFile(path string, within time.Duration) int {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			pid := 0
			for _, c := range data {
				if c < '0' || c > '9' {
					return 0
				}
				pid = pid*10 + int(c-'0')
			}
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	return 0
}
