package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrNotWritable marks a profile file that envmgr will not write in place
// (*TargetError); match it with errors.Is.
var ErrNotWritable = errors.New("profile file cannot be written")

// TargetError says why a profile file is not written.
type TargetError struct {
	Reason string
}

func (e *TargetError) Error() string { return e.Reason }

func (e *TargetError) Unwrap() error { return ErrNotWritable }

// CheckTarget reports why the profile file at path must not be written, or
// nil (a missing file is fine: it is created). Refused: a symlink whose target
// does not exist (writing would replace the link with a regular file), a file
// that is not a regular file, and a read-only file (the write replaces the
// file, which the folder's permissions allow on Linux and macOS, so the file's
// own mode is checked).
func CheckTarget(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		dest, _ := os.Readlink(path)
		real, err := filepath.EvalSymlinks(path)
		if errors.Is(err, os.ErrNotExist) {
			return &TargetError{Reason: fmt.Sprintf("it is a symlink to %s, which does not exist", dest)}
		}
		if err != nil {
			return &TargetError{Reason: fmt.Sprintf("it is a symlink to %s that cannot be followed: %v", dest, err)}
		}
		if fi, err = os.Stat(real); err != nil {
			return err
		}
		path = real
	}
	if !fi.Mode().IsRegular() {
		return &TargetError{Reason: "it is not a regular file"}
	}
	if fi.Mode().Perm()&0o200 == 0 {
		return &TargetError{Reason: "it is read-only"}
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return &TargetError{Reason: fmt.Sprintf("it cannot be opened for writing: %v", err)}
	}
	return f.Close()
}

// CheckWrite returns c refused (After = Before, see Change.Refused) when c
// would write a file that CheckTarget refuses; otherwise c unchanged.
func CheckWrite(c Change) Change {
	if c.Refused != nil || !c.Changed {
		return c
	}
	if err := CheckTarget(c.Path); err != nil {
		return refuse(c.Path, c.Before, c.Exists, err)
	}
	return c
}
