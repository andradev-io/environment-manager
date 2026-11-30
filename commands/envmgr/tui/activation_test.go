package tui

import (
	"bytes"
	stdcontext "context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/types/context"
)

// TestCtrlCDuringActivationPrintsNothingAndStopsGopass runs the real
// tea.Program: enter starts the read of a reference that a fake gopass never
// answers, ctrl+c quits. stdout stays empty and the command returns only
// after gopass and the process it started are gone.
func TestCtrlCDuringActivationPrintsNothingAndStopsGopass(t *testing.T) {
	st := setup(t)
	fake, err := resolvetest.Build(t.TempDir()) // before PATH changes
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	useHangingGopass(t, fake, "work/api", pidFile)
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}
	if err := st.Save(profile.Profile{Name: "dev", Vars: map[string]string{}, Secrets: map[string]profile.SecretRef{"API_KEY": ref}}); err != nil {
		t.Fatal(err)
	}

	in, keys := io.Pipe()
	defer keys.Close()
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetIn(in)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"tui", "--shell", "bash"})
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 40*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	if _, err := keys.Write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	grandchild := waitForPID(t, pidFile) // gopass is reading
	if _, err := keys.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err %v (stderr %q)", err, errb.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("envmgr tui did not end after ctrl+c")
	}
	if el := time.Since(start); el > 6*time.Second {
		t.Fatalf("ending took %s", el)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout %q", out.String())
	}
	if strings.Contains(errb.String(), "NEVER-RETURNED") {
		t.Fatal("fake secret on stderr")
	}
	waitUntilGone(t, grandchild, 10*time.Second)
}

// TestCtrlCDuringASecretsTestPrintsNothingAndStopsGopass: tab opens the
// Secrets tab (status and listing from the fake gopass), t tests the
// reference, whose read never answers; ctrl+c quits. stdout stays empty and
// the command returns only after gopass and the process it started are gone.
func TestCtrlCDuringASecretsTestPrintsNothingAndStopsGopass(t *testing.T) {
	st := setup(t)
	fake, err := resolvetest.Build(t.TempDir()) // before PATH changes
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	useHangingGopass(t, fake, "work/api", pidFile)
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}
	if err := st.Save(profile.Profile{Name: "dev", Vars: map[string]string{}, Secrets: map[string]profile.SecretRef{"API_KEY": ref}}); err != nil {
		t.Fatal(err)
	}

	in, keys := io.Pipe()
	defer keys.Close()
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetIn(in)
	root.SetOut(&out)
	root.SetErr(&lockedWriter{w: &errb})
	root.SetArgs([]string{"tui", "--shell", "bash"})
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 60*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	if _, err := keys.Write([]byte("\t")); err != nil {
		t.Fatal(err)
	}
	// t is refused until the check finished; press it until the read runs.
	grandchild := 0
	deadline := time.Now().Add(20 * time.Second)
	for grandchild == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the test read never started")
		}
		if _, err := keys.Write([]byte("t")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if _, err := os.Stat(pidFile); err == nil {
			grandchild = waitForPID(t, pidFile)
		}
	}
	if _, err := keys.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("envmgr tui did not end after ctrl+c")
	}
	if el := time.Since(start); el > 6*time.Second {
		t.Fatalf("ending took %s", el)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout %q", out.String())
	}
	waitUntilGone(t, grandchild, 10*time.Second)
}

// lockedWriter serialises writes (the renderer writes from its goroutine).
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// useHangingGopass points PATH at the fake gopass and scripts it so that
// reading path never answers after starting a grandchild whose pid is
// written to pidFile.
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
			t.Cleanup(func() {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
					_ = p.Release()
				}
			})
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid file %s", path)
	return 0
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
