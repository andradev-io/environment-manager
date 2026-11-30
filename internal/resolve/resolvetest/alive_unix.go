//go:build unix

package resolvetest

import (
	"errors"
	"syscall"
)

// Alive reports whether pid exists. A killed orphan is reaped by init soon
// after, so callers poll (WaitGone).
func Alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
