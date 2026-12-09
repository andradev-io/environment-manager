package parent

import (
	"os"
	"syscall"
)

// stopSignals stop `parent serve` cleanly (stopOnSignals in serve.go): Ctrl+C
// and Ctrl+Break (os.Interrupt), and SIGTERM, which Go reports for a closed
// console window, a logoff or a shutdown (CTRL_CLOSE_EVENT,
// CTRL_LOGOFF_EVENT, CTRL_SHUTDOWN_EVENT) to a program that asks for it.
// Windows still ends the process a few seconds after those, so the stop may
// be cut short. `schtasks /End` ends the process without any signal.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
