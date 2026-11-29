//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package dotfiles

import "os"

// lockFile: this system has no file lock envmgr uses (envmgr is built for
// Linux, macOS, Windows and FreeBSD), so the lock never reports busy.
func lockFile(*os.File) (busy bool, err error) { return false, nil }

func unlockFile(*os.File) {}
