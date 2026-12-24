//go:build unix

package dotfiles

import (
	"os"
	"syscall"
)

// openNoBlock opens p for reading without blocking: a named pipe swapped in
// after the look-up opens at once (and is then refused by type) instead of
// waiting for a writer. O_NONBLOCK has no effect on reading a regular file.
func openNoBlock(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
