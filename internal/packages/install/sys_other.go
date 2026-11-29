//go:build !unix && !windows

package install

import (
	"io/fs"
	"os"
)

func isWindows() bool { return false }

func openNoFollow(path string) (*os.File, error) { return os.Open(path) }

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

func ownerProblem(fs.FileInfo) string { return "" }

func lookupSudo() Sudo { return Sudo{Why: "envmgr does not use sudo on this system"} }

func makeWorkDir(bool) (string, error) { return os.MkdirTemp("", "envmgr-run-") }
