package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrLocked is returned (wrapped, with the path) by Lock when another setup
// run holds the setup lock.
var ErrLocked = errors.New("another envmgr setup is running")

// LockFile is the name of the setup lock inside ENVMGR_HOME.
const LockFile = "setup.lock"

// Lock takes the setup lock, <dir>/setup.lock, without waiting. It is an
// operating system lock on the open file (flock on Unix-like systems,
// LockFileEx on Windows), so it is released when the process ends, however
// it ends; the file stays and is never removed. Not reentrant. The runner
// takes it for every run that can write (never for --plan). It is separate
// from the dotfiles lock (dotfiles.Store.Lock), which Service.Link takes too.
func Lock(dir string) (unlock func(), err error) {
	if dir == "" {
		return nil, errors.New("no envmgr home folder to keep the setup lock in")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, LockFile)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the setup lock: %w", err)
	}
	busy, err := lockFile(f)
	if err != nil || busy {
		f.Close()
		if busy {
			return nil, fmt.Errorf("%w (%s holds its lock); try again when it has finished", ErrLocked, p)
		}
		return nil, fmt.Errorf("taking the setup lock %s: %w", p, err)
	}
	done := false
	return func() {
		if done {
			return
		}
		done = true
		unlockFile(f)
		f.Close()
	}, nil
}
