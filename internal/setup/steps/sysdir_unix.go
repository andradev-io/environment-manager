//go:build unix

package steps

import "golang.org/x/sys/unix"

func systemDirectory() string { return "" }

// writableDir reports whether this process may create files in dir, by
// permission check (access(2)); nothing is written.
func writableDir(dir string) (bool, string) {
	if err := unix.Access(dir, unix.W_OK); err != nil {
		return false, err.Error()
	}
	return true, ""
}
