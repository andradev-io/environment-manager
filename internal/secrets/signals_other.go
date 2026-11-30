//go:build !unix

package secrets

import "os"

// cancelSignals stop a secrets read: Ctrl-C and Ctrl-Break.
var cancelSignals = []os.Signal{os.Interrupt}
