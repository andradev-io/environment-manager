package service

import (
	"errors"
	"testing"
)

func TestFakeManager_InstallRecordsCall(t *testing.T) {
	f := NewFakeManager()
	cfg := Config{
		Name:       "envmgr-parent-serve",
		Role:       RoleParent,
		BinaryPath: "/usr/local/bin/envmgr",
		Args:       []string{"parent", "serve"},
		LogFile:    "/tmp/envmgr.log",
		Env:        map[string]string{"ENVMGR_HOME": "/home/user/.envmgr"},
	}
	if err := f.Install(cfg); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if got := f.CallCount("Install", cfg.Name); got != 1 {
		t.Errorf("CallCount(Install) = %d, want 1", got)
	}
	lc := f.LastInstallConfig(cfg.Name)
	if lc == nil {
		t.Fatal("LastInstallConfig returned nil")
	}
	if lc.BinaryPath != cfg.BinaryPath {
		t.Errorf("BinaryPath = %q, want %q", lc.BinaryPath, cfg.BinaryPath)
	}
	if len(lc.Args) != 2 || lc.Args[0] != "parent" || lc.Args[1] != "serve" {
		t.Errorf("Args = %v, want [parent serve]", lc.Args)
	}
	s, _ := f.Status(cfg.Name)
	if !s.Installed {
		t.Error("Status after Install: Installed = false")
	}
}

func TestFakeManager_UninstallIsIdempotent(t *testing.T) {
	f := NewFakeManager()
	name := "envmgr-agent-run"
	if err := f.Uninstall(name); err != nil {
		t.Fatalf("Uninstall on non-existent: %v", err)
	}
	if err := f.Uninstall(name); err != nil {
		t.Fatalf("second Uninstall: %v", err)
	}
	if got := f.CallCount("Uninstall", name); got != 2 {
		t.Errorf("CallCount(Uninstall) = %d, want 2", got)
	}
	s, _ := f.Status(name)
	if s.Installed {
		t.Error("Status after Uninstall: Installed = true")
	}
}

func TestFakeManager_StatusNotInstalled(t *testing.T) {
	f := NewFakeManager()
	s, err := f.Status("nonexistent")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if s.Installed {
		t.Error("Status of nonexistent: Installed = true")
	}
}

func TestFakeManager_ConfigurableError(t *testing.T) {
	f := NewFakeManager()
	want := errors.New("boom")
	f.SetError("Install", "test-svc", want)
	err := f.Install(Config{Name: "test-svc"})
	if !errors.Is(err, want) {
		t.Errorf("Install error = %v, want %v", err, want)
	}
}

func TestFakeManager_SetStatus(t *testing.T) {
	f := NewFakeManager()
	f.SetStatus("svc", Status{Installed: true, Running: true})
	s, _ := f.Status("svc")
	if !s.Running {
		t.Error("SetStatus Running not reflected")
	}
}

func TestNewManager_Fake(t *testing.T) {
	m := NewManager("fake")
	if _, ok := m.(*FakeManager); !ok {
		t.Errorf("NewManager(fake) type = %T, want *FakeManager", m)
	}
}

func TestSupported(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		if !Supported(goos) {
			t.Errorf("Supported(%q) = false, want true", goos)
		}
	}
	if Supported("plan9") {
		t.Error("Supported(plan9) = true, want false")
	}
}

func TestServiceName(t *testing.T) {
	if got := ServiceName(RoleParent); got != "envmgr-parent-serve" {
		t.Errorf("ServiceName(parent) = %q", got)
	}
	if got := ServiceName(RoleAgent); got != "envmgr-agent-run" {
		t.Errorf("ServiceName(agent) = %q", got)
	}
}
