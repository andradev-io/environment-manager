//go:build unix

package dotfiles

import (
	"errors"
	"syscall"
)

// processAlive reports whether pid exists. A killed orphan is reaped by its
// new parent a moment later, so callers poll (goneWithin).
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
