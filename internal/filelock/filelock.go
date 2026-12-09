// Package filelock takes an exclusive operating system lock on a file
// without waiting: flock on Unix-like systems, LockFileEx on Windows. The lock
// belongs to the open file, so it is released when the process ends, however
// it ends; the file itself stays and is never removed (removing it would let
// two processes lock two different files). It is a leaf package: the
// dotfiles lock (dotfiles.Store.Lock) and the agent's binding lock
// (<agent dir>/parent.lock) both use it.
package filelock

import (
	"errors"
	"os"
	"time"
)

// ErrBusy is returned by TryLock (unwrapped) and TryLockFor when another open
// file holds the lock: another process, or another TryLock in this process
// that was not unlocked yet (the lock is not reentrant).
var ErrBusy = errors.New("filelock: the lock is held by another process")

// Error ops: what failed.
const (
	OpOpen = "open" // opening or creating the lock file
	OpLock = "lock" // asking the operating system for the lock
)

// Error is a failure to open or lock the lock file; a busy lock is ErrBusy
// instead. Err is the cause as the operating system gave it: for OpOpen the
// *fs.PathError of os.OpenFile, for OpLock the system call's error.
type Error struct {
	Op   string
	Path string
	Err  error
}

func (e *Error) Error() string {
	if e.Op == OpOpen {
		return "filelock: " + e.Err.Error() // the path error names the file
	}
	return "filelock: locking " + e.Path + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// TryLock opens (creating it, mode 0600) the file at path and takes an
// exclusive lock on it without waiting. It returns ErrBusy when another open
// file holds the lock, and an *Error when the file cannot be opened or
// locked. The folder must exist. unlock releases the lock and closes the
// file; calling it again does nothing. The file is never removed.
func TryLock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, &Error{Op: OpOpen, Path: path, Err: err}
	}
	busy, err := lockFile(f)
	if err != nil || busy {
		f.Close()
		if busy {
			return nil, ErrBusy
		}
		return nil, &Error{Op: OpLock, Path: path, Err: err}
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

// retryEvery is how often TryLockFor asks again while the lock is busy.
const retryEvery = 50 * time.Millisecond

// TryLockFor is TryLock asked again while the lock is busy, for at most wait
// in all. It returns ErrBusy when the lock is still held after wait; any other
// error returns at once. A wait of zero or less tries once.
func TryLockFor(path string, wait time.Duration) (unlock func(), err error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, err = TryLock(path)
		if !errors.Is(err, ErrBusy) {
			return unlock, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, err
		}
		time.Sleep(min(retryEvery, left))
	}
}
