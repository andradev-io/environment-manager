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
//
// Not yet right for a Windows service: a service also receives
// CTRL_LOGOFF_EVENT when any user logs off, which Go reports as SIGTERM, so a
// hub or agent run as a real service would stop at every logoff. Today
// `--mode service` cannot run (envmgr does not answer the service manager);
// the change that makes it run must leave SIGTERM out of this list for the
// service (the service manager stop request takes its place).
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
