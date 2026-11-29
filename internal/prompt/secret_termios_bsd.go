//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package prompt

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)

// hiddenLineLimit: the BSDs and macOS keep at most MAX_CANON (1024) bytes of
// a canonical-mode line, the newline included; a longer line is cut.
const hiddenLineLimit = 1023

// The BSD values of FIONREAD (_IOR('f', 127, int)) and FREAD.
const (
	ioctlFIONREAD = 0x4004667f
	flushRead     = 0x1
)

func queuedInput(fd int) (int, error) { return unix.IoctlGetInt(fd, ioctlFIONREAD) }

func flushInput(fd int) error { return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, flushRead) }
