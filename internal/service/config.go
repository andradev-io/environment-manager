package service

import (
	"fmt"
	"os"
	"path/filepath"
)

// logFileName is the service log in the role's own folder.
const logFileName = "service.log"

// NewConfig is the Config that installs role's service: the envmgr binary at
// binaryPath running `parent serve` or `agent run` against home ("" for the
// default home; see HomeFromEnv), logging to service.log in roleDir, the
// role's own folder (<home>/parent for the parent, <home>/agent for the
// agent). mode picks the Windows model.
func NewConfig(role Role, binaryPath, home, roleDir string, mode Mode) (Config, error) {
	args, err := runArgs(role)
	if err != nil {
		return Config{}, err
	}
	logFile, err := filepath.Abs(filepath.Join(roleDir, logFileName))
	if err != nil {
		return Config{}, fmt.Errorf("service log path: %w", err)
	}
	return Config{
		Name:       ServiceName(role),
		Role:       role,
		BinaryPath: binaryPath,
		Args:       args,
		LogFile:    logFile,
		Home:       home,
		Mode:       mode,
	}, nil
}

// InstallConfig is NewConfig for this envmgr binary (links resolved) and the
// home ENVMGR_HOME names now (HomeFromEnv).
func InstallConfig(role Role, roleDir string, mode Mode) (Config, error) {
	binPath, err := os.Executable()
	if err != nil {
		return Config{}, fmt.Errorf("resolve binary path: %w", err)
	}
	binPath, err = filepath.EvalSymlinks(binPath)
	if err != nil {
		return Config{}, fmt.Errorf("resolve symlinks: %w", err)
	}
	home, err := HomeFromEnv()
	if err != nil {
		return Config{}, err
	}
	return NewConfig(role, binPath, home, roleDir, mode)
}

// runArgs are the arguments that run role in the foreground. A service hub
// runs with --no-setup (phase G, decision G4-19): a Windows scheduled task
// keeps no stderr and a launchd log file is world-readable by default, so a
// setup code printed there would be lost or exposed; its admin is made with
// `envmgr parent admin init`.
func runArgs(role Role) ([]string, error) {
	switch role {
	case RoleParent:
		return []string{"parent", "serve", "--no-setup"}, nil
	case RoleAgent:
		return []string{"agent", "run"}, nil
	}
	return nil, fmt.Errorf("unknown service role %q", role)
}
