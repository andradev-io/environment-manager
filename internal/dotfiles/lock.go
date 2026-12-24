package dotfiles

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/filelock"
)

// ErrLocked is returned by Store.Lock when another process holds the dotfiles
// lock (another `envmgr dotfiles link`/`unlink`, or the setup wizard linking).
var ErrLocked = errors.New("another envmgr is changing the dotfiles record right now; try again when it has finished")

// LockFile is the name of the dotfiles lock inside ENVMGR_HOME.
const LockFile = "dotfiles.lock"

// Lock takes the dotfiles lock, <Dir>/dotfiles.lock, without waiting: it
// returns ErrLocked (wrapped, with the path) when another process holds it.
// The lock is an operating system lock on the open file (flock on Unix-like
// systems, LockFileEx on Windows; internal/filelock), so it is released when
// the process ends, however it ends; the file itself stays and is never
// removed (removing it would let two processes lock two different files). The
// lock is not reentrant: a second Lock in the same process, before unlock,
// fails too.
func (s Store) Lock() (unlock func(), err error) {
	if s.Dir == "" {
		return nil, errors.New("dotfiles: no envmgr home folder to keep the lock in")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(s.Dir, LockFile)
	unlock, err = filelock.TryLock(p)
	if err == nil {
		return unlock, nil
	}
	var fe *filelock.Error
	switch {
	case errors.Is(err, filelock.ErrBusy):
		return nil, fmt.Errorf("%w (%s)", ErrLocked, p)
	case errors.As(err, &fe) && fe.Op == filelock.OpOpen:
		return nil, fmt.Errorf("opening the dotfiles lock: %w", fe.Err)
	case errors.As(err, &fe):
		return nil, fmt.Errorf("taking the dotfiles lock %s: %w", p, fe.Err)
	}
	return nil, err
}
