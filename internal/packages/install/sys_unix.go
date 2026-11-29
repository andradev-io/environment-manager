//go:build unix

package install

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func isWindows() bool { return false }

// openNoFollow opens path for reading without following a final link and
// without blocking on a FIFO.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// openLockFile opens (creating) the lock file without following a link.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
}

// ownerProblem: a state file must be this user's and not writable by group
// or others.
func ownerProblem(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "its owner cannot be read"
	}
	if int(st.Uid) != os.Geteuid() {
		return fmt.Sprintf("it is owned by uid %d, not by this user", st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return "group or others may write it"
	}
	return ""
}

// rootOnly: fi is owned by root and not writable by group or others.
func rootOnly(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "its owner cannot be read"
	}
	if st.Uid != 0 {
		return fmt.Sprintf("it is owned by uid %d, not by root", st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return "group or others may write it"
	}
	return ""
}

// sudoPaths are the only places sudo is run from.
var sudoPaths = []string{"/usr/bin/sudo", "/bin/sudo"}

// lookupSudo is the default Host.Sudo: the first of sudoPaths that exists,
// which must (links followed) be a regular file owned by root and not
// writable by group or others; and "/" as the working directory of
// everything run through sudo, which must be root's and not writable by
// others.
func lookupSudo() Sudo {
	root, err := os.Stat("/")
	if err != nil {
		return Sudo{Why: "the root folder cannot be read: " + err.Error()}
	}
	if why := rootOnly(root); why != "" {
		return Sudo{Why: "envmgr runs sudo only in /, and " + why}
	}
	for _, p := range sudoPaths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !fi.Mode().IsRegular() {
			return Sudo{Why: p + " is not a regular file"}
		}
		if why := rootOnly(fi); why != "" {
			return Sudo{Why: p + ": " + why}
		}
		return Sudo{Path: p, RootDir: "/"}
	}
	return Sudo{Why: "sudo was not found at /usr/bin/sudo or /bin/sudo (envmgr does not use doas)"}
}

// makeWorkDir is a new, empty 0700 folder; elevated is for Windows only.
func makeWorkDir(bool) (string, error) {
	return os.MkdirTemp("", "envmgr-run-")
}
