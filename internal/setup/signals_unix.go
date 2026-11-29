//go:build unix

package setup

import (
	"os"
	"syscall"
)

var runSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
