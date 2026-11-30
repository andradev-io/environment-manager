package platform

import (
	"context"
	"io/fs"
	"reflect"
	"runtime"
	"testing"

	"github.com/andradev-io/environment-manager/internal/shell"
)

const exe fs.FileMode = 0o755

func TestPrivilegeUnix(t *testing.T) {
	f := linuxWith(map[string]string{etcOSRelease: debian13})
	f.env = map[string]string{"SUDO_USER": "ana"}
	if p := detect(context.Background(), f.inputs()).Privilege; p != (Privilege{}) {
		t.Fatalf("non-root: %#v", p)
	}
	f.euid = 0
	if p := detect(context.Background(), f.inputs()).Privilege; p != (Privilege{Root: true, SudoUser: "ana"}) {
		t.Fatalf("root via sudo: %#v", p)
	}
	f.env = nil
	if p := detect(context.Background(), f.inputs()).Privilege; p != (Privilege{Root: true}) {
		t.Fatalf("root: %#v", p)
	}
}

func TestPrivilegeWindows(t *testing.T) {
	f := &fakeMachine{goos: "windows", goarch: "amd64", euid: 0, elevated: true,
		env: map[string]string{"SUDO_USER": "x"}}
	if p := detect(context.Background(), f.inputs()).Privilege; p != (Privilege{Elevated: true}) {
		t.Fatalf("elevated: %#v", p)
	}
	f.elevated = false
	if p := detect(context.Background(), f.inputs()).Privilege; p != (Privilege{}) {
		t.Fatalf("not elevated: %#v", p)
	}
}

