package service

import (
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// windowsManager manages sign-in entries, Scheduled Tasks or Windows Services.
type windowsManager struct{}

func (m *windowsManager) Install(cfg Config) error {
	switch cfg.Mode {
	case ModeService:
		return m.installService(cfg)
	case ModeLogin:
		return m.installLogin(cfg)
	default:
		return m.installTask(cfg)
	}
}

func (m *windowsManager) installTask(cfg Config) error {
	out, err := exec.Command("schtasks", taskCreateArgs(cfg)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// taskCreateArgs are the schtasks arguments that create the scheduled task
// for cfg. A task carries no environment variables, so the home reaches it as
// --home in the /TR command line.
func taskCreateArgs(cfg Config) []string {
	return []string{
		"/Create", "/TN", cfg.Name,
		"/TR", windowsCommandLine(cfg.BinaryPath, cfg.command()),
		"/SC", "ONLOGON",
		"/RL", "LIMITED",
		"/F",
	}
}

// serviceCreateArgs are the sc arguments that register the Windows service
// for cfg; the home reaches it as --home in binPath=, as for the task.
func serviceCreateArgs(cfg Config) []string {
	return []string{"create", cfg.Name, "binPath=", windowsCommandLine(cfg.BinaryPath, cfg.command()), "start=", "auto"}
}

// windowsCommandLine is the command line the task or the service starts:
// binary in double quotes (a Windows path holds no "), then each argument
// quoted by windowsArg. exec.Command quotes this whole line once more for
// schtasks or sc, which store it as given here.
func windowsCommandLine(binary string, args []string) string {
	var b strings.Builder
	b.WriteString(`"` + binary + `"`)
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(windowsArg(a))
	}
	return b.String()
}

// windowsArg quotes s as one argument of a Windows command line so that the
// Microsoft C runtime rules, which Go's os.Args follows, read it back
// unchanged: an argument that is empty or holds a space, a tab, a quote or a
// control character goes in double quotes, a " gets a backslash, and the
// backslashes right before a " or the closing quote are doubled.
func windowsArg(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r == ' ' || r == '"' || isControl(r) }) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range s {
		switch r {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes+1))
			slashes = 0
		default:
			slashes = 0
		}
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteByte('"')
	return b.String()
}

func (m *windowsManager) installService(cfg Config) error {
	out, err := exec.Command("sc", serviceCreateArgs(cfg)...).CombinedOutput()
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
	if had, err := uninstallLogin(name); had || err != nil {
		return err
	}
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
	if _, ok, err := loginValues.Get(name); err != nil {
		return s, fmt.Errorf("sign-in entry: %w", err)
	} else if ok {
		// Whether the agent runs is not known here: see internal/agentproc.
		return Status{Installed: true, Mode: ModeLogin}, nil
	}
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
