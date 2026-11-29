//go:build unix

package secrets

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

func testProcessGroup() int { return syscall.Getpgrp() }
