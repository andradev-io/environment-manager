package packages

import (
	"errors"
	"io/fs"
	"path"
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
//     (/mnt/<letter>, judged on the cleaned path) is looked at, so a Windows
//     git does not count as present;
//   - on Windows only plain drive-letter paths are looked at: no UNC or
//     device path, and no path on a drive the system reports as remote
//     (platform.HostDrive and platform.CheckDrive, asked once per letter
//     before anything on the drive is looked at), so no network share is
//     contacted. A subst drive of a local folder passes (a documented
//     limit).
//
// Nothing is opened or started: a binary is only looked up (stat).
type binaryPresence struct {
	sys execpath.System
	env []string
}

// driveInfo describes a Windows drive letter (platform.HostDrive).
type driveInfo func(letter byte) (platform.DriveInfo, error)

// newPresence is the presence of machine m. Drive types are asked of this
// machine when it runs Windows; a Windows machine described on another OS
// (a test) has no drives to ask, so only the path rules apply there.
func newPresence(m platform.Machine, env []string, stat func(string) (fs.FileInfo, error)) *binaryPresence {
	var drive driveInfo
	if m.OS == "windows" && runtime.GOOS == "windows" {
		drive = platform.HostDrive
	}
	return newPresenceWith(m, env, stat, drive)
}

func newPresenceWith(m platform.Machine, env []string, stat func(string) (fs.FileInfo, error), drive driveInfo) *binaryPresence {
	allow := func(string) bool { return true }
	switch {
	case m.OS == "windows":
		local := localDrives(drive)
		allow = func(p string) bool { return cleanDrivePath(p) && local(p[0]) }
	case m.WSL:
		allow = func(p string) bool { return !wslMount(p) }
	}
	guarded := func(p string) (fs.FileInfo, error) {
		if !allow(p) {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: errNotLooked}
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

// wslMount reports a path under a WSL drive mount (/mnt/<letter>), judged
// on the cleaned path.
func wslMount(p string) bool {
	c := path.Clean(p)
	if !strings.HasPrefix(c, "/mnt/") || len(c) < 6 || !isLetter(c[5]) {
		return false
	}
	return len(c) == 6 || c[6] == '/'
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
