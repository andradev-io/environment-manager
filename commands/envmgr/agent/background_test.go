package agent

import (
	ctx "context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/agentproc"
	remote "github.com/andradev-io/environment-manager/internal/remote"
)

// No test of this package starts a program: this binary run again would run
// the tests again.
func init() {
	launch = func(string, []string) (*agentproc.Child, error) {
		return nil, errors.New("a test started a program")
	}
	canDrop = func() bool { return false } // CI runs the tests as administrator
	lowCommand = func(string, ...string) (*exec.Cmd, func(), error) {
		return nil, nil, errors.New("a test started a program")
	}
}

// fakeLaunch stands in for the background agent: act runs as it, with the
// instance it took. The child has this process's pid, as its state does.
func fakeLaunch(t *testing.T, dir string, act func(*agentproc.Instance) error) *[][]string {
	t.Helper()
	oldLaunch, oldStart, oldStop := launch, startWait, stopWait
	startWait, stopWait = 5*time.Second, 5*time.Second
	var calls [][]string
	var ended []chan struct{}
	launch = func(_ string, args []string) (*agentproc.Child, error) {
		calls = append(calls, args)
		i, err := agentproc.Acquire(dir, true, "9.9.9")
		if err != nil {
			return nil, err
		}
		exited := make(chan struct{})
		ended = append(ended, exited)
		go func() {
			defer close(exited)
			i.Release(act(i))
		}()
		return &agentproc.Child{PID: os.Getpid(), Exited: exited}, nil
	}
	t.Cleanup(func() {
		_, _ = agentproc.Stop(dir, 5*time.Second)
		for _, e := range ended {
			<-e
		}
		launch, startWait, stopWait = oldLaunch, oldStart, oldStop
	})
	return &calls
}

// untilStopped reports state and runs until it is asked to stop.
func untilStopped(state string) func(*agentproc.Instance) error {
	return func(i *agentproc.Instance) error {
		i.Report(state)
		<-i.StopRequested(nil)
		return nil
	}
}

// boundHome makes a home whose agent folder holds a binding.
func boundHome(t *testing.T) (dir string, b *remote.Binding) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	dir = filepath.Join(home, "agent")
	b = newFakeParent(t).binding("hub")
	if err := remote.SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	return dir, b
}

func TestStartStatusStop(t *testing.T) {
	dir, _ := boundHome(t)
	calls := fakeLaunch(t, dir, untilStopped("connected"))

	if out, _, err := execute(t, "agent", "status"); err != nil || !strings.Contains(out, "running:     no; start it with: envmgr agent start") {
		t.Fatalf("status before: %v\n%s", err, out)
	}
	_, errOut, err := execute(t, "agent", "start")
	if err != nil || !strings.Contains(errOut, `connected to parent "hub"`) || !strings.Contains(errOut, "background") {
		t.Fatalf("start: %v\n%s", err, errOut)
	}
	want := [][]string{{"agent", "run", "--background", "--home", filepath.Dir(dir)}}
	if !reflect.DeepEqual(*calls, want) {
		t.Fatalf("launched %q, want %q", *calls, want)
	}
	if out, _, err := execute(t, "agent", "status"); err != nil || !strings.Contains(out, "running:     yes (in the background, pid ") || !strings.Contains(out, "connected, envmgr 9.9.9)") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if _, errOut, err := execute(t, "agent", "start"); err != nil || !strings.Contains(errOut, "already running") || len(*calls) != 1 {
		t.Fatalf("second start: %v %d\n%s", err, len(*calls), errOut)
	}
	// No error, or systemd and launchd would start it again and again.
	if _, errOut, err := execute(t, "agent", "run"); err != nil || !strings.Contains(errOut, "already running") {
		t.Fatalf("run next to it: %v\n%s", err, errOut)
	}
	if _, errOut, err := execute(t, "agent", "stop"); err != nil || !strings.Contains(errOut, "stopped the agent") {
		t.Fatalf("stop: %v\n%s", err, errOut)
	}
	if _, errOut, err := execute(t, "agent", "stop"); err != nil || !strings.Contains(errOut, "not running") {
		t.Fatalf("second stop: %v\n%s", err, errOut)
	}
}

// A new binding (join --force) replaces the agent of the old one.
func TestStartReplacesARunningAgent(t *testing.T) {
	dir, _ := boundHome(t)
	calls := fakeLaunch(t, dir, untilStopped("connected"))
	var w strings.Builder
	for n := 1; n <= 2; n++ {
		if err := startIn(&w, dir, true, startWait); err != nil || len(*calls) != n {
			t.Fatalf("start %d: %v, %d launched", n, err, len(*calls))
		}
	}
}

