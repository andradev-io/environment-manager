//go:build unix

package admin

import "syscall"

// errLinkUnsupported is what os.Link answers on a file system without hard
// links.
var errLinkUnsupported error = syscall.ENOTSUP
