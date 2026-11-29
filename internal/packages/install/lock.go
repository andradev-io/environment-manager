package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/packages"
)

// LockFile is the install lock inside the envmgr home.
const LockFile = "packages.lock"

// fileLock is a held packages.lock.
type fileLock struct {
	f *os.File
}

// takeLock takes <home>/packages.lock without waiting. It is an operating
// system lock on the open file (flock on Unix, LockFileEx on Windows), so it
// is released when the process ends, however it ends; the file stays. A
// lock file that is a link or not a regular file is refused (never
// followed), so taking the lock never creates or opens someone else's file.
// Busy: an error matching ErrLocked (and ErrRefused) that names the file.
func takeLock(home string) (*fileLock, error) {
	if home == "" {
		return nil, errors.New("there is no envmgr home to keep the install lock in")
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, safeErr("the envmgr home "+packages.Safe(home), err)
	}
	p := filepath.Join(home, LockFile)
	before, err := os.Lstat(p)
	switch {
	case err == nil && !before.Mode().IsRegular():
		return nil, fmt.Errorf("the install lock %s is a link or a special file; remove it", packages.Safe(p))
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, safeErr("the install lock "+packages.Safe(p), err)
	}
	f, err := openLockFile(p)
	if err != nil {
		return nil, safeErr("opening the install lock "+packages.Safe(p), err)
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || (before != nil && !os.SameFile(before, after)) {
		f.Close()
		return nil, fmt.Errorf("the install lock %s changed while it was opened", packages.Safe(p))
	}
	busy, err := lockFile(f)
	if err != nil || busy {
		f.Close()
		if busy {
			return nil, refuse(ErrLocked, "%s (%s is held); try again when it has finished", ErrLocked.Error(), packages.Safe(p))
		}
		return nil, safeErr("taking the install lock "+packages.Safe(p), err)
	}
	return &fileLock{f: f}, nil
}

// safeError is an OS error with a text safe for a terminal (the OS repeats
// the raw path); errors.Is still finds the cause.
type safeError struct {
	msg   string
	cause error
}

func (e *safeError) Error() string { return e.msg }
func (e *safeError) Unwrap() error { return e.cause }

func safeErr(what string, err error) error {
	return &safeError{msg: what + ": " + packages.Safe(err.Error()), cause: err}
}

// release drops the lock; safe to call more than once and on nil.
func (l *fileLock) release() {
	if l == nil || l.f == nil {
		return
	}
	unlockFile(l.f)
	_ = l.f.Close()
	l.f = nil
}
