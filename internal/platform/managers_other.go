//go:build !unix

package platform

import (
	"io/fs"
	"os"
)

// openProbed opens path for reading; the caller checks the type of the opened
// file (fi). Windows has no FIFOs in the file system (named pipes live under
// \\.\pipe\, a device path that detection never opens).
func openProbed(path string) (*os.File, fs.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}
