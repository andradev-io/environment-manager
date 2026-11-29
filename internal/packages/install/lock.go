package install

import (
	"errors"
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
//
// Every failure is a refusal before anything ran (exit 2, phase 5 plan
// section 2: "the lock"): busy matches ErrLocked and names the file; a lock
// that cannot be made, opened or taken matches ErrRefused only, and wraps the
// OS error (its text made safe for a terminal).
func takeLock(home string) (*fileLock, error) {
	if home == "" {
		return nil, lockRefusal("there is no envmgr home to keep the install lock in", nil)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, lockRefusal("the envmgr home "+packages.Safe(home)+": "+packages.Safe(err.Error()), err)
	}
	p := filepath.Join(home, LockFile)
	before, err := os.Lstat(p)
	switch {
	case err == nil && !before.Mode().IsRegular():
		return nil, lockRefusal("the install lock "+packages.Safe(p)+" is a link or a special file; remove it", nil)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, lockRefusal("the install lock "+packages.Safe(p)+": "+packages.Safe(err.Error()), err)
	}
	f, err := openLockFile(p)
	if err != nil {
		return nil, lockRefusal("opening the install lock "+packages.Safe(p)+": "+packages.Safe(err.Error()), err)
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || (before != nil && !os.SameFile(before, after)) {
		f.Close()
		return nil, lockRefusal("the install lock "+packages.Safe(p)+" changed while it was opened", err)
	}
	busy, err := lockFile(f)
	if err != nil || busy {
		f.Close()
		if busy {
			return nil, refuse(ErrLocked, "%s (%s is held); try again when it has finished", ErrLocked.Error(), packages.Safe(p))
		}
		return nil, lockRefusal("taking the install lock "+packages.Safe(p)+": "+packages.Safe(err.Error()), err)
	}
	return &fileLock{f: f}, nil
}

// lockRefusal is a refusal (exit 2) about the lock file; msg is already safe
// for a terminal.
func lockRefusal(msg string, cause error) error {
	return &refusal{kind: ErrRefused, msg: msg, cause: cause}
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
