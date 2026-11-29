package install

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// systemWinDirs reads the folders chocoEnv needs from the system, never
// from an environment variable: the Windows folder from
// GetSystemWindowsDirectory (the kernel's own value), the program folders
// from HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion (64-bit view), which
// only administrators can change. A value that is not plain text (REG_SZ,
// no %variable%) is refused.
func systemWinDirs() (winDirs, error) {
	sr, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return winDirs{}, fmt.Errorf("%w: %v", errNoWinDirs, err)
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return winDirs{}, fmt.Errorf("%w: %v", errNoWinDirs, err)
	}
	defer k.Close()
	read := func(name string, optional bool) (string, error) {
		v, typ, err := k.GetStringValue(name)
		switch {
		case errors.Is(err, registry.ErrNotExist) && optional:
			return "", nil
		case err != nil:
			return "", fmt.Errorf("%w: %s: %v", errNoWinDirs, name, err)
		case typ != registry.SZ:
			return "", fmt.Errorf("%w: %s is not a plain string value", errNoWinDirs, name)
		}
		return v, nil
	}
	pf, err := read("ProgramFilesDir", false)
	if err != nil {
		return winDirs{}, err
	}
	x86, err := read("ProgramFilesDir (x86)", true)
	if err != nil {
		return winDirs{}, err
	}
	d := winDirs{SystemRoot: sr, ProgramFiles: pf, ProgramFilesX86: x86}
	return d, d.check()
}
