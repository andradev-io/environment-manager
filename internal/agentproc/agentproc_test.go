package agentproc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain lets the tests start this binary as the agent of a folder.
func TestMain(m *testing.M) {
	if dir := os.Getenv("AGENTPROC_TEST_AGENT"); dir != "" {
		i, err := Acquire(dir, true, "helper")
		if err != nil {
			os.Exit(3)
		}
		i.Report("connected")
		select {
		case <-i.StopRequested(nil):
			i.Release(nil)
			os.Exit(0)
		case <-time.After(30 * time.Second):
			os.Exit(4)
		}
	}
	if path := os.Getenv("AGENTPROC_TEST_ENV"); path != "" {
		if os.WriteFile(path, []byte(strings.Join(os.Environ(), "\n")), 0o600) != nil {
			os.Exit(5)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func startHelper(t *testing.T, dir string) *Child {
	t.Helper()
	t.Setenv("AGENTPROC_TEST_AGENT", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Launch(exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-c.Exited:
		default:
			if p, err := os.FindProcess(c.PID); err == nil {
				_ = p.Kill()
			}
			<-c.Exited
		}
	})
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s, running, err := Read(dir); err == nil && running && s.Phase == PhaseConnected {
			if s.PID != c.PID || !s.Background || s.Version != "helper" {
				t.Fatalf("state %+v, child %d", s, c.PID)
			}
			return c
		}
	}
	t.Fatal("the helper did not start")
	return nil
}

func waitExit(t *testing.T, c *Child) {
	t.Helper()
	select {
	case <-c.Exited:
	case <-time.After(15 * time.Second):
		t.Fatal("the process did not end")
	}
}

func TestLaunchedAgentStopsWhenAsked(t *testing.T) {
	dir := t.TempDir()
	c := startHelper(t, dir)
	if _, err := Acquire(dir, false, "x"); !errors.Is(err, ErrRunning) {
		t.Fatalf("second agent: %v", err)
	}
	s, err := Stop(dir, 15*time.Second)
	if err != nil || s.PID != c.PID {
		t.Fatalf("stop: %+v %v", s, err)
	}
	waitExit(t, c)
	if s, running, err := Read(dir); err != nil || running || s.Phase != PhaseStopped {
		t.Fatalf("after stop: %+v %v %v", s, running, err)
	}
	if _, err := os.Stat(filepath.Join(dir, stopFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stop request is left: %v", err)
	}
	if _, err := Stop(dir, 0); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stop again: %v", err)
	}
}

// A killed agent leaves its last state behind, but does not look alive.
func TestKilledAgentIsNotRunning(t *testing.T) {
	dir := t.TempDir()
	c := startHelper(t, dir)
	p, err := os.FindProcess(c.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	waitExit(t, c)
	if s, running, err := Read(dir); err != nil || running || s.Phase != PhaseConnected {
		t.Fatalf("%+v %v %v", s, running, err)
	}
	i, err := Acquire(dir, false, "next")
	if err != nil {
		t.Fatalf("the next agent: %v", err)
	}
	i.Release(nil)
}

func TestStopRequestOfAnEarlierInstanceIsIgnored(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, stopFile), []byte("0123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	i, err := Acquire(dir, false, "x")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	defer close(done)
	asked := i.StopRequested(done)
	select {
	case <-asked:
		t.Fatal("stopped by an old request")
	case <-time.After(3 * pollEvery):
	}
	if _, err := Stop(dir, 0); !errors.Is(err, ErrStillRunning) {
		t.Fatalf("stop without waiting: %v", err)
	}
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the request did not arrive")
	}
	i.Release(errors.New("why"))
	if s, _, _ := Read(dir); s.Phase != PhaseFailed || s.Detail != "why" {
		t.Errorf("state %+v", s)
	}
}

func TestReadCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	if s, running, err := Read(dir); err != nil || running || s != (State{}) {
		t.Fatalf("%+v %v %v", s, running, err)
	}
	if e, _ := os.ReadDir(dir); len(e) != 0 {
		t.Errorf("files %v", e)
	}
	if _, running, err := Read(filepath.Join(dir, "missing")); err != nil || running {
		t.Errorf("missing folder: %v %v", running, err)
	}
}

func TestReport(t *testing.T) {
	dir := t.TempDir()
	i, err := Acquire(dir, false, "x")
	if err != nil {
		t.Fatal(err)
	}
	defer i.Release(nil)
	i.Report("disconnected: no route")
	if s, _, _ := Read(dir); s.Phase != PhaseDisconnected || s.Detail != "no route" {
		t.Errorf("state %+v", s)
	}
	i.Report("connected")
	if s, _, _ := Read(dir); s.Phase != PhaseConnected || s.Detail != "" {
		t.Errorf("state %+v", s)
	}
}

func TestLogRotates(t *testing.T) {
	dir := t.TempDir()
	l, err := openLog(dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 39) + "\n"
	for n := 0; n < 7; n++ {
		if _, err := l.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{LogFile: 40, LogFile + ".1": 80} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || len(b) != want {
			t.Errorf("%s: %d bytes, want %d (%v)", name, len(b), want, err)
		}
	}
	if _, err := l.Write([]byte("x")); err == nil {
		t.Error("wrote after Close")
	}
}

// Checks hold the lock themselves for an instant: they must not take each
// other for an agent.
func TestConcurrentReadsSeeNoAgent(t *testing.T) {
	dir := t.TempDir()
	i, err := Acquire(dir, false, "x")
	if err != nil {
		t.Fatal(err)
	}
	i.Release(nil)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 300 {
				if _, running, err := Read(dir); running || err != nil {
					t.Errorf("running %v, %v", running, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// The agent keeps neither the active profile's values nor a folder that does
// not exist.
func TestLaunchedAgentEnvironment(t *testing.T) {
	for n, v := range map[string]string{
		"ENVMGR_PROFILE": "dev", "ENVMGR_VARS": "MY_KEY,MY_URL", "MY_KEY": "secret", "MY_URL": "dev-url", "ENVMGR_PREV_MY_URL": "before",
		"HOME": filepath.Join(t.TempDir(), "gone"), "USERPROFILE": filepath.Join(t.TempDir(), "gone"),
		"AGENTPROC_TEST_ENV": filepath.Join(t.TempDir(), "env"),
	} {
		t.Setenv(n, v)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Launch(exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitExit(t, c)
	b, err := os.ReadFile(os.Getenv("AGENTPROC_TEST_ENV"))
	if err != nil {
		t.Fatal(err)
	}
	env := "\n" + string(b) + "\n"
	if strings.Contains(env, "secret") || strings.Contains(env, "ENVMGR_PROFILE=") || !strings.Contains(env, "\nMY_URL=before\n") {
		t.Errorf("the agent's environment still has the profile")
	}
}
