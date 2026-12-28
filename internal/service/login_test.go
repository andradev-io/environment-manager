package service

import (
	"strings"
	"testing"
)

type mapValues map[string]string

func (m mapValues) Get(n string) (string, bool, error) { v, ok := m[n]; return v, ok, nil }
func (m mapValues) Set(n, v string) error              { m[n] = v; return nil }
func (m mapValues) Delete(n string) error              { delete(m, n); return nil }

// No test of this package touches the user's Run key or a scheduled task.
func init() {
	loginValues = mapValues{}
	deleteTask = func(string) {}
}

func TestLoginEntry(t *testing.T) {
	values, tasks := mapValues{"other": "x"}, []string{}
	oldV, oldT := loginValues, deleteTask
	loginValues, deleteTask = values, func(n string) { tasks = append(tasks, n) }
	defer func() { loginValues, deleteTask = oldV, oldT }()
	m := &windowsManager{}
	cfg := Config{Name: "envmgr-agent-run", Role: RoleAgent, BinaryPath: `C:\my apps\envmgr.exe`, Args: []string{"agent", "run"}, Home: `D:\my home`, Mode: ModeLogin}
	if err := m.Install(cfg); err != nil {
		t.Fatal(err)
	}
	if want := `"C:\my apps\envmgr.exe" agent start --no-wait --home "D:\my home"`; values[cfg.Name] != want {
		t.Errorf("entry %q, want %q", values[cfg.Name], want)
	}
	if len(tasks) != 1 || tasks[0] != cfg.Name {
		t.Errorf("the older task was not removed: %v", tasks)
	}
	if s, err := m.Status(cfg.Name); err != nil || !s.Installed || s.Mode != ModeLogin {
		t.Errorf("status %+v %v", s, err)
	}
	if err := m.Uninstall(cfg.Name); err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || values["other"] != "x" {
		t.Errorf("after uninstall %v", values)
	}
}

// `envmgr agent stop` must hold under launchd; a hub is always restarted.
func TestLaunchdKeepsAnAgentStopped(t *testing.T) {
	const onlyFailed = "<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>"
	if c := plistContent(Config{Role: RoleAgent}); !strings.Contains(c, onlyFailed) {
		t.Errorf("agent plist\n%s", c)
	}
	if c := plistContent(Config{Role: RoleParent}); !strings.Contains(c, "<key>KeepAlive</key><true/>") {
		t.Errorf("parent plist\n%s", c)
	}
}

func TestLoginEntryRefusals(t *testing.T) {
	cfg := Config{Name: "n", Role: RoleParent, BinaryPath: `C:\e.exe`}
	if _, err := loginCommand(cfg); err == nil || !strings.Contains(err.Error(), "only for the agent") {
		t.Errorf("parent: %v", err)
	}
	cfg.Role, cfg.Home = RoleAgent, `C:\`+strings.Repeat("h", 300)
	if _, err := loginCommand(cfg); err == nil || !strings.Contains(err.Error(), "Windows allows 260") {
		t.Errorf("long: %v", err)
	}
}
