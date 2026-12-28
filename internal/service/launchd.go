package service

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// launchdManager manages launchd agents on macOS.
type launchdManager struct{}

type plistDict struct {
	XMLName           xml.Name `xml:"plist"`
	Version           string   `xml:"version,attr"`
	Label             string   `xml:"dict>key,omitempty"`
	LabelValue        string   `xml:"dict>string,omitempty"`
	ProgramArguments  []string `xml:"-"`
	RunAtLoad         bool     `xml:"-"`
	KeepAlive         bool     `xml:"-"`
	StandardOutPath   string   `xml:"-"`
	StandardErrorPath string   `xml:"-"`
}

func (m *launchdManager) plistPath(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", name+".plist")
}

func (m *launchdManager) writePlist(cfg Config) error {
	dir := filepath.Dir(m.plistPath(cfg.Name))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create LaunchAgents dir: %w", err)
	}
	return os.WriteFile(m.plistPath(cfg.Name), []byte(plistContent(cfg)), 0644)
}

// plistContent is the launchd agent's property list for cfg. The home
// reaches the service as --home in ProgramArguments, as on the other
// platforms. Every value is XML-escaped, so a name or path holding & or <
// keeps the plist valid.
func plistContent(cfg Config) string {
	args := append([]string{cfg.BinaryPath}, cfg.command()...)
	logFile := xmlEscape(cfg.LogFile)
	keepAlive := "<true/>"
	if cfg.Role == RoleAgent {
		// An agent that ended without an error was stopped on purpose
		// (`envmgr agent stop`), or another one runs already.
		keepAlive = "<dict><key>SuccessfulExit</key><false/></dict>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key><string>%s</string>
    <key>ProgramArguments</key>
    <array>%s</array>
    <key>RunAtLoad</key><true/>
    <key>KeepAlive</key>%s
    <key>StandardOutPath</key><string>%s</string>
    <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, xmlEscape(cfg.Name), arrayXML(args), keepAlive, logFile, logFile)
}

func arrayXML(items []string) string {
	var b strings.Builder
	for _, item := range items {
		fmt.Fprintf(&b, "<string>%s</string>", xmlEscape(item))
	}
	return b.String()
}

func xmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	return s
}

func (m *launchdManager) Install(cfg Config) error {
	if err := m.writePlist(cfg); err != nil {
		return err
	}
	out, err := exec.Command("launchctl", "load", m.plistPath(cfg.Name)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl load: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (m *launchdManager) Uninstall(name string) error {
	p := m.plistPath(name)
	_, _ = exec.Command("launchctl", "unload", p).CombinedOutput()
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove plist: %w", err)
	}
	return nil
}

func (m *launchdManager) Status(name string) (Status, error) {
	out, err := exec.Command("launchctl", "list", name).CombinedOutput()
	s := Status{}
	if err != nil {
		if strings.Contains(string(out), "Could not find specified service") || os.IsNotExist(err) {
			return Status{}, nil
		}
		return Status{}, fmt.Errorf("launchctl list: %w", err)
	}
	s.Installed = true
	s.Running = !strings.Contains(string(out), "not running")
	s.LastRun = time.Time{}
	return s, nil
}
