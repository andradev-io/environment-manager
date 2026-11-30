//go:build windows

package install

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isWindows() bool { return true }

// openNoFollow opens path for reading; readState looked at it with Lstat
// first (a link or junction is refused there) and compares it after opening.
func openNoFollow(path string) (*os.File, error) { return os.Open(path) }

// openLockFile opens (creating) the lock file; takeLock refuses a link
// before and compares after.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

// ownerProblem: file owners are not checked on Windows (a documented limit);
// links and reparse points are refused by readState.
func ownerProblem(fs.FileInfo) string { return "" }

// lookupSudo: envmgr never elevates on Windows (not even with Windows' own
// sudo).
func lookupSudo() Sudo { return Sudo{Why: "envmgr never elevates on Windows"} }

// adminOnlyDACL lets SYSTEM and Administrators (and nobody else, nothing
// inherited) use a folder and what is created in it.
const adminOnlyDACL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// makeWorkDir is a new, empty folder in the temporary folder. For a program
// that runs as administrator only SYSTEM and Administrators may change it,
// so that the person's own (unelevated) programs cannot put files into the
// working folder of an elevated installer. (The temporary folder above it is
// the person's: they could still rename it away before the program starts;
// a documented limit.)
func makeWorkDir(elevated bool) (string, error) {
	if !elevated {
		return os.MkdirTemp("", "envmgr-run-")
	}
	sd, err := windows.SecurityDescriptorFromString(adminOnlyDACL)
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	for i := 0; i < 16; i++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		dir := filepath.Join(os.TempDir(), "envmgr-run-"+hex.EncodeToString(b[:]))
		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return "", err
		}
		err = windows.CreateDirectory(p, &sa)
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		if err != nil {
			return "", err
		}
		return dir, nil
	}
	return "", errors.New("could not make a new working folder")
}
