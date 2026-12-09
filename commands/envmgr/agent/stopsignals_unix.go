//go:build unix

package agent

import (
	"os"
	"syscall"
)

// stopSignals stop `agent run` cleanly (stopOnSignals in agent.go): Ctrl+C,
// and SIGTERM, which systemd and launchd send to stop the service (and kill
// sends by default). SIGHUP is left out on purpose: nohup starts the agent
// with SIGHUP ignored, and asking for it would undo that (os/signal), so
// closing the terminal would stop an agent meant to outlive it.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
