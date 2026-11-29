//go:build !unix

package resolve

import "os"

// cancelSignals stop a secrets read: Ctrl-C and Ctrl-Break.
var cancelSignals = []os.Signal{os.Interrupt}
