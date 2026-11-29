package resolvetest

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// WaitGone fails t unless the process pid has ended within the given time
// (a killed process may take a moment to be reaped).
func WaitGone(t testing.TB, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if !Alive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

// ReadPID returns the pid written to path by a grandchild rule, waiting up
// to within for the file; 0 when it never appeared. When a pid is found it is
// killed at the end of the test, whatever the test found.
func ReadPID(t testing.TB, path string, within time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if data, err := os.ReadFile(path); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("pid file %s: %v", path, err)
			}
			t.Cleanup(func() { Kill(pid) })
			return pid
		}
		if time.Now().After(deadline) {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Kill ends pid if it still runs (cleanup only).
func Kill(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

// AllGone fails t unless every recorded run of the fake has ended.
func (s *Script) AllGone(within time.Duration) {
	s.t.Helper()
	for _, c := range s.Calls() {
		if c.PID != 0 {
			WaitGone(s.t, c.PID, within)
		}
	}
}
