package parent

import (
	"os"
	"slices"
	"syscall"
	"testing"
)

// On Windows parent serve stops cleanly on Ctrl+C and Ctrl+Break
// (os.Interrupt) and on SIGTERM, which Go reports for a closed console
// window, a logoff or a shutdown.
func TestStopSignalsWindows(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !slices.Contains(stopSignals, sig) {
			t.Errorf("stopSignals %v leave out %v", stopSignals, sig)
		}
	}
}
