package service

import (
	"fmt"
	"os/exec"
	"strings"
)

// The login mode (Windows, agent only): a value under the user's own
// HKCU\Software\Microsoft\Windows\CurrentVersion\Run runs `envmgr agent start`
// at sign-in, and that starts the agent in the background. It replaces the
// scheduled task the agent had before, which Microsoft Defender can take for
// malware (seen 2026-12-27: Behavior:Win32/Execution.A!ml, envmgr.exe was
// quarantined) and which Windows ends after 72 hours and on battery.

// runValues is where the login entries are kept: the user's Run key on
// Windows; tests use a map or another key.
type runValues interface {
	Get(name string) (value string, ok bool, err error)
	Set(name, value string) error
	Delete(name string) error // no error when there is none
}

// loginValues is a variable only so a test can stand in for the registry;
// production always uses the user's own Run key.
var loginValues = userRunKey()

// maxRunCommand is the longest command line Windows runs from the Run key.
const maxRunCommand = 260

// loginCommand is the command line the sign-in runs for cfg.
func loginCommand(cfg Config) (string, error) {
	if cfg.Role != RoleAgent {
		return "", fmt.Errorf("mode %s is only for the agent", ModeLogin)
	}
	cfg.Args = []string{"agent", "start", "--no-wait"}
	line := windowsCommandLine(cfg.BinaryPath, cfg.command())
	if n := len([]rune(line)); n > maxRunCommand {
		return "", fmt.Errorf("the command to run at sign-in is %d characters long and Windows allows %d: move envmgr.exe or its home to a shorter path", n, maxRunCommand)
	}
	return line, nil
}

func (m *windowsManager) installLogin(cfg Config) error {
	line, err := loginCommand(cfg)
	if err != nil {
		return err
	}
	if err := loginValues.Set(cfg.Name, line); err != nil {
		return fmt.Errorf("sign-in entry: %w", err)
	}
	deleteTask(cfg.Name) // one an earlier envmgr made would start a second agent
	return nil
}

// deleteTask ends and removes the scheduled task name, if there is one. It is a
// variable only so a test never runs schtasks.
var deleteTask = func(name string) {
	// Deleting a task leaves its program running, and an agent of
	// v1.0.0-beta.15 or older takes no lock that would show it.
	_ = exec.Command("schtasks", "/End", "/TN", name).Run()
	_ = exec.Command("schtasks", "/Delete", "/TN", name, "/F").Run()
}

// uninstallLogin removes the login entry name and reports whether there was one.
func uninstallLogin(name string) (bool, error) {
	v, ok, err := loginValues.Get(name)
	if err != nil || !ok || strings.TrimSpace(v) == "" {
		return false, err
	}
	if err := loginValues.Delete(name); err != nil {
		return false, fmt.Errorf("sign-in entry: %w", err)
	}
	deleteTask(name)
	return true, nil
}
