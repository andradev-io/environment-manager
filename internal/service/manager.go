// Package service installs, uninstalls and queries background services that
// keep `envmgr parent serve` or `envmgr agent run` running across reboots.
//
// Each OS has its own Manager implementation (systemd user unit on Linux,
// launchd agent on macOS; sign-in entry, scheduled task or Windows service on
// Windows).
// Tests use FakeManager; no test ever calls real OS service APIs.
package service

import "time"

// Role distinguishes the two long-running envmgr processes.
type Role string

const (
	// RoleParent is `envmgr parent serve`.
	RoleParent Role = "parent"
	// RoleAgent is `envmgr agent run`.
	RoleAgent Role = "agent"
)

// Mode picks the Windows service model; ignored on other platforms.
type Mode string

const (
	// ModeLogin starts the agent in the background at sign-in (the agent's
	// default; no elevation; login.go).
	ModeLogin Mode = "login"
	// ModeTask installs a Scheduled Task (the parent's default).
	ModeTask Mode = "task"
	// ModeService installs a Windows Service (requires elevation).
	ModeService Mode = "service"
)

// Config is everything a Manager needs to install a service.
type Config struct {
	Name       string   // unit/task/service name
	Role       Role     // parent or agent
	BinaryPath string   // absolute path to the envmgr binary
	Args       []string // arguments after the binary (e.g. ["parent", "serve"])
	LogFile    string   // absolute path to the log file
	// Home is the absolute envmgr home the service runs with, passed as
	// --home after Args on every platform (see HomeFlag); empty leaves the
	// service on the default home of the account it runs as, and then
	// nothing about the home is written.
	Home string
	Mode Mode // windows only; ignored elsewhere
}

// Status is what Manager.Status returns.
type Status struct {
	Installed bool      // unit/task/service exists
	Running   bool      // currently active
	LastRun   time.Time // zero when unknown or never ran
	ExitCode  int       // last exit code; meaningful only when !Running
	Error     string    // human-readable error from the OS, if any
	Mode      Mode      // which mode was detected (windows); empty elsewhere
}

// Manager is the OS-specific service lifecycle.
type Manager interface {
	Install(cfg Config) error
	Uninstall(name string) error
	Status(name string) (Status, error)
}
