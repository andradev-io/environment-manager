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
	"unicode"
)

// systemdManager manages systemd user units on Linux.
type systemdManager struct{}

const systemdUnitTmpl = `[Unit]
Description={{.Description}}
After=network-online.target

[Service]
ExecStart={{.ExecStart}}
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`

type systemdTemplateData struct {
	Description string
	ExecStart   string // already quoted by systemdCommandLine
}

// systemdUnit renders the user unit for cfg. The home reaches the service as
// --home in ExecStart, as on the other platforms, never as Environment=.
func systemdUnit(cfg Config) ([]byte, error) {
	data := systemdTemplateData{
		Description: fmt.Sprintf("envmgr %s", cfg.Role),
		ExecStart:   systemdCommandLine(cfg.BinaryPath, cfg.command()),
	}
	t, err := template.New("unit").Parse(systemdUnitTmpl)
	if err != nil {
		return nil, fmt.Errorf("parse unit template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render unit template: %w", err)
	}
	return buf.Bytes(), nil
}

// systemdCommandLine is the ExecStart value that runs binary with args, one
// systemd word each: the program path first, then each argument.
func systemdCommandLine(binary string, args []string) string {
	words := make([]string, 0, len(args)+1)
	words = append(words, systemdProgram(binary))
	for _, a := range args {
		words = append(words, systemdWord(a))
	}
	return strings.Join(words, " ")
}

// systemdProgram writes path as the first word of a systemd command line, the
// program to run. % is doubled, since systemd resolves specifiers there as in
// every word, but $ is not: systemd substitutes no variables in the program
// path and runs it as written, so a doubled $ would name another file. The
// quoting is systemdQuote's.
func systemdProgram(path string) string {
	return systemdQuote(strings.ReplaceAll(path, "%", "%%"))
}

// systemdWord writes s as one argument of a systemd command line. % and $ are
// doubled, since systemd expands specifiers and variables in arguments inside
// quotes too. The quoting is systemdQuote's.
func systemdWord(s string) string {
	return systemdQuote(strings.NewReplacer("%", "%%", "$", "$$").Replace(s))
}

// systemdQuote writes s, its % and $ already doubled where needed, as one
// systemd word. A word that is empty or holds whitespace, a quote, a
// backslash, a semicolon or a control character goes in double quotes, with a
// backslash before " and \ and a \xNN escape for a control character.
func systemdQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, systemdSpecial) {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case isControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// systemdSpecial reports whether r makes a systemd word need quotes.
func systemdSpecial(r rune) bool {
	return unicode.IsSpace(r) || isControl(r) || strings.ContainsRune(`"'\;`, r)
}

// isControl reports whether r is an ASCII control character.
func isControl(r rune) bool {
	return r < 0x20 || r == 0x7f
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
	unit, err := systemdUnit(cfg)
	if err != nil {
		return err
	}
	unitPath, err := m.unitPath(cfg.Name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, unit, 0644); err != nil {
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
