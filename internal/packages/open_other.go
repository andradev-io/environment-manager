//go:build !unix

package packages

import "os"

// openNoBlock opens p for reading. The caller checked that p is a regular
// file; on Windows named pipes live under \.\pipe\, never a regular file.
func openNoBlock(p string) (*os.File, error) {
	return os.Open(p)
}