func TestStartKeepsTryingWithoutTheParent(t *testing.T) {
	dir, _ := boundHome(t)
	fakeLaunch(t, dir, untilStopped("disconnected: "+hostileLabel))
	startWait = 300 * time.Millisecond
	_, errOut, err := execute(t, "agent", "start")
	if err != nil || !strings.Contains(errOut, "not connected yet") || !strings.Contains(errOut, "keeps trying") {
		t.Fatalf("%v\n%s", err, errOut)
	}
	checkEscaped(t, "start", errOut)
	out, _, err := execute(t, "agent", "status")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "status", out)
}

func TestStartReportsAnAgentThatEnds(t *testing.T) {
	dir, _ := boundHome(t)
	fakeLaunch(t, dir, func(*agentproc.Instance) error { return errors.New("revoked " + hostileLabel) })
	_, _, err := execute(t, "agent", "start")
	if err == nil || !strings.Contains(err.Error(), "the background agent ended: revoked") || !strings.Contains(err.Error(), agentproc.LogFile) {
		t.Fatalf("%v", err)
	}
	checkEscaped(t, "the error", err.Error())
}

// Two starts at once: the one whose agent finds the other's says so.
func TestStartThatLosesTheRace(t *testing.T) {
	dir, _ := boundHome(t)
	fakeLaunch(t, dir, untilStopped("connected"))
	win := launch
	launch = func(exe string, args []string) (*agentproc.Child, error) {
		if _, err := win(exe, args); err != nil {
			return nil, err
		}
		gone := make(chan struct{})
		close(gone)
		return &agentproc.Child{PID: 1, Exited: gone}, nil
	}
	if _, errOut, err := execute(t, "agent", "start"); err != nil || !strings.Contains(errOut, "already running") {
		t.Fatalf("%v\n%s", err, errOut)
	}
}

// What a killed agent left does not count as the new one's, even when the
// system gave it the same pid; a damaged state file is no obstacle.
func TestStartAfterAKilledAgent(t *testing.T) {
	for name, state := range map[string]string{
		"same pid": fmt.Sprintf(`{"instance":"old","pid":%d,"phase":"connected"}`, os.Getpid()),
		"damaged":  `{"inst`,
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := boundHome(t)
			if err := os.WriteFile(filepath.Join(dir, "agent-run.json"), []byte(state), 0o600); err != nil {
				t.Fatal(err)
			}
			if name == "same pid" {
				if out, _, _ := execute(t, "agent", "status"); !strings.Contains(out, "running:     no (it ended without a word") {
					t.Errorf("status\n%s", out)
				}
			}
			fakeLaunch(t, dir, untilStopped("disconnected: still away"))
			startWait = 300 * time.Millisecond
			_, errOut, err := execute(t, "agent", "start")
			if err != nil || !strings.Contains(errOut, "not connected yet: still away") {
				t.Fatalf("%v\n%s", err, errOut)
			}
		})
	}
}

func TestACrashIsNotACleanStop(t *testing.T) {
	dir, _ := boundHome(t)
	old := runAgent
	defer func() { runAgent = old }()
	runAgent = func(ctx.Context, *remote.Agent) error { panic("boom") }
	func() {
		defer func() { _ = recover() }()
		_, _, _ = execute(t, "agent", "run")
	}()
	if s, running, err := agentproc.Read(dir); err != nil || running || s.Phase != agentproc.PhaseFailed || s.Detail != "it crashed" {
		t.Fatalf("%+v %v %v", s, running, err)
	}
}

func TestStartNeedsABinding(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	if _, _, err := execute(t, "agent", "start"); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("%v", err)
	}
}

func TestStartNoWait(t *testing.T) {
	dir, _ := boundHome(t)
	fakeLaunch(t, dir, untilStopped("disconnected: x"))
	begin := time.Now()
	_, errOut, err := execute(t, "agent", "start", "--no-wait")
	if err != nil || !strings.Contains(errOut, "started in the background") || time.Since(begin) > 3*time.Second {
		t.Fatalf("%v after %s\n%s", err, time.Since(begin), errOut)
	}
}

func TestLeaveStopsTheAgent(t *testing.T) {
	dir, _ := boundHome(t)
	fakeLaunch(t, dir, untilStopped("connected"))
	if _, _, err := execute(t, "agent", "start"); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := execute(t, "agent", "leave")
	if err != nil || !strings.Contains(errOut, "stopped the running agent") || !strings.Contains(errOut, "left parent") {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if _, running, err := agentproc.Read(dir); running || err != nil {
		t.Fatalf("still running (%v)", err)
	}
}

// `agent run --background` prints to its log only.
func TestBackgroundRunWritesTheLog(t *testing.T) {
	dir, _ := boundHome(t)
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) }) // closes the crash file
	stubLoop(t, false)
	_, errOut, err := execute(t, "agent", "run", "--background")
	if err != nil || errOut != "" {
		t.Fatalf("%v, stderr %q", err, errOut)
	}
	b, err := os.ReadFile(filepath.Join(dir, agentproc.LogFile))
	if err != nil || !strings.Contains(string(b), "`envmgr agent stop` stops") || !strings.Contains(string(b), "stopped\n") {
		t.Fatalf("log %q (%v)", b, err)
	}
}
