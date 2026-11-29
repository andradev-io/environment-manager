package configsrc

import (
	"errors"
	"syscall"
)

// wsaeconnrefused is Winsock's "connection refused" (WSAECONNREFUSED), which
// is not syscall.ECONNREFUSED on Windows.
const wsaeconnrefused = syscall.Errno(10061)

func connectionRefused(err error) bool {
	return errors.Is(err, wsaeconnrefused) || errors.Is(err, syscall.ECONNREFUSED)
}
