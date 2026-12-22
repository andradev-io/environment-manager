//go:build unix

package admin

import (
	"errors"
	"os"
	"syscall"
)

// linkNotSupported reports whether os.Link failed because the file system
// has no hard links (EPERM, ENOTSUP/EOPNOTSUPP, EXDEV): the only case in
// which CreateCreds falls back to a rename under the lock.
func linkNotSupported(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.EXDEV)
}

// renameRetryable is false off Windows: a rename replaces an open file.
func renameRetryable(error) bool { return false }

// sharingViolation is false off Windows.
func sharingViolation(error) bool { return false }

// syncDir flushes the directory entry of a new or renamed file, best effort.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
