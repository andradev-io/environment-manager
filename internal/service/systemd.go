package service

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"
)

// systemdManager manages systemd user units on Linux.
type systemdManager struct{}

const systemdUnitTmpl = `[Unit]
Description={{.Description}}
After=network-online.target

[Service]
ExecStart={{.BinaryPath}} {{.Args}}
Restart=on-failure
RestartSec=5
{{range $k, $v := .Env}}Environment="{{$k}}={{$v}}"
{{end}}
[Install]
WantedBy=default.target
`

type systemdTemplateData struct {
	Description string
	BinaryPath  string
	Args        string
	Env         map[string]string
}

func (m *systemdManager) unitDir() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot determine home directory: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user"), nil
}

func (m *systemdManager) unitPath(name string) (string, error) {
	dir, err := m.unitDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".service"), nil
}

func (m *systemdManager) Install(cfg Config) error {
	dir, err := m.unitDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create systemd user unit dir: %w", err)
	}
	data := systemdTemplateData{
		Description: fmt.Sprintf("envmgr %s", cfg.Role),
		BinaryPath:  cfg.BinaryPath,
		Args:        strings.Join(cfg.Args, " "),
		Env:         cfg.Env,
	}
	t, err := template.New("unit").Parse(systemdUnitTmpl)
	if err != nil {
		return fmt.Errorf("parse unit template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return fmt.Errorf("render unit template: %w", err)
	}
	unitPath, err := m.unitPath(cfg.Name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, buf.Bytes(), 0644); err != nil {
		return fmt.Errorf("write unit file: %w", err)
	}
	if err := m.systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("daemon-reload: %w", err)
	}
	if err := m.systemctl("enable", cfg.Name+".service"); err != nil {
		return fmt.Errorf("enable unit: %w", err)
	}
	return nil
}

func (m *systemdManager) Uninstall(name string) error {
	_ = m.systemctl("disable", "--now", name+".service")
	unitPath, err := m.unitPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove unit file: %w", err)
	}
	_ = m.systemctl("daemon-reload")
	return nil
}

func (m *systemdManager) Status(name string) (Status, error) {
	out, err := exec.Command("systemctl", "--user", "status", name+".service").CombinedOutput()
	s := Status{}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			s.Installed = true
			s.Running = false
			s.ExitCode = exitErr.ExitCode()
			s.Error = strings.TrimSpace(string(out))
			return s, nil
		}
		if os.IsNotExist(err) || strings.Contains(err.Error(), "not-found") || strings.Contains(string(out), "could not be found") {
			return Status{}, nil
		}
		return Status{}, fmt.Errorf("systemctl status: %w", err)
	}
	s.Installed = true
	s.Running = strings.Contains(string(out), "active (running)")
	// Parse last run time from "Main PID" or "Active:" line is complex; skip for now.
	s.LastRun = time.Time{}
	return s, nil
}

func (m *systemdManager) systemctl(args ...string) error {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s (%w)", strings.Join(cmd.Args, " "), strings.TrimSpace(string(out)), err)
	}
	return nil
}
