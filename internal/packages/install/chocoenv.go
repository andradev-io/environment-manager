package install

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
)

// choco runs as administrator (its queries too), so it never gets the
// person's environment: every variable of the person's (HKCU\Environment,
// volatile variables, what a profile sets) is writable by any of their
// unelevated programs, and ChocolateyInstall, PATH, PSModulePath or TEMP
// would choose what code the administrator choco loads or runs. Its whole
// environment is chocoEnv: a fixed list, each value fixed or read from the
// system (never from an environment variable).

// WinDirs are the Windows folders chocoEnv is built from, read from the
// system: SystemRoot from GetSystemWindowsDirectory, the program folders
// from HKLM (only administrators can change them). Host.WinDirs replaces
// the reading in tests; the values are checked the same way either way.
type WinDirs struct {
	SystemRoot      string // C:\Windows
	ProgramFiles    string // C:\Program Files
	ProgramFilesX86 string // C:\Program Files (x86); "" on 32-bit Windows
}

// winDirs is the name the engine uses inside the package.
type winDirs = WinDirs

// chocoFixed are choco's own fixed folders (the only ones envmgr runs it
// from; CheckChoco judges them).
const (
	chocoProgramData = `C:\ProgramData`
	chocoInstall     = `C:\ProgramData\chocolatey`
)

// errNoWinDirs: the folders could not be read (or envmgr is not on Windows).
var errNoWinDirs = errors.New("the Windows system folders cannot be read")

func (d winDirs) check() error {
	if !plainDrivePath(d.SystemRoot) || !plainDrivePath(d.ProgramFiles) || d.ProgramFilesX86 != "" && !plainDrivePath(d.ProgramFilesX86) {
		return fmt.Errorf("%w: the system reports %s, %s, %s", errNoWinDirs,
			packages.Safe(d.SystemRoot), packages.Safe(d.ProgramFiles), packages.Safe(d.ProgramFilesX86))
	}
	return nil
}

// chocoEnv is the whole environment of a choco program (query, install or
// verification), temp being its own working folder (admin-only when the
// terminal is elevated):
//
//	ALLUSERSPROFILE, ProgramData  C:\ProgramData: choco's fixed home
//	ChocolateyInstall             C:\ProgramData\chocolatey: choco finds its lib,
//	                              config, extensions and helpers through it
//	SystemRoot, windir            the system's Windows folder: needed by the .NET
//	                              runtime, Windows' own DLLs and PowerShell
//	SystemDrive                   its drive: scripts build paths from it
//	ComSpec                       <SystemRoot>\System32\cmd.exe: installers and
//	                              package scripts that start cmd.exe
//	PATH                          System32, the Windows folder, Wbem, Windows
//	                              PowerShell and choco's bin: nothing the person
//	                              can write is found first
//	PATHEXT                       Windows' default list: command lookup in cmd.exe
//	                              and PowerShell
//	PSModulePath                  the system's two module folders only. This does
//	                              NOT keep the person's modules out: Windows
//	                              PowerShell 5.1 (which choco hosts) always puts
//	                              Documents\WindowsPowerShell\Modules in front of
//	                              PSModulePath, whatever the environment says, and
//	                              no variable stops it. Any program running as
//	                              the person can write there, so every plan with a
//	                              choco step warns about it (chocoModulesWarning)
//	ProgramFiles, ProgramW6432,   from HKLM: where package scripts install
//	ProgramFiles(x86)
//	OS                            Windows_NT: scripts test it
//	TEMP, TMP                     temp: downloads and extracted installers stay in a
//	                              folder only administrators may change
//
// Left out on purpose: USERPROFILE, APPDATA, LOCALAPPDATA, HOMEDRIVE,
// HOMEPATH, USERNAME and the rest (choco and .NET read user folders through
// the Windows API when they need them).
func chocoEnv(d winDirs, temp string) ([]string, error) {
	if err := d.check(); err != nil {
		return nil, err
	}
	if !plainDrivePath(temp) {
		return nil, fmt.Errorf("choco's working folder %s is not a plain drive path", packages.Safe(temp))
	}
	sr := strings.TrimRight(d.SystemRoot, `\`)
	pf := strings.TrimRight(d.ProgramFiles, `\`)
	path := strings.Join([]string{sr + `\System32`, sr, sr + `\System32\Wbem`, sr + `\System32\WindowsPowerShell\v1.0\`, chocoInstall + `\bin`}, ";")
	env := []string{
		"ALLUSERSPROFILE=" + chocoProgramData,
		"ChocolateyInstall=" + chocoInstall,
		"ComSpec=" + sr + `\System32\cmd.exe`,
		"OS=Windows_NT",
		"PATH=" + path,
		"PATHEXT=.COM;.EXE;.BAT;.CMD;.VBS;.VBE;.JS;.JSE;.WSF;.WSH;.MSC",
		"PSModulePath=" + pf + `\WindowsPowerShell\Modules;` + sr + `\System32\WindowsPowerShell\v1.0\Modules`,
		"ProgramData=" + chocoProgramData,
		"ProgramFiles=" + pf,
	}
	if d.ProgramFilesX86 != "" {
		env = append(env, "ProgramFiles(x86)="+strings.TrimRight(d.ProgramFilesX86, `\`), "ProgramW6432="+pf)
	}
	return append(env,
		"SystemDrive="+sr[:2],
		"SystemRoot="+sr,
		"TEMP="+temp,
		"TMP="+temp,
		"windir="+sr,
	), nil
}

// plainDrivePath: X:\..., clean text, no quote, wildcard, stream, forward
// slash or "..".
func plainDrivePath(p string) bool {
	return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '\\' && !strings.ContainsAny(p, `"/*?<>|%`) &&
		!strings.Contains(p[2:], ":") && !strings.Contains(p, `\..`) && packages.Safe(p) == p
}
