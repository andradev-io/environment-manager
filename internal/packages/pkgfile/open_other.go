//go:build !unix

package pkgfile

import "os"

// openNoBlock opens p for reading. On Windows named pipes live under
// \\.\pipe\, a device path that checkPath refuses, and device names are
// refused by checkName, so opening a looked-up regular file does not block.
func openNoBlock(p string) (*os.File, error) {
	return os.Open(p)
}
