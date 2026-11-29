package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// useHangingGopass points PATH at the fake gopass and scripts it so that
// reading path never answers (60 s) after starting a grandchild whose pid is
// written to pidFile. The script is written here because resolvetest.Rule has
// no delay or grandchild fields yet; the fake itself supports them.
func useHangingGopass(t *testing.T, fake resolvetest.FakeGopass, path, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	rules := []any{
		resolvetest.Version(),
		resolvetest.List(path),
		map[string]any{
			"args": resolvetest.PasswordArgs(path), "stdout": "NEVER-RETURNED", "sleep_ms": 60000,
			"grandchild": "detached", "grandchild_seconds": 60, "pid_file": pidFile,
		},
	}
	data, err := json.Marshal(map[string]any{"log": filepath.Join(dir, "calls.log"), "rules": rules})
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "script.json")
	if err := os.WriteFile(script, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake.BinDir)
	t.Setenv("FAKE_GOPASS_SCRIPT", script)
}

func waitForPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			pid, convErr := strconv.Atoi(string(data))
			if convErr != nil {
				t.Fatal(convErr)
			}
			t.Cleanup(func() { killProcess(pid) })
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid file %s", path)
	return 0
}

func killProcess(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

func waitUntilGone(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

// TestShutdownStopsARunningGopassTree: ctrl+c during a real (fake) gopass
// read, then Shutdown returns only after gopass and its grandchild are gone.
func TestShutdownStopsARunningGopassTree(t *testing.T) {
	fake := buildFakeGopass(t)
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	useHangingGopass(t, fake, "work/api", pidFile)
	h := newSecretsHarness(t, shell.Bash, false, secrets.NewGopass())
	h.hold = true
	h.keys("down") // "refs": one reference, work/api
	h.keys("enter")
	msgs := h.runHeld()
	grandchild := waitForPID(t, pidFile)

	h.hold = false
	h.keys("ctrl+c")
	if !h.quit {
		t.Fatal("ctrl+c did not quit")
	}
	start := time.Now()
	if err := h.app.Shutdown(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	// Well under the 10 s command limit: the cancel stopped it, not a timeout.
	if el := time.Since(start); el > 6*time.Second {
		t.Fatalf("Shutdown took %s", el)
	}
	select {
	case <-msgs:
	case <-time.After(2 * time.Second):
		t.Fatal("work function still running after Shutdown")
	}
	waitUntilGone(t, grandchild, 10*time.Second)
	if res := h.app.Result(); res != (Result{}) {
		t.Fatalf("result %+v", res.Action)
	}
}
