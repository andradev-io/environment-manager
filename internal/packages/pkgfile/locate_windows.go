package pkgfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxHops bounds how many links checkPath follows (Windows itself stops at
// 63 reparse points).
const maxHops = 63

// checkName refuses a path with an element that names a device (Windows
// opens the device whatever folder the name is in), and a device or NT path
// (\\.\..., \\?\... other than \\?\C:\..., \??\...), before the path is made
// absolute. It reads nothing.
//
// A ':' after the drive is refused too: it names a stream (file:stream) or,
// after a device name (con:, COM1:, nul:stream), the device itself.
func checkName(p string) error {
	for _, elem := range strings.FieldsFunc(p, isSepRune) {
		if reservedDeviceName(elem) {
			return fmt.Errorf("the path names the Windows device %s; envmgr does not open devices", printable(elem))
		}
	}
	if _, ok := localDevicePath(p); !ok && isRemotePath(p) && !isUNCName(p) {
		return fmt.Errorf("%s is a device or NT path; envmgr does not look such paths up", printable(p))
	}
	q := localForm(p)
	if strings.ContainsRune(q[len(filepath.VolumeName(q)):], ':') {
		return fmt.Errorf("%s has a ':' after the drive, which names a stream or device; envmgr does not look such paths up", printable(p))
	}
	return nil
}

// localForm turns \\?\C:\x into C:\x; other paths are returned as they are.
func localForm(p string) string {
	if local, ok := localDevicePath(p); ok {
		return local
	}
	return p
}

// checkPath refuses, before anything follows a link in it, an absolute path
// that is, or leads through a link or junction to, a device or NT path, or a
// network (UNC) path unless allowUNC. Links are read top down with Lstat and
// Readlink, which do not follow them, so a refused path is never opened.
func checkPath(p string, allowUNC bool) error {
	return walkLinks(filepath.Clean(p), allowUNC, 0)
}

func walkLinks(p string, allowUNC bool, hops int) error {
	if hops > maxHops {
		return errors.New("too many links")
	}
	if err := checkName(p); err != nil {
		return err
	}
	if local, ok := localDevicePath(p); ok {
		p = local
	}
	if isRemotePath(p) {
		if !isUNCName(p) {
			return fmt.Errorf("%s is a device or NT path; envmgr does not look such paths up", printable(p))
		}
		if !allowUNC {
			return fmt.Errorf("%s is a network (UNC) path", printable(p))
		}
	}
	vol := filepath.VolumeName(p)
	if vol == "" {
		return fmt.Errorf("%s is not an absolute path with a drive or share", printable(p))
	}
	names := strings.Split(p[len(vol):], `\`)
	cur := vol
	for i, n := range names {
		if n == "" {
			continue
		}
		cur += `\` + n
		fi, err := osLstat(cur)
		if err != nil {
			return nil // missing or unreadable: nothing below it is followed
		}
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			continue
		}
		t, err := osReadlink(cur)
		if err != nil {
			continue // not a link Go can read; Stat decides what it is
		}
		next, err := linkTarget(cur, t)
		if err != nil {
			return err
		}
		if isRemotePath(next) && isUNCName(next) && !allowUNC {
			return fmt.Errorf("%s is a link to the network (UNC) path %s", printable(cur), printable(next))
		}
		return walkLinks(filepath.Join(append([]string{next}, names[i+1:]...)...), allowUNC, hops+1)
	}
	return nil
}

// linkTarget is where the link at cur, whose target reads t, leads. NT
// forms that Go did not translate become drive or UNC paths; anything else
// in the device namespace is refused.
func linkTarget(cur, t string) (string, error) {
	if isNTPath(t) {
		rest := t[min(4, len(t)):]
		switch {
		case isDrive(rest):
			t = rest
		case len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`):
			t = `\\` + rest[4:]
		default:
			return "", fmt.Errorf("%s is a link to the device path %s; envmgr does not follow it", printable(cur), printable(t))
		}
	}
	if local, ok := localDevicePath(t); ok {
		t = local
	}
	if isRemotePath(t) && !isUNCName(t) {
		return "", fmt.Errorf("%s is a link to the device path %s; envmgr does not follow it", printable(cur), printable(t))
	}
	if !filepath.IsAbs(t) {
		if filepath.VolumeName(t) != "" || strings.HasPrefix(t, `\`) || strings.HasPrefix(t, "/") {
			return "", fmt.Errorf("%s is a link to %s, which is relative to a drive; envmgr does not follow it", printable(cur), printable(t))
		}
		t = filepath.Join(filepath.Dir(cur), t)
	}
	return filepath.Clean(t), nil
}

// localDevicePath turns \\?\C:\x or \\.\C:\x (either separator) into C:\x.
func localDevicePath(p string) (string, bool) {
	if len(p) >= 4 && isSep(p[0]) && isSep(p[1]) && (p[2] == '?' || p[2] == '.') && isSep(p[3]) && isDrive(p[4:]) {
		return p[4:], true
	}
	return "", false
}

// isDrive reports whether p starts with a drive letter, a colon and a
// separator (or is just "C:").
func isDrive(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0] | 0x20
	if c < 'a' || c > 'z' {
		return false
	}
	return len(p) == 2 || isSep(p[2])
}

// isRemotePath: two leading separators (network or device path) or an NT
// path.
func isRemotePath(p string) bool {
	return len(p) >= 2 && isSep(p[0]) && isSep(p[1]) || isNTPath(p)
}

func isNTPath(p string) bool {
	return len(p) >= 3 && isSep(p[0]) && p[1] == '?' && p[2] == '?' && (len(p) == 3 || isSep(p[3]))
}

// isUNCName: a plain network path \\host\share... (not \\?\, \\.\ or NT).
func isUNCName(p string) bool {
	return len(p) >= 3 && isSep(p[0]) && isSep(p[1]) && p[2] != '?' && p[2] != '.' && !isSep(p[2]) && !isNTPath(p)
}

func isSep(c byte) bool { return c == '/' || c == '\\' }

func isSepRune(r rune) bool { return r == '/' || r == '\\' }

// reservedDeviceName: CON, PRN, AUX, NUL, COM0-9, LPT0-9, CONIN$, CONOUT$,
// with any extension and trailing dots or spaces (Windows ignores them), and
// the superscript digits Windows also treats as COM and LPT numbers.
func reservedDeviceName(elem string) bool {
	if i := strings.IndexByte(elem, ':'); i >= 0 {
		elem = elem[:i] // con:, nul:stream
	}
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
			case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3":
				return true
			}
		}
	}
	return false
}
