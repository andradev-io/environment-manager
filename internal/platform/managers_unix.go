//go:build unix

package platform

import (
	"io/fs"
	"os"
	"syscall"
)

// openProbed opens path for reading without blocking: O_NONBLOCK makes the
// open of a FIFO with no writer return at once (a blocking open would wait
// forever), and O_NOCTTY keeps a terminal device from becoming the
// controlling terminal. The caller checks the type of the opened file (fi),
// so there is no window between a check and the open.
func openProbed(path string) (*os.File, fs.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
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
