//go:build windows

package admin

import (
	"errors"

	"golang.org/x/sys/windows"
)

// linkNotSupported reports whether os.Link failed because the volume has no
// hard links (some network or FAT volumes): the only case in which
// CreateCreds falls back to a rename under the lock.
func linkNotSupported(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

// renameRetryable reports whether a rename over admin-creds.json failed
// because another process (an antivirus, an indexer, a hub reading the file)
// holds it open for a moment.
func renameRetryable(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// sharingViolation reports whether a read failed because the file is being
// replaced by a rename at that instant.
func sharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// syncDir does nothing on Windows: a directory cannot be opened for fsync.
func syncDir(string) {}
