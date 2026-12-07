//go:build unix

package parent

import (
	"errors"
	"syscall"
)

// processAlive reports whether pid is a running process. A killed orphan is
// reaped by init soon after, so a stale pid reads as dead. EPERM means the
// process exists and we lack permission to signal it.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
