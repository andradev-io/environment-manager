package pkgid

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxBucketLen is the longest scoop bucket name.
const MaxBucketLen = 32

// MaxBinaryLen is the longest binary name.
const MaxBinaryLen = 64

var (
	bucketRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,31}$`)
	binaryRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// windowsExecExt are the default PATHEXT extensions. A binary is named
// without one ("rg", not "rg.exe"); the lookup adds the extension itself.
var windowsExecExt = []string{
	".com", ".exe", ".bat", ".cmd", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh", ".msc", ".ps1",
}

// CheckBucket validates a scoop bucket name: an ASCII letter or digit, then
// up to 31 letters, digits and '-'. It becomes a folder name, so Windows
// device names (con, nul, com1, ...) are refused too. Which buckets a
// catalog may use (main, extras) is the catalog validator's rule, not this.
func CheckBucket(s string) error {
	if !bucketRe.MatchString(s) {
		return invalid("scoop bucket", s, "use 1-32 ASCII letters, digits and '-', starting with a letter or digit")
	}
	if isWindowsDeviceName(s) {
		return invalid("scoop bucket", s, "a Windows device name cannot be a folder")
	}
	return nil
}

// CheckBinary validates a binary name: a bare file name (no path) of 1-64
// ASCII letters, digits, '.', '_', '+' and '-', starting with a letter or
// digit, with no "..", no trailing '.', no Windows executable extension and
// no Windows device name. A binary name is only ever looked up as a file;
// envmgr never runs a binary because a catalog or file names it.
func CheckBinary(s string) error {
	const what = "binary name"
	if !binaryRe.MatchString(s) {
		return invalid(what, s, "use 1-64 ASCII letters, digits, '.', '_', '+' and '-', starting with a letter or digit, and no path")
	}
	if strings.Contains(s, "..") {
		return invalid(what, s, `contains ".."`)
	}
	if strings.HasSuffix(s, ".") {
		return invalid(what, s, "ends with '.'")
	}
	for _, ext := range windowsExecExt {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			return invalid(what, s, fmt.Sprintf("write the name without the %s extension", ext))
		}
	}
	if isWindowsDeviceName(s) {
		return invalid(what, s, "a Windows device name cannot be a file")
	}
	return nil
}

// isWindowsDeviceName reports whether the part of s before the first '.' is
// a reserved Windows device name, case-insensitively.
func isWindowsDeviceName(s string) bool {
	base, _, _ := strings.Cut(s, ".")
	base = strings.ToLower(base)
	switch base {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) {
		return base[3] >= '0' && base[3] <= '9'
	}
	return false
}

// CheckText validates display text from catalogs and package files: valid
// UTF-8, at most max characters (runes), and no control (Cc), format (Cf,
// which holds every bidi control and the invisible tag characters), line or
// paragraph separator (Zl, Zp), private-use (Co) or noncharacter code point.
// So it is one line that shows what it says. Empty text passes; whether a
// field is required is the caller's rule.
func CheckText(s string, max int) error {
	const what = "text"
	if !utf8.ValidString(s) {
		return invalid(what, s, "not valid UTF-8")
	}
	if n := utf8.RuneCountInString(s); n > max {
		if max < 0 {
			max = 0
		}
		return invalid(what, s, fmt.Sprintf("longer than %d characters", max))
	}
	pos := 0
	for _, r := range s {
		pos++
		if reason := badTextRune(r); reason != "" {
			return invalid(what, s, fmt.Sprintf("character %d (%U) is %s", pos, r, reason))
		}
	}
	return nil
}

func badTextRune(r rune) string {
	switch {
	case unicode.Is(unicode.Cc, r):
		return "a control character"
	case unicode.Is(unicode.Cf, r):
		return "an invisible format or bidi character"
	case unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
		return "a line separator"
	case unicode.Is(unicode.Co, r):
		return "a private-use character"
	case r >= 0xFDD0 && r <= 0xFDEF, r&0xFFFE == 0xFFFE:
		return "a noncharacter"
	}
	return ""
}

// denied is the deny list (section 4.2): ids that must never be installed
// through a manager, whatever a catalog or a private mapping says. It cannot
// be overridden; new entries ship with releases.
var denied = map[Manager]map[string]string{
	Apt: {
		"gopass": "the Debian and Ubuntu package of this name is an unrelated tool",
	},
}

// Denied reports whether id is on the deny list for m, with the reason to
// show. The comparison ignores case.
func Denied(m Manager, id string) (reason string, ok bool) {
	reason, ok = denied[m][strings.ToLower(id)]
	return reason, ok
}
