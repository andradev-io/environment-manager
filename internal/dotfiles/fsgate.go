package dotfiles

import (
	"os"
	"path/filepath"
)

// fsGate, when set (tests only), is asked before the checks of this package
// read the file system for a path; an error it returns is returned instead of
// making the call. Tests use it to prove that a path is refused before
// anything touches it (a network path must not even be looked up).
var fsGate func(path string) error

// osLstat and osReadlink are the calls behind lstat and readlink (tests fake
// links that the machine cannot create, such as a symlink to a network path
// without Developer Mode).
var (
	osLstat    = os.Lstat
	osReadlink = os.Readlink
)

func gate(p string) error {
	if fsGate == nil {
		return nil
	}
	return fsGate(p)
}

func lstat(p string) (os.FileInfo, error) {
	if err := gate(p); err != nil {
		return nil, err
	}
	return osLstat(p)
}

func stat(p string) (os.FileInfo, error) {
	if err := gate(p); err != nil {
		return nil, err
	}
	return os.Stat(p)
}

func readlink(p string) (string, error) {
	if err := gate(p); err != nil {
		return "", err
	}
	return osReadlink(p)
}

func evalSymlinks(p string) (string, error) {
	if err := gate(p); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}
