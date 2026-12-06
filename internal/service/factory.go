package service

import "runtime"

// NewManager returns the Manager for goos. Tests pass "fake"; production code
// passes runtime.GOOS (or "" to use it automatically). An unknown goos returns
// a FakeManager so callers always get a usable value; the CLI checks
// Supported() before attempting real work.
func NewManager(goos string) Manager {
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "linux":
		return &systemdManager{}
	case "darwin":
		return &launchdManager{}
	case "windows":
		return &windowsManager{}
	case "fake":
		return NewFakeManager()
	default:
		return NewFakeManager()
	}
}

// Supported reports whether goos has a real Manager implementation.
func Supported(goos string) bool {
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "linux", "darwin", "windows":
		return true
	}
	return false
}

// ServiceName returns the conventional unit/task/service name for role.
func ServiceName(role Role) string {
	switch role {
	case RoleParent:
		return "envmgr-parent-serve"
	case RoleAgent:
		return "envmgr-agent-run"
	}
	return "envmgr-unknown"
}
