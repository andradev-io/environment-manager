package subshell

import (
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/shell"
)

type fakeFile struct{ mode fs.FileMode }

func (f fakeFile) Name() string       { return "f" }
func (f fakeFile) Size() int64        { return 0 }
func (f fakeFile) Mode() fs.FileMode  { return f.mode }
func (f fakeFile) ModTime() time.Time { return time.Time{} }
func (f fakeFile) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFile) Sys() any           { return nil }

// machine simulates one whose only files are files; a path that starts with
// "alias:" is a Store alias (irregular file). Windows paths ignore case.
func machine(goos, parent string, env []string, files ...string) Machine {
	modes := map[string]fs.FileMode{}
	fold := func(p string) string {
		if goos == "windows" {
			return strings.ToLower(p)
		}
		return p
	}
	for _, f := range files {
		if name, ok := strings.CutPrefix(f, "alias:"); ok {
			modes[fold(name)] = fs.ModeIrregular
		} else {
			modes[fold(f)] = 0o755
		}
	}
	return Machine{
		GOOS: goos, Env: env,
		Parent: func() string { return parent },
		Stat: func(p string) (fs.FileInfo, error) {
			mode, ok := modes[fold(p)]
			if !ok {
				return nil, fs.ErrNotExist
			}
			return fakeFile{mode}, nil
		},
	}
}

const (
	sysBash  = `C:\Windows\System32\bash.exe`
	sysPS    = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	sysCmd   = `C:\Windows\System32\cmd.exe`
	ps7      = `C:\Program Files\PowerShell\7\pwsh.exe`
	gitBash  = `C:\Program Files\Git\usr\bin\bash.exe`
	appsBash = `C:\Users\me\AppData\Local\Microsoft\WindowsApps\bash.exe`
	appsPwsh = `C:\Users\me\AppData\Local\Microsoft\WindowsApps\pwsh.exe`
	pkgPwsh  = `C:\Program Files\WindowsApps\Microsoft.PowerShell_7\pwsh.exe`
)

func TestChooseWindows(t *testing.T) {
	path := `Path=C:\Windows\System32;C:\Windows\System32\WindowsPowerShell\v1.0;C:\Users\me\AppData\Local\Microsoft\WindowsApps;C:\Program Files\PowerShell\7;C:\Program Files\Git\usr\bin`
	env := []string{path, `SystemRoot=C:\Windows`, `LOCALAPPDATA=C:\Users\me\AppData\Local`, `SHELL=/usr/bin/bash`}
	noPath := []string{`Path=C:\none`, `SystemRoot=C:\Windows`, `LOCALAPPDATA=C:\Users\me\AppData\Local`}
	base := []string{sysBash, sysPS, sysCmd}
	for _, c := range []struct {
		name, flag, parent string
		env, files         []string
		kind               shell.Kind
		want               string // "" = error
	}{
		{"parent pwsh", "", `D:\Tools\PWSH.EXE`, env, base, shell.PowerShell, `D:\Tools\PWSH.EXE`},
		{"parent windows powershell", "", sysPS, env, append(base, ps7), shell.PowerShell, sysPS},
		{"parent cmd", "", sysCmd, env, append(base, ps7), shell.Cmd, sysCmd},
		{"parent git bash", "", gitBash, env, append(base, ps7), shell.Bash, gitBash},
		{"parent is the wsl launcher", "", sysBash, env, append(base, ps7), shell.PowerShell, ps7},
		{"parent bash alias", "", appsBash, env, append(base, ps7), shell.PowerShell, ps7},
		{"parent store pwsh", "", pkgPwsh, env, append(base, "alias:"+appsPwsh), shell.PowerShell, appsPwsh},
		{"unknown parent, pwsh", "", `C:\x\explorer.exe`, env, append(base, ps7), shell.PowerShell, ps7},
		{"no parent, no pwsh", "", "", env, base, shell.PowerShell, sysPS},
		{"nothing on PATH", "", "", noPath, base, shell.PowerShell, sysPS},
		{"no powershell at all", "", "", noPath, nil, "", ""},
		{"by name bash", "bash", sysPS, env, append(base, "alias:"+appsBash, gitBash), shell.Bash, gitBash},
		{"by name bash, only wsl", "bash", sysPS, env, append(base, appsBash), "", ""},
		{"by name zsh missing", "zsh", sysPS, env, base, "", ""},
		{"by name pwsh", "PWSH", sysPS, env, append(base, ps7), shell.PowerShell, ps7},
		{"by name pwsh, store alias", "pwsh", sysPS, env, append(base, "alias:"+appsPwsh), shell.PowerShell, appsPwsh},
		{"by name pwsh missing", "pwsh", sysPS, env, base, "", ""},
		{"by name powershell", "powershell", ps7, env, append(base, ps7), shell.PowerShell, sysPS},
		{"by name cmd", "cmd", ps7, noPath, base, shell.Cmd, sysCmd},
		{"unknown name", "tcsh", ps7, env, base, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := machine("windows", c.parent, c.env, c.files...).Choose(c.flag)
			if (err != nil) != (c.want == "") {
				t.Fatalf("got %+v, %v", got, err)
			}
			if got.Kind != c.kind || !strings.EqualFold(got.Path, c.want) {
				t.Fatalf("got %+v, want %s %s", got, c.kind, c.want)
			}
		})
	}
}

func TestChooseUnix(t *testing.T) {
	files := []string{"/bin/bash", "/usr/bin/zsh", "/opt/fish", "/usr/bin/pwsh", "/bin/dash", "/bin/cmd"}
	for _, c := range []struct {
		name, flag, shellEnv string
		kind                 shell.Kind
		want                 string
		errHas               string
	}{
		{"SHELL zsh", "", "/usr/bin/zsh", shell.Zsh, "/usr/bin/zsh", ""},
		{"SHELL fish outside PATH", "", "/opt/fish", shell.Fish, "/opt/fish", ""},
		{"SHELL unset", "", "", shell.Bash, "/bin/bash", ""},
		{"SHELL a name", "", "zsh", shell.Zsh, "/usr/bin/zsh", ""},
		{"SHELL another shell", "", "/bin/dash", "", "", "--shell"},
		{"SHELL pwsh", "", "/usr/bin/pwsh", "", "", "--shell"},
		{"SHELL missing", "", "/gone/zsh", "", "", "--shell"},
		{"by name", "bash", "/usr/bin/zsh", shell.Bash, "/bin/bash", ""},
		{"by name fish missing", "fish", "/bin/bash", "", "", "fish not found"},
		{"by name powershell", "powershell", "/bin/bash", shell.PowerShell, "/usr/bin/pwsh", ""},
		{"by name cmd", "cmd", "/bin/bash", "", "", "only on Windows"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := []string{"PATH=/usr/bin:/bin"}
			if c.shellEnv != "" {
				env = append(env, "SHELL="+c.shellEnv)
			}
			got, err := machine("linux", "/usr/bin/fish", env, files...).Choose(c.flag)
			if c.errHas != "" {
				if err == nil || !strings.Contains(err.Error(), c.errHas) {
					t.Fatalf("got %+v, %v", got, err)
				}
				return
			}
			if err != nil || got != (Choice{c.kind, c.want}) {
				t.Fatalf("got %+v, %v; want %s %s", got, err, c.kind, c.want)
			}
		})
	}
}
