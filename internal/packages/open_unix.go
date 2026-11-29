//go:build unix

package packages

import (
	"os"
	"syscall"
)

// openNoBlock opens p for reading without blocking: a named pipe swapped in
// after the look-up opens at once (and is then refused by type).
func openNoBlock(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