func TestWindowsShells(t *testing.T) {
	f := &fakeMachine{goos: "windows", goarch: "arm64",
		env: map[string]string{
			"SystemRoot":   `C:\WINDOWS`,
			"ProgramFiles": `C:\Program Files`,
			"PATH":         `C:\WINDOWS\system32;"D:\Tools\Git\cmd";relative;C:\WINDOWS\System32\`,
		},
		modes: map[string]fs.FileMode{
			`C:\WINDOWS\System32\WindowsPowerShell\v1.0\powershell.exe`: 0o666,
			`C:\Program Files\PowerShell\7\pwsh.exe`:                    0o666,
			`C:\WINDOWS\system32\bash.exe`:                              0o666, // WSL launcher: never Git Bash
			`D:\Tools\Git\cmd\git.exe`:                                  0o666,
			`D:\Tools\Git\bin\bash.exe`:                                 0o666,
		}}
	m := detect(context.Background(), f.inputs())
	want := []Shell{
		{Kind: shell.PowerShell, Variant: "windows-powershell", Path: `C:\WINDOWS\System32\WindowsPowerShell\v1.0\powershell.exe`},
		{Kind: shell.PowerShell, Variant: "pwsh", Path: `C:\Program Files\PowerShell\7\pwsh.exe`},
		{Kind: shell.Bash, Variant: "git-bash", Path: `D:\Tools\Git\bin\bash.exe`},
	}
	if !reflect.DeepEqual(m.Shells, want) {
		t.Fatalf("Shells =\n%#v\nwant\n%#v", m.Shells, want)
	}
	if m.OS != "windows" || m.Arch != "arm64" || len(m.Warnings) != 0 {
		t.Fatalf("machine = %#v", m)
	}
}

func TestWindowsGitBashDefaultInstallAndNone(t *testing.T) {
	f := &fakeMachine{goos: "windows", goarch: "amd64",
		env:   map[string]string{"ProgramFiles": `C:\Program Files`},
		modes: map[string]fs.FileMode{`C:\Program Files\Git\bin\bash.exe`: 0o666}}
	m := detect(context.Background(), f.inputs())
	want := []Shell{{Kind: shell.Bash, Variant: "git-bash", Path: `C:\Program Files\Git\bin\bash.exe`}}
	if !reflect.DeepEqual(m.Shells, want) {
		t.Fatalf("Shells = %#v", m.Shells)
	}

	f.modes = nil
	if m := detect(context.Background(), f.inputs()); len(m.Shells) != 0 {
		t.Fatalf("empty machine has shells: %#v", m.Shells)
	}
}

func TestUnixShells(t *testing.T) {
	f := &fakeMachine{goos: "darwin", goarch: "arm64",
		env: map[string]string{"PATH": "/opt/homebrew/bin:relative:/usr/bin:/bin"},
		modes: map[string]fs.FileMode{
			"/opt/homebrew/bin/bash": exe,
			"/bin/bash":              exe,
			"/bin/zsh":               exe,
			"/usr/bin/fish":          0o644, // not executable
			"/usr/bin/pwsh":          exe | fs.ModeDir,
		}}
	m := detect(context.Background(), f.inputs())
	want := []Shell{
		{Kind: shell.Bash, Path: "/opt/homebrew/bin/bash"},
		{Kind: shell.Zsh, Path: "/bin/zsh"},
	}
	if !reflect.DeepEqual(m.Shells, want) {
		t.Fatalf("Shells = %#v", m.Shells)
	}
	if m.Distro.ID != "" || m.WSL {
		t.Fatalf("darwin got linux fields: %#v", m)
	}
}

func TestUnixShellsFallbackWithoutPath(t *testing.T) {
	f := linuxWith(map[string]string{etcOSRelease: alpine})
	f.modes = map[string]fs.FileMode{"/bin/bash": exe, "/usr/local/bin/pwsh": exe}
	want := []Shell{
		{Kind: shell.Bash, Path: "/bin/bash"},
		{Kind: shell.PowerShell, Variant: "pwsh", Path: "/usr/local/bin/pwsh"},
	}
	if got := detect(context.Background(), f.inputs()).Shells; !reflect.DeepEqual(got, want) {
		t.Fatalf("Shells = %#v", got)
	}
}

func TestWSLShellsSkipWindowsMounts(t *testing.T) {
	f := linuxWith(map[string]string{
		etcOSRelease:    ubuntu2604,
		kernelOSRelease: "5.15.167.4-microsoft-standard-WSL2",
	})
	f.env = map[string]string{"PATH": "/mnt/c/Program Files/PowerShell/7:/mnt/c/tools:/mnt/data/bin:/usr/bin"}
	f.modes = map[string]fs.FileMode{
		"/mnt/c/Program Files/PowerShell/7/pwsh": exe,
		"/mnt/c/tools/zsh":                       exe,
		"/mnt/data/bin/fish":                     exe, // not a drive letter mount
		"/usr/bin/bash":                          exe,
	}
	m := detect(context.Background(), f.inputs())
	want := []Shell{
		{Kind: shell.Bash, Path: "/usr/bin/bash"},
		{Kind: shell.Fish, Path: "/mnt/data/bin/fish"},
	}
	if !m.WSL || !reflect.DeepEqual(m.Shells, want) {
		t.Fatalf("WSL=%v Shells = %#v", m.WSL, m.Shells)
	}

	// The same PATH on plain Linux keeps the mounts.
	f.files[kernelOSRelease] = "6.12.0"
	if got := detect(context.Background(), f.inputs()).Shells; len(got) != 4 {
		t.Fatalf("plain linux Shells = %#v", got)
	}
}

func TestCancelledContextSkipsShells(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := linuxWith(map[string]string{etcOSRelease: debian13})
	f.modes = map[string]fs.FileMode{"/bin/bash": exe}
	m := detect(ctx, f.inputs())
	if len(m.Shells) != 0 || len(m.Warnings) != 1 {
		t.Fatalf("Shells=%v Warnings=%v", m.Shells, m.Warnings)
	}
	if m.Distro.ID != "debian" {
		t.Fatalf("distro still read: %#v", m.Distro)
	}
}

func TestUnreadableKernelReleaseWarns(t *testing.T) {
	f := linuxWith(map[string]string{etcOSRelease: debian13})
	f.fileErrs = map[string]error{kernelOSRelease: errDenied}
	m := detect(context.Background(), f.inputs())
	if m.WSL || len(m.Warnings) != 1 {
		t.Fatalf("WSL=%v Warnings=%v", m.WSL, m.Warnings)
	}
}

// TestDetectThisMachine runs the real detection: it must not fail or panic and
// must describe this binary.
func TestDetectThisMachine(t *testing.T) {
	m := Detect(context.Background())
	if m.OS != runtime.GOOS || m.Arch != runtime.GOARCH {
		t.Fatalf("OS/Arch = %s/%s", m.OS, m.Arch)
	}
	if runtime.GOOS == "linux" && m.Distro.ID == "" {
		t.Fatal("linux without a distro ID")
	}
	if runtime.GOOS != "linux" && (m.WSL || m.Distro.ID != "") {
		t.Fatalf("linux fields on %s: %#v", runtime.GOOS, m)
	}
	t.Logf("%+v", m)
}
