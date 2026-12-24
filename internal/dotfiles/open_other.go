//go:build !unix

package dotfiles

import "os"

// openNoBlock opens p for reading. On Windows named pipes and devices are
// device paths, which RealPath refuses before the file is looked up.
func openNoBlock(p string) (*os.File, error) {
	return os.Open(p)
}
