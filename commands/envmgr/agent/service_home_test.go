package agent

import (
	ctx "context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/hosts"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
)

// fakeServiceManager makes the service commands use a new FakeManager until
// the test ends, so no test installs, removes or queries a real service.
func fakeServiceManager(t *testing.T) *service.FakeManager {
	t.Helper()
	if !service.Supported(runtime.GOOS) {
		t.Skipf("service commands are not supported on %s", runtime.GOOS)
	}
	f := service.NewFakeManager()
	orig := newServiceManager
	newServiceManager = func() service.Manager { return f }
	t.Cleanup(func() { newServiceManager = orig })
	return f
}

// `agent service install` with ENVMGR_HOME set (a path with spaces) installs
// a service that runs `agent run` with that home, which every Manager then
// passes as --home, and logs to <home>/agent/service.log: the agent folder,
// never the parent folder a child does not have. Status and uninstall work on
// the same service name.
func TestAgentServiceInstallPassesHomeAndLogsInAgentFolder(t *testing.T) {
	home := filepath.Join(t.TempDir(), "env mgr")
	t.Setenv("ENVMGR_HOME", home)
	f := fakeServiceManager(t)
	if _, stderr, err := execute(t, "agent", "service", "install"); err != nil {
		t.Fatalf("install: %v (%s)", err, stderr)
	}
	cfg := f.LastInstallConfig("envmgr-agent-run")
	if cfg == nil {
		t.Fatalf("envmgr-agent-run was not installed (calls %+v)", f.Calls)
	}
	if cfg.Home != home {
		t.Errorf("Home %q, want ENVMGR_HOME %q", cfg.Home, home)
	}
	if want := []string{"agent", "run"}; !slices.Equal(cfg.Args, want) {
		t.Errorf("Args %q, want %q", cfg.Args, want)
	}
	if want := filepath.Join(home, "agent", "service.log"); cfg.LogFile != want {
		t.Errorf("LogFile %q, want %q", cfg.LogFile, want)
	}
	if _, err := os.Stat(filepath.Join(home, "parent")); !os.IsNotExist(err) {
		t.Errorf("install created the parent folder on a child (%v)", err)
	}

	out, _, err := execute(t, "agent", "service", "status")
	if err != nil || !strings.Contains(out, "envmgr-agent-run: installed") {
		t.Errorf("status: %v %q", err, out)
	}
	if _, _, err := execute(t, "agent", "service", "uninstall"); err != nil || f.CallCount("Uninstall", "envmgr-agent-run") != 1 {
		t.Errorf("uninstall: %v, calls %+v", err, f.Calls)
	}
}

// Without ENVMGR_HOME the agent service gets no home and runs on the default
// one; nothing about the home is passed. The default home is pointed at a
// temporary folder and never created.
func TestAgentServiceInstallWithoutHome(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)         // os.UserConfigDir on Windows
	t.Setenv("XDG_CONFIG_HOME", cfgDir) // on Linux
	t.Setenv("HOME", cfgDir)            // on macOS
	t.Setenv("ENVMGR_HOME", "")
	os.Unsetenv("ENVMGR_HOME") // t.Setenv puts it back after the test
	f := fakeServiceManager(t)
	if _, stderr, err := execute(t, "agent", "service", "install"); err != nil {
		t.Fatalf("install: %v (%s)", err, stderr)
	}
	cfg := f.LastInstallConfig("envmgr-agent-run")
	if cfg == nil {
		t.Fatalf("envmgr-agent-run was not installed (calls %+v)", f.Calls)
	}
	if cfg.Home != "" {
		t.Errorf("Home %q, want none without ENVMGR_HOME", cfg.Home)
	}
	userCfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(userCfg, "envmgr", "agent", "service.log"); cfg.LogFile != want {
		t.Errorf("LogFile %q, want %q", cfg.LogFile, want)
	}
	if entries, _ := os.ReadDir(cfgDir); len(entries) != 0 {
		t.Errorf("install created %v in the config folder", entries)
	}
}

