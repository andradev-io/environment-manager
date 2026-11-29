//go:build unix

package tui

import (
	"errors"
	"syscall"
)

// processAlive reports whether pid exists. A killed orphan is reaped by init
// soon after, so callers poll.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
