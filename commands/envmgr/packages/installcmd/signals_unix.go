//go:build unix

package installcmd

import (
	"os"
	"syscall"
)

// runSignals are the signals the install command owns: Ctrl-C, SIGTERM and
// SIGHUP (a closed terminal), as the setup wizard's runner. syscall is
// imported only for these two signal numbers.
var runSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
