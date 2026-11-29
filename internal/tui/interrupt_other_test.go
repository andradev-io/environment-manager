//go:build !windows

package tui

import (
	"os"
	"time"
)

// interruptSelf ends the process with a signal.
func interruptSelf() {
	p, _ := os.FindProcess(os.Getpid())
	_ = p.Signal(os.Kill)
	time.Sleep(10 * time.Second)
}
