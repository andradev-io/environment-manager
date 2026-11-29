package packages

import (
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// binaryPresence is phase 4's presence: a package counts as present when
// one of its binaries is found on PATH (plan section 2: "binary found"
// only; no package manager is asked). The lookup follows the rules of
// platform.DetectManagers:
//
//   - the environment is the cleaned one (the caller passes it);
//   - execpath: absolute PATH entries only (never the current directory),
//     regular files only, on Windows only .com and .exe, never a batch file;
//   - in WSL no PATH entry or candidate under a Windows drive mount
//     (/mnt/<letter>, /run/desktop/mnt/host/<letter>) or /proc is looked at
//     (platform.WSLForbidden, judged on the cleaned path), and every
//     candidate is resolved link by link before it is looked at
//     (platform.WSLLinkCheck): a link into a drive mount is refused without
//     being followed, so a Windows git does not count as present, not even
//     through a link on PATH;
//   - on Windows only plain drive-letter paths are looked at: no UNC or
//     device path, and no path on a drive the system reports as remote
//     (platform.HostDrive and platform.CheckDrive, asked once per letter
//     before anything on the drive is looked at), and the symbolic links and
//     junctions on a candidate are read first (platform.WindowsLinkCheck),
//     so a local link to \\server\share or to a remote drive is never
//     followed and no network share is contacted. A subst drive of a local
//     folder passes (a documented limit).
//
// Nothing is opened or started: a binary is only looked up (lstat,
// readlink, stat).
type binaryPresence struct {
	sys execpath.System
	env []string
}

// driveInfo describes a Windows drive letter (platform.HostDrive).
type driveInfo func(letter byte) (platform.DriveInfo, error)

// newPresence is the presence of machine m. Drive types and links are read
// on this machine when it is the machine described (Windows on Windows, WSL
// on Linux). A machine described on another OS (a test) has neither to
// ask, so only the path text rules apply there.
func newPresence(m platform.Machine, env []string, stat func(string) (fs.FileInfo, error)) *binaryPresence {
	var drive driveInfo
	var links platform.LinkProbe
	host, _ := platform.OSProbe().(platform.LinkProbe)
	switch {
	case m.OS == "windows" && runtime.GOOS == "windows":
		drive, links = platform.HostDrive, host
	case m.WSL && runtime.GOOS == "linux":
		links = host
	}
	return newPresenceWith(m, env, stat, drive, links)
}

// newPresenceWith: drive nil accepts every drive letter and links nil reads
// no link (a described machine); otherwise both are used as above.
func newPresenceWith(m platform.Machine, env []string, stat func(string) (fs.FileInfo, error), drive driveInfo, links platform.LinkProbe) *binaryPresence {
	allow := func(string) bool { return true }
	var check platform.LinkCheck
	switch {
	case m.OS == "windows":
		local := localDrives(drive)
		allow = func(p string) bool { return cleanDrivePath(p) && local(p[0]) }
		if links != nil {
			check = platform.WindowsLinkCheck(links, func(p string) error {
				if !allow(p) {
					return fmt.Errorf("%w: %s", platform.ErrDriveRefused, p)
				}
				return nil
			})
		}
	case m.WSL:
		allow = func(p string) bool { return !platform.WSLForbidden(p) }
		if links != nil {
			check = platform.WSLLinkCheck(links)
		}
	}
	guarded := func(p string) (fs.FileInfo, error) {
		if !allow(p) {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: errNotLooked}
		}
		if check != nil {
			q, err := check(p)
			if err != nil {
				return nil, err
			}
			p = q
		}
		return stat(p)
	}
	sys := execpath.System{GOOS: m.OS, Stat: guarded, SkipDir: func(dir string) bool { return !allow(dir) }}
	return &binaryPresence{sys: sys, env: env}
}

var errNotLooked = errors.New("envmgr does not look at this path")

// localDrives returns a check, cached per letter, that a drive may be looked
// at (platform.CheckDrive). A nil drive accepts every letter.
func localDrives(drive driveInfo) func(letter byte) bool {
	if drive == nil {
		return func(byte) bool { return true }
	}
	seen := map[byte]bool{}
	return func(letter byte) bool {
		if c := letter; c >= 'a' && c <= 'z' {
			letter = c - 'a' + 'A'
		}
		if ok, done := seen[letter]; done {
			return ok
		}
		info, err := drive(letter)
		ok := platform.CheckDrive(letter, info, err) == nil
		seen[letter] = ok
		return ok
	}
}

// Find returns where the first of binaries was found.
func (p *binaryPresence) Find(_ string, binaries []string) (string, bool) {
	for _, b := range binaries {
		if pkgid.CheckBinary(b) != nil {
			continue // never looked up: not a bare name
		}
		if found, ok := p.sys.Find(p.env, b); ok {
			return found, true
		}
	}
	return "", false
}

// cleanDrivePath reports a plain absolute Windows path on a drive letter
// (the rule of platform detection): X:\dir\file, no UNC or device form, no
// forward slash, quote or wildcard, no ':' after the drive (stream), no
// empty, "." or ".." element, no reserved device name, only clean text.
func cleanDrivePath(p string) bool {
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || p[2] != '\\' {
		return false
	}
	if strings.ContainsAny(p, `"/*?<>|`) || strings.Contains(p[2:], ":") || !cleanText(p) {
		return false
	}
	rest := strings.TrimSuffix(p[3:], `\`)
	if rest == "" {
		return true
	}
	for _, elem := range strings.Split(rest, `\`) {
		if elem == "" || elem == "." || elem == ".." || reservedDeviceName(elem) {
			return false
		}
	}
	return true
}

func cleanText(s string) bool {
	return !strings.ContainsRune(s, utf8.RuneError) && pkgid.CheckText(s, len(s)) == nil
}

// reservedDeviceName: CON, PRN, AUX, NUL, COM0-9, LPT0-9 (also the
// superscript digits), CONIN$, CONOUT$, with any extension and trailing dots
// or spaces.
func reservedDeviceName(elem string) bool {
	base := strings.ToLower(strings.TrimRight(elem, ". "))
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = strings.TrimRight(base[:i], " ")
	}
	switch base {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		return true
	}
	for _, pre := range []string{"com", "lpt"} {
		if rest, ok := strings.CutPrefix(base, pre); ok {
			switch rest {
			case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return true
			}
		}
	}
	return false
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
