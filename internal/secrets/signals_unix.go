//go:build unix

package secrets

import (
	"os"
	"syscall"
)

// cancelSignals stop a secrets read: Ctrl-C, SIGTERM, and SIGHUP (the
// terminal was closed).
var cancelSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
