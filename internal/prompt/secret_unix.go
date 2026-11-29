//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package prompt

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// secretSignals end a hidden read (Ctrl-C, kill, the terminal closing).
var secretSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

func canHide(f *os.File) error {
	var err error
	if cerr := control(f, func(fd int) { _, err = unix.IoctlGetTermios(fd, ioctlGetTermios) }); cerr != nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: the input is not a terminal", ErrCannotHide)
	}
	return nil
}

// hideInput turns echo off and leaves everything else as it is, except what
// a line read needs: canonical mode (line editing), signals from Ctrl-C and
// CR to NL. The returned function puts the saved settings back.
func hideInput(f *os.File) (func() error, error) {
	var (
		old *unix.Termios
		err error
	)
	cerr := control(f, func(fd int) {
		old, err = unix.IoctlGetTermios(fd, ioctlGetTermios)
		if err != nil {
			return
		}
		st := *old
		st.Lflag &^= unix.ECHO
		st.Lflag |= unix.ICANON | unix.ISIG
		st.Iflag |= unix.ICRNL
		err = unix.IoctlSetTermios(fd, ioctlSetTermios, &st)
	})
	if cerr != nil {
		return nil, cerr
	}
	if err != nil {
		return nil, err
	}
	saved := *old
	return func() error {
		var err error
		if cerr := control(f, func(fd int) { err = unix.IoctlSetTermios(fd, ioctlSetTermios, &saved) }); cerr != nil {
			return cerr
		}
		return err
	}, nil
}

// discardInput throws away the tty's queued input (typed or pasted before
// the hidden prompt) and returns how many bytes of complete lines were
// queued (a partial line is thrown away too but may not be counted). Not a
// terminal: nothing is touched.
func discardInput(f *os.File) (int, error) {
	var (
		n   int
		err error
	)
	cerr := control(f, func(fd int) {
		if _, terr := unix.IoctlGetTermios(fd, ioctlGetTermios); terr != nil {
			return
		}
		n, _ = queuedInput(fd)
		err = flushInput(fd)
	})
	if cerr != nil {
		return 0, cerr
	}
	return n, err
}

// control runs fn on f's descriptor without putting the file in blocking
// mode (f.Fd would).
func control(f *os.File, fn func(fd int)) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	return rc.Control(func(fd uintptr) { fn(int(fd)) })
}
