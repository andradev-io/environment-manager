//go:build unix

package proc

import (
	"os"
	"syscall"
)

// signaled reports the signal that ended the process, if one did.
func signaled(ps *os.ProcessState) (string, bool) {
	if ps == nil {
		return "", false
	}
	ws, ok := ps.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return "", false
	}
	return ws.Signal().String(), true
}
