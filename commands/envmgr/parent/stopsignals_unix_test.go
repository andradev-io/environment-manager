//go:build unix

package parent

import (
	"os"
	"slices"
	"syscall"
	"testing"
)

// parent serve stops cleanly on Ctrl+C and on the SIGTERM a service stop
// sends (systemd, launchd, kill). It must not ask for SIGHUP: that would undo
// the SIGHUP nohup ignores, and closing the terminal would stop the hub.
func TestStopSignalsUnix(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !slices.Contains(stopSignals, sig) {
			t.Errorf("stopSignals %v leave out %v", stopSignals, sig)
		}
	}
	if slices.Contains(stopSignals, os.Signal(syscall.SIGHUP)) {
		t.Errorf("stopSignals %v ask for SIGHUP, which nohup ignores", stopSignals)
	}
}
