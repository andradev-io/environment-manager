//go:build unix

package steps

import (
	"os"

	"golang.org/x/sys/unix"
)

func systemDirectory() string { return "" }

// openNoBlock opens p for reading without waiting: a FIFO opens at once (and
// is then refused by its mode) instead of blocking until a writer comes.
func openNoBlock(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK, 0)
}

// writableDir reports whether this process may create files in dir, by
// permission check (access(2)); nothing is written.
func writableDir(dir string) (bool, string) {
	if err := unix.Access(dir, unix.W_OK); err != nil {
		return false, err.Error()
	}
	return true, ""
}
