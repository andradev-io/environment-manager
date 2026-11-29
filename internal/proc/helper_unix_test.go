//go:build unix

package proc

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// processAlive reports whether pid exists. A killed orphan is reaped by init
// soon after, so callers poll.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func processGroup() int { return syscall.Getpgrp() }

func hideWindow(*exec.Cmd) {}

func selfKill() { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL) }
