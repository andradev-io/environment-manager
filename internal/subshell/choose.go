package subshell

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strings"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Choice is the shell to start.
type Choice struct {
	Kind shell.Kind
	Path string
}

// UnsupportedError says that envmgr cannot start the shell Program. Run
// without the activation code, it can still be given a profile.
type UnsupportedError struct {
	Reason  string
	Program string
	Profile string // for the suggested command; "" means "<profile>"
}

func (e *UnsupportedError) Error() string {
	name := e.Profile
	if name == "" {
		name = "<profile>"
	}
	return fmt.Sprintf("%s; or run it with the profile: envmgr run %s -- %s", e.Reason, name, e.Program)
}

// Machine is what the choice of a shell depends on. Tests simulate one.
type Machine struct {
	GOOS   string
	Env    []string                               // where PATH and SHELL are read
	Parent func() string                          // program of the parent process, "" when unknown
	Stat   func(path string) (fs.FileInfo, error) // must follow symbolic links
}

// Host is this machine. The shell is looked up in the environment without the
// active profile (shell.CleanEnviron): a profile does not choose the program
// that receives the next one's values.
func Host() Machine {
	return Machine{GOOS: runtime.GOOS, Env: shell.CleanEnviron(os.Environ()), Parent: parentProgram, Stat: os.Stat}
}

// Choose picks the shell for a --shell value; empty means the user's own shell.
func (m Machine) Choose(flag string) (Choice, error) {
	name := strings.ToLower(strings.TrimSpace(flag))
	switch {
	case name != "":
		return m.byName(name)
	case m.GOOS == "windows":
		return m.windowsDefault()
	default:
		return m.unixDefault()
	}
}

func (m Machine) byName(name string) (Choice, error) {
	kind, err := shell.Parse(name)
	if err != nil {
		if strings.ContainsAny(name, " \t\r\n\"'") {
			return Choice{}, err
		}
		return Choice{}, &UnsupportedError{Reason: err.Error(), Program: name}
	}
	switch kind {
	case shell.Cmd:
		if m.GOOS != "windows" {
			return Choice{}, fmt.Errorf("cmd exists only on Windows; use --shell bash, zsh or fish")
		}
		if p, ok := m.findSystem("cmd", `System32\cmd.exe`); ok {
			return Choice{kind, p}, nil
		}
	case shell.PowerShell:
		if name == "pwsh" || m.GOOS != "windows" {
			name = "pwsh"
			if p, ok := m.findPwsh(); ok {
				return Choice{kind, p}, nil
			}
		} else if p, ok := m.findWindowsPowerShell(); ok {
			return Choice{kind, p}, nil
		}
	default:
		name = string(kind)
		if p, ok := m.findPosix(name); ok {
			return Choice{kind, p}, nil
		}
		if m.GOOS == "windows" {
			return Choice{}, fmt.Errorf("%s not found on PATH (the WSL launcher does not count: it would not pass the profile on); add its folder to PATH, or run envmgr from inside %s", name, name)
		}
	}
	return Choice{}, fmt.Errorf("%s not found on PATH", name)
}

// unixDefault is $SHELL when envmgr can start it; unset means bash.
func (m Machine) unixDefault() (Choice, error) {
	value, _ := m.system().LookupEnv(m.Env, "SHELL")
	if strings.TrimSpace(value) == "" {
		return m.byName("bash")
	}
	kind, ok := m.kindOf(value)
	if !ok || (kind != shell.Bash && kind != shell.Zsh && kind != shell.Fish) {
		reason := fmt.Sprintf("your shell (SHELL=%q) is not bash, zsh or fish; choose one with --shell", value)
		if ok { // pwsh: --shell starts it
			return Choice{}, errors.New(reason)
		}
		return Choice{}, &UnsupportedError{Reason: reason, Program: value[strings.LastIndex(value, "/")+1:]}
	}
	if !m.system().IsAbs(value) {
		return m.byName(string(kind))
	}
	if !m.system().IsExecutable(value) {
		return Choice{}, fmt.Errorf("your shell (SHELL=%q) cannot be started; choose one with --shell", value)
	}
	return Choice{kind, value}, nil
}

