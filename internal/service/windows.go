package service

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// windowsManager manages Scheduled Tasks or Windows Services.
type windowsManager struct{}

func (m *windowsManager) Install(cfg Config) error {
	switch cfg.Mode {
	case ModeService:
		return m.installService(cfg)
	default:
		return m.installTask(cfg)
	}
}

func (m *windowsManager) installTask(cfg Config) error {
	args := []string{
		"/Create", "/TN", cfg.Name,
		"/TR", fmt.Sprintf(`"%s" %s`, cfg.BinaryPath, strings.Join(cfg.Args, " ")),
		"/SC", "ONLOGON",
		"/RL", "LIMITED",
		"/F",
	}
	out, err := exec.Command("schtasks", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (m *windowsManager) installService(cfg Config) error {
	binPath := fmt.Sprintf(`"%s" %s`, cfg.BinaryPath, strings.Join(cfg.Args, " "))
	args := []string{"create", cfg.Name, "binPath=", binPath, "start=", "auto"}
	out, err := exec.Command("sc", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sc create: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	out, err = exec.Command("sc", "failure", cfg.Name, "reset=", "86400", "actions=", "restart/60000/restart/60000/restart/60000").CombinedOutput()
	if err != nil {
		return fmt.Errorf("sc failure: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	out, err = exec.Command("sc", "start", cfg.Name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sc start: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (m *windowsManager) Uninstall(name string) error {
	// Try task first.
	out, err := exec.Command("schtasks", "/Delete", "/TN", name, "/F").CombinedOutput()
	if err == nil {
		return nil
	}
	if !strings.Contains(string(out), "does not exist") && !strings.Contains(string(out), "ERROR: The system cannot find") {
		// Might be a service instead; fall through.
	}
	out, err = exec.Command("sc", "stop", name).CombinedOutput()
	_ = out // best-effort stop
	out, err = exec.Command("sc", "delete", name).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "does not exist") || strings.Contains(string(out), "The specified service does not exist") {
			return nil // idempotent
		}
		return fmt.Errorf("sc delete: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (m *windowsManager) Status(name string) (Status, error) {
	s := Status{}
	// Check scheduled task.
	out, err := exec.Command("schtasks", "/Query", "/TN", name, "/FO", "LIST", "/V").CombinedOutput()
	if err == nil && !strings.Contains(string(out), "does not exist") {
		s.Installed = true
		s.Mode = ModeTask
		s.Running = strings.Contains(string(out), "Running")
		return s, nil
	}
	// Check service.
	out, err = exec.Command("sc", "query", name).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "does not exist") || strings.Contains(string(out), "The specified service does not exist") {
			return Status{}, nil
		}
		return Status{}, fmt.Errorf("sc query: %w", err)
	}
	s.Installed = true
	s.Mode = ModeService
	s.Running = strings.Contains(string(out), "RUNNING")
	s.LastRun = time.Time{}
	return s, nil
}
