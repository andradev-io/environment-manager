package parent

import (
	"bytes"
	ctx "context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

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

// installed returns the Config the fake recorded for name.
func installed(t *testing.T, f *service.FakeManager, name string) service.Config {
	t.Helper()
	cfg := f.LastInstallConfig(name)
	if cfg == nil {
		t.Fatalf("%s was not installed (calls %+v)", name, f.Calls)
	}
	return *cfg
}

// `parent service install` with ENVMGR_HOME set (a path with spaces) installs
// a service that runs `parent serve` with that home, which every Manager then
// passes as --home, and logs to <home>/parent/service.log.
func TestParentServiceInstallPassesHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "env mgr")
	t.Setenv("ENVMGR_HOME", home)
	f := fakeServiceManager(t)
	if _, stderr, err := run(t, "parent", "service", "install"); err != nil {
		t.Fatalf("install: %v (%s)", err, stderr)
	}
	cfg := installed(t, f, "envmgr-parent-serve")
	if cfg.Home != home {
		t.Errorf("Home %q, want ENVMGR_HOME %q", cfg.Home, home)
	}
	if want := []string{"parent", "serve", "--no-setup"}; !slices.Equal(cfg.Args, want) {
		t.Errorf("Args %q, want %q", cfg.Args, want)
	}
	if want := filepath.Join(home, "parent", "service.log"); cfg.LogFile != want {
		t.Errorf("LogFile %q, want %q", cfg.LogFile, want)
	}
}

// Without ENVMGR_HOME the service gets no home: it runs on the default home,
// and nothing about the home is passed. The default home is pointed at a
// temporary folder and never created.
func TestParentServiceInstallWithoutHome(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("APPDATA", cfgDir)         // os.UserConfigDir on Windows
	t.Setenv("XDG_CONFIG_HOME", cfgDir) // on Linux
	t.Setenv("HOME", cfgDir)            // on macOS
	t.Setenv("ENVMGR_HOME", "")
	os.Unsetenv("ENVMGR_HOME") // t.Setenv puts it back after the test
	f := fakeServiceManager(t)
	if _, stderr, err := run(t, "parent", "service", "install"); err != nil {
		t.Fatalf("install: %v (%s)", err, stderr)
	}
	cfg := installed(t, f, "envmgr-parent-serve")
	if cfg.Home != "" {
		t.Errorf("Home %q, want none without ENVMGR_HOME", cfg.Home)
	}
	userCfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(userCfg, "envmgr", "parent", "service.log"); cfg.LogFile != want {
		t.Errorf("LogFile %q, want %q", cfg.LogFile, want)
	}
	if entries, _ := os.ReadDir(cfgDir); len(entries) != 0 {
		t.Errorf("install created %v in the config folder", entries)
	}
}

// The shared install command logs an agent service in the agent folder, never
// in (or creating) the parent folder, which a child does not have.
func TestServiceInstallLogsInTheRoleFolder(t *testing.T) {
	home := filepath.Join(t.TempDir(), "env mgr")
	t.Setenv("ENVMGR_HOME", home)
	f := fakeServiceManager(t)
	for _, tc := range []struct {
		role service.Role
		dir  string
		args []string
	}{
		{service.RoleAgent, "agent", []string{"agent", "run"}},
		{service.RoleParent, "parent", []string{"parent", "serve", "--no-setup"}},
	} {
		cmd := newServiceInstallCmd(tc.role)
		var errOut bytes.Buffer
		cmd.SetOut(&errOut)
		cmd.SetErr(&errOut)
		cmd.SetArgs([]string{})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s install: %v (%s)", tc.role, err, errOut.String())
		}
		cfg := installed(t, f, service.ServiceName(tc.role))
		if want := filepath.Join(home, tc.dir, "service.log"); cfg.LogFile != want {
			t.Errorf("%s LogFile %q, want %q", tc.role, cfg.LogFile, want)
		}
		if !slices.Equal(cfg.Args, tc.args) || cfg.Home != home {
			t.Errorf("%s Args %q Home %q, want %q and %q", tc.role, cfg.Args, cfg.Home, tc.args, home)
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("install created the home (%v)", err)
	}
}

// `parent serve --home <dir>` runs the hub on that home, ahead of
// ENVMGR_HOME: its state goes under <dir>/parent and the environment's home
// is never touched. This is how an installed service names its home (a
// Windows scheduled task cannot carry ENVMGR_HOME). Only a loopback listener
// on a port the system picks and temporary folders are used.
func TestServeHomeFlagPicksTheHome(t *testing.T) {
	envHome := t.TempDir()
	t.Setenv("ENVMGR_HOME", envHome)
	flagHome := filepath.Join(t.TempDir(), "env mgr")

	serveCtx, stopServe := ctx.WithCancel(ctx.Background())
	var serveErr syncBuffer
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- runContext(serveCtx, &serveErr, "parent", "serve", "--addr", "127.0.0.1:0", "--home", flagHome)
		close(finished)
	}()
	// Whatever happens below, serve is stopped and gone before the test ends.
	t.Cleanup(func() {
		stopServe()
		select {
		case <-finished:
		case <-time.After(onlineDeadline):
		}
	})
	waitForHub(t, filepath.Join(flagHome, "parent"), done, &serveErr)
	if entries, _ := os.ReadDir(envHome); len(entries) != 0 {
		t.Errorf("serve --home wrote %v into ENVMGR_HOME", entries)
	}
	stopServe()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("parent serve: %v\n%s", err, serveErr.String())
		}
	case <-time.After(onlineDeadline):
		t.Fatalf("parent serve did not stop\n%s", serveErr.String())
	}
}
