//go:build !unix

package setup

import "os"

// Windows delivers Ctrl-C and Ctrl-Break as os.Interrupt. Closing the console
// window cannot be outwaited, so only Interrupt is owned (other systems too).
var runSignals = []os.Signal{os.Interrupt}
