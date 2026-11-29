//go:build !unix

package installcmd

import "os"

// runSignals: Ctrl-C (and Ctrl-Break, which Go also reports as
// os.Interrupt on Windows).
var runSignals = []os.Signal{os.Interrupt}