// windowsDefault is the shell envmgr was started from, else pwsh, else Windows
// PowerShell.
func (m Machine) windowsDefault() (Choice, error) {
	if c, ok := m.parentChoice(); ok {
		return c, nil
	}
	if p, ok := m.findPwsh(); ok {
		return Choice{shell.PowerShell, p}, nil
	}
	if p, ok := m.findWindowsPowerShell(); ok {
		return Choice{shell.PowerShell, p}, nil
	}
	return Choice{}, fmt.Errorf("no PowerShell found; choose a shell with --shell")
}

func (m Machine) parentChoice() (Choice, bool) {
	if m.Parent == nil {
		return Choice{}, false
	}
	path := m.Parent()
	kind, ok := m.kindOf(path)
	if !ok || !m.system().IsAbs(path) {
		return Choice{}, false
	}
	switch kind {
	case shell.Bash, shell.Zsh, shell.Fish:
		if m.wslLauncherDir(path[:strings.LastIndexAny(path, `\/`)]) {
			return Choice{}, false
		}
	case shell.PowerShell:
		// A pwsh from the Microsoft Store is started through its alias, not
		// from its protected package folder.
		if inWindowsApps(path) {
			if alias, ok := m.pwshAlias(); ok {
				path = alias
			}
		}
	}
	return Choice{kind, path}, true
}

// kindOf reads the shell from a program's file name.
func (m Machine) kindOf(path string) (shell.Kind, bool) {
	base := path[strings.LastIndex(path, "/")+1:]
	if m.GOOS == "windows" {
		base = strings.ToLower(path[strings.LastIndexAny(path, `\/`)+1:])
		base = strings.TrimSuffix(base, ".exe")
	}
	switch base {
	case "bash":
		return shell.Bash, true
	case "zsh":
		return shell.Zsh, true
	case "fish":
		return shell.Fish, true
	case "pwsh", "powershell":
		return shell.PowerShell, true
	case "cmd":
		return shell.Cmd, true
	}
	return "", false
}

func (m Machine) system() execpath.System {
	return execpath.System{GOOS: m.GOOS, Stat: m.Stat}
}

// findPosix looks for bash, zsh or fish. On Windows the folders that hold the
// WSL launcher are skipped: WSL does not inherit the environment.
func (m Machine) findPosix(name string) (string, bool) {
	s := m.system()
	if m.GOOS == "windows" {
		s.SkipDir = m.wslLauncherDir
	}
	return s.Find(m.Env, name)
}

// wslLauncherDir reports whether dir is inside the Windows folder or a
// WindowsApps one, where "bash" is the WSL launcher.
func (m Machine) wslLauncherDir(dir string) bool {
	d := foldPath(dir)
	root, _ := m.system().LookupEnv(m.Env, "SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return strings.HasPrefix(d, foldPath(root)) || inWindowsApps(d)
}

func inWindowsApps(path string) bool { return strings.Contains(foldPath(path), `\windowsapps\`) }

// foldPath makes Windows paths comparable; the result ends with a backslash.
func foldPath(p string) string {
	return strings.TrimRight(strings.ToLower(strings.ReplaceAll(p, "/", `\`)), `\`) + `\`
}

// findPwsh also accepts the Microsoft Store's alias, which is no regular file.
func (m Machine) findPwsh() (string, bool) {
	if p, ok := m.system().Find(m.Env, "pwsh"); ok {
		return p, true
	}
	return m.pwshAlias()
}

func (m Machine) pwshAlias() (string, bool) {
	local, _ := m.system().LookupEnv(m.Env, "LOCALAPPDATA")
	if m.GOOS != "windows" || !m.system().IsAbs(local) {
		return "", false
	}
	p := m.system().Join(local, `Microsoft\WindowsApps\pwsh.exe`)
	info, err := m.Stat(p)
	if err != nil || info.IsDir() {
		return "", false
	}
	return p, true
}

func (m Machine) findWindowsPowerShell() (string, bool) {
	return m.findSystem("powershell", `System32\WindowsPowerShell\v1.0\powershell.exe`)
}

// findSystem looks a Windows program up in PATH, then at its fixed place.
func (m Machine) findSystem(name, rel string) (string, bool) {
	if p, ok := m.system().Find(m.Env, name); ok {
		return p, true
	}
	root, _ := m.system().LookupEnv(m.Env, "SystemRoot")
	if !m.system().IsAbs(root) {
		return "", false
	}
	p := m.system().Join(root, rel)
	return p, m.system().IsExecutable(p)
}