// `agent run --home <dir>` reads the binding from <dir>/agent, ahead of
// ENVMGR_HOME, and connects with it; the environment's home is never touched.
// This is how an installed service names its home (a Windows scheduled task
// cannot carry ENVMGR_HOME). The parent is a hub on a loopback port the
// system picks, everything else is in temporary folders, the hosts file is
// never touched and no real signal is caught (fakeSystemSignals).
func TestAgentRunHomeFlagPicksTheHome(t *testing.T) {
	envHome := t.TempDir()
	t.Setenv("ENVMGR_HOME", envHome)
	t.Setenv(hosts.EnvFile, filepath.Join(t.TempDir(), "hosts"))
	flagHome := filepath.Join(t.TempDir(), "env mgr")
	const deadline = 30 * time.Second // generous for a loaded machine

	st := remote.NewHubState(filepath.Join(t.TempDir(), "parent"))
	rh, err := remote.StartHub(remote.HubConfig{State: st}, "127.0.0.1:0", remote.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rh.Close() })
	code, _, err := remote.CreateJoinCode(st, rh.Identity.Fingerprint, rh.PublicAddr, "kid", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Join(ctx.Background(), filepath.Join(flagHome, "agent"), code, "", false); err != nil {
		t.Fatal(err)
	}

	sigs := fakeSystemSignals(t)
	runCtx, stopRun := ctx.WithCancel(ctx.Background())
	var errOut syncBuffer
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		root := newRoot()
		root.SetOut(io.Discard)
		root.SetErr(&errOut)
		root.SetArgs([]string{"agent", "run", "--home", flagHome})
		done <- root.ExecuteContext(runCtx)
		close(finished)
	}()
	// Whatever happens below, the loop is stopped and gone before the test
	// ends.
	t.Cleanup(func() {
		stopRun()
		select {
		case <-finished:
		case <-time.After(deadline):
		}
	})
	select {
	case <-sigs.registered:
	case err := <-done:
		t.Fatalf("agent run --home ended early: %v\n%s", err, errOut.String())
	case <-time.After(deadline):
		t.Fatalf("agent run --home never started its loop\n%s", errOut.String())
	}
	for until := time.Now().Add(deadline); !strings.Contains(errOut.String(), "envmgr agent: connected\n"); {
		select {
		case err := <-done:
			t.Fatalf("agent run --home ended early: %v\n%s", err, errOut.String())
		default:
		}
		if time.Now().After(until) {
			t.Fatalf("agent run --home never connected\n%s", errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopRun()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("agent run --home: %v\n%s", err, errOut.String())
		}
	case <-time.After(deadline):
		t.Fatalf("agent run --home did not stop\n%s", errOut.String())
	}
	if entries, _ := os.ReadDir(envHome); len(entries) != 0 {
		t.Errorf("agent run --home wrote %v into ENVMGR_HOME", entries)
	}
}

// With --home the agent's BindingDir is <home>/agent as well: the folder
// every dotfiles job reads parent.json from again (credential and local
// allowance) and where the reconcile narrows the allowances. It is never the
// environment's home. The loop is stubbed (stubLoop): no network.
func TestAgentRunHomeFlagSetsBindingDir(t *testing.T) {
	envHome := t.TempDir()
	t.Setenv("ENVMGR_HOME", envHome)
	t.Setenv(hosts.EnvFile, filepath.Join(t.TempDir(), "hosts"))
	flagHome := filepath.Join(t.TempDir(), "env mgr")
	got := stubLoop(t, false)
	p := newFakeParent(t)
	dir := filepath.Join(flagHome, "agent")
	if err := remote.SaveBinding(dir, p.binding("hub")); err != nil {
		t.Fatal(err)
	}
	fakeSystemSignals(t)
	root := newRoot()
	root.SetOut(io.Discard)
	var errOut syncBuffer
	root.SetErr(&errOut)
	root.SetArgs([]string{"agent", "run", "--home", flagHome})
	if err := root.Execute(); err != nil {
		t.Fatalf("agent run --home: %v\n%s", err, errOut.String())
	}
	if len(*got) != 1 {
		t.Fatalf("the agent ran %d times\n%s", len(*got), errOut.String())
	}
	if a := (*got)[0]; a.BindingDir != dir {
		t.Fatalf("BindingDir %q, want %q", a.BindingDir, dir)
	}
	if entries, _ := os.ReadDir(envHome); len(entries) != 0 {
		t.Errorf("agent run --home wrote %v into ENVMGR_HOME", entries)
	}
}
