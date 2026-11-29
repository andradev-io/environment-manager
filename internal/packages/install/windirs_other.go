//go:build !windows

package install

// systemWinDirs: choco runs on Windows only; elsewhere (a Windows machine
// described by a test) there are no system folders to read.
func systemWinDirs() (winDirs, error) { return winDirs{}, errNoWinDirs }
