package prompt

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)

// hiddenLineLimit: Linux cuts a canonical-mode line at 4095 bytes (its 4096
// byte buffer keeps room for the newline), so a hidden answer this long may
// have been cut.
const hiddenLineLimit = 4095

func queuedInput(fd int) (int, error) { return unix.IoctlGetInt(fd, unix.TIOCINQ) }

func flushInput(fd int) error { return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) }
