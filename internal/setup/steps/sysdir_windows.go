//go:build windows

package steps

import "golang.org/x/sys/windows"

// systemDirectory is System32, asked of Windows itself (not %SystemRoot%,
// which the user's environment could change).
func systemDirectory() string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	return d
}

// writableDir reports whether this process may create files in dir. Windows
// folder rights are not read here: "" means not checked.
func writableDir(dir string) (bool, string) { return true, "not checked on Windows" }
