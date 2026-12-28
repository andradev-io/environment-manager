package agent

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/agentproc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/lowrights"
	remote "github.com/andradev-io/environment-manager/internal/remote"
)

// splitChild makes this binary run as `envmgr` with its arguments.
const splitChild = "ENVMGR_TEST_SPLIT_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(splitChild) != "" {
		root := newRoot()
		root.SetArgs(os.Args[1:])
		os.Exit(exitcode.Report(os.Stderr, root.Execute()))
	}
	os.Exit(m.Run())
}

// dropRights makes `agent run` split: really without administrator rights
// where the tests run as administrator (CI on Windows), else as a plain child.
func dropRights(t *testing.T) {
	t.Helper()
	oldDrop, oldLow := canDrop, lowCommand
	t.Cleanup(func() { canDrop, lowCommand = oldDrop, oldLow })
	t.Setenv(splitChild, "1")
	canDrop = func() bool { return true }
	lowCommand = func(exe string, args ...string) (*exec.Cmd, func(), error) {
		return exec.Command(exe, args...), func() {}, nil
	}
	if lowrights.Available() {
		lowCommand = lowrights.Command
	}
}

// enrolled is a home bound to a real hub on 127.0.0.1 with the hosts grant.
func enrolled(t *testing.T) (dir, hostsFile string, hub *remote.AdminClient, st *remote.HubState) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "parent")
	st = remote.NewHubState(parent)
	rh, err := remote.StartHub(remote.HubConfig{State: st, Label: "hub"}, "127.0.0.1:0", remote.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rh.Close() })
	home := t.TempDir()
	hostsFile = filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVMGR_HOME", home)
	t.Setenv("ENVMGR_HOSTS_FILE", hostsFile)
	code, _, err := remote.CreateJoinCode(st, rh.Identity.Fingerprint, rh.PublicAddr, "kid", remote.RoleReadWrite, time.Minute, remote.CapHosts)
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(home, "agent")
	if _, err := remote.Join(t.Context(), dir, code, "", false); err != nil {
		t.Fatal(err)
	}
	hub, err = remote.NewAdminClient(parent)
	if err != nil {
		t.Fatal(err)
	}
	return dir, hostsFile, hub, st
}

func waitPhase(t *testing.T, dir, phase string) agentproc.State {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s, _, err := agentproc.Read(dir); err == nil && s.Phase == phase {
			return s
		}
	}
	s, running, err := agentproc.Read(dir)
	t.Fatalf("no %s: %+v %v %v", phase, s, running, err)
	return s
}

// An administrator's `agent run` starts the agent as another process and edits
// the hosts file for it; stopping the agent ends both.
func TestRunSplitsAndEditsHosts(t *testing.T) {
	dir, hostsFile, hub, st := enrolled(t)
	dropRights(t)
	type outcome struct {
		errOut string
		err    error
	}
	run := func() chan outcome {
		c := make(chan outcome, 1)
		go func() {
			_, errOut, err := execute(t, "agent", "run")
			c <- outcome{errOut, err}
		}()
		return c
	}
	first := run()
	s := waitPhase(t, dir, agentproc.PhaseConnected)
	if s.PID == os.Getpid() || s.HelperPID != os.Getpid() || !s.HostsEdits {
		t.Errorf("state %+v, this process %d", s, os.Getpid())
	}
	if out, _, err := execute(t, "agent", "status"); err != nil || !strings.Contains(out, "hosts edits: on") {
		t.Errorf("status: %v\n%s", err, out)
	}
	job := remote.Job{Op: remote.OpHostsAdd, Args: remote.JobArgs{IP: "10.0.0.5", Hostnames: []string{"api.dev.local"}}}
	if r, err := hub.Relay("kid", job); err != nil || !r.OK {
		t.Errorf("hosts.add: %+v %v", r, err)
	}
	if b, _ := os.ReadFile(hostsFile); !strings.Contains(string(b), "api.dev.local") {
		t.Errorf("hosts file %q", b)
	}
	if _, err := agentproc.Stop(dir, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if o := <-first; o.err != nil || !strings.Contains(o.errOut, "connecting to parent") || !strings.Contains(o.errOut, "stopped") {
		t.Fatalf("%v\n%s", o.err, o.errOut)
	}

	// An agent that ends with an error: the same exit code, said once.
	second := run()
	waitPhase(t, dir, agentproc.PhaseConnected)
	if err := st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	o := <-second
	var code *exitcode.Error
	if !errors.As(o.err, &code) || code.Code != exitcode.Failed || code.Err != nil || !strings.Contains(o.errOut, "revoked") {
		t.Fatalf("%v\n%s", o.err, o.errOut)
	}
}

// Rights that cannot be dropped: the agent runs as before and says so.
func TestRunKeepsRightsItCannotDrop(t *testing.T) {
	boundHome(t)
	stubLoop(t, true)
	canDrop = func() bool { return true }
	defer func() { canDrop = func() bool { return false } }()
	_, errOut, err := execute(t, "agent", "run") // lowCommand fails in tests
	if err != nil || !strings.Contains(errOut, "the administrator rights could not be dropped (a test started a program)") {
		t.Fatalf("%v\n%s", err, errOut)
	}
}

// `agent start` from an administrator terminal replaces an agent that lacks
// the rights to edit the hosts file, and leaves one that has them.
func TestStartGivesTheRunningAgentItsRights(t *testing.T) {
	dir, b := boundHome(t)
	b.Caps = []string{remote.CapHosts}
	if err := remote.SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	edits := false
	calls := fakeLaunch(t, dir, func(i *agentproc.Instance) error {
		i.SetHosts(0, edits)
		return untilStopped("connected")(i)
	})
	start := func(wantCalls int, want string) {
		t.Helper()
		if _, errOut, err := execute(t, "agent", "start"); err != nil || len(*calls) != wantCalls || !strings.Contains(errOut, want) {
			t.Fatalf("%v, %d launched\n%s", err, len(*calls), errOut)
		}
	}
	start(1, "from an administrator terminal")
	if out, _, _ := execute(t, "agent", "status"); !strings.Contains(out, "hosts edits: off") {
		t.Errorf("status\n%s", out)
	}
	start(1, "already running")
	canDrop = func() bool { return true }
	defer func() { canDrop = func() bool { return false } }()
	edits = true
	start(2, "starting the agent again")
	start(2, "already running")
}

// A helper that was killed: the agent goes on, and its state says that it can
// no longer edit the hosts file.
func TestAgentWithoutItsHelper(t *testing.T) {
	dir, hostsFile, hub, _ := enrolled(t)
	stdin, helperEnd := io.Pipe()
	root := newRoot()
	root.SetIn(stdin)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"agent", "run", "--" + helperFlag, helperEdits})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	if s := waitPhase(t, dir, agentproc.PhaseConnected); !s.HostsEdits || s.HelperPID != os.Getppid() {
		t.Errorf("state %+v", s)
	}
	_ = helperEnd.Close()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s, running, err := agentproc.Read(dir); err == nil && running && !s.HostsEdits && s.HelperPID == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the state still says that hosts edits work")
		}
	}
	job := remote.Job{Op: remote.OpHostsAdd, Args: remote.JobArgs{IP: "10.0.0.5", Hostnames: []string{"api.dev.local"}}}
	if r, err := hub.Relay("kid", job); err != nil || r.OK || r.Code != remote.CodePermissionDenied {
		t.Errorf("hosts.add: %+v %v", r, err)
	}
	if b, _ := os.ReadFile(hostsFile); strings.Contains(string(b), "api.dev.local") {
		t.Error("the file changed")
	}
	if _, err := agentproc.Stop(dir, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
