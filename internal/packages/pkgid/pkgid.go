// Package pkgid validates the strings that envmgr's package support takes
// from catalogs and package files and that later end on a package manager's
// command line, sometimes under sudo: package ids, scoop buckets, binary
// names, catalog and group names, and display text.
//
// Every check rejects by default: a string passes only if it matches a
// closed pattern. The patterns make option injection (a leading '-'),
// shell and PowerShell metacharacters, paths, URLs, globs, version and
// repository selectors, and every manager's own special forms (apt's
// trailing '-', dnf's '@group', brew's 'user/tap/name', local manifest
// files, ...) impossible. A later release may only widen them (phase 4
// plan, section 4.2).
//
// The package is a leaf: it imports nothing from envmgr.
package pkgid

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Manager is a package manager key as written in catalogs and package files.
type Manager string

// The supported managers. brew and brew-cask are different managers.
const (
	Apt      Manager = "apt"
	Dnf      Manager = "dnf"
	Pacman   Manager = "pacman"
	Brew     Manager = "brew"
	BrewCask Manager = "brew-cask"
	Winget   Manager = "winget"
	Scoop    Manager = "scoop"
	Choco    Manager = "choco"
	Nix      Manager = "nix"
	Flatpak  Manager = "flatpak"
)

// all lists the supported managers in a fixed order.
var all = []Manager{Apt, Dnf, Pacman, Brew, BrewCask, Winget, Scoop, Choco, Nix, Flatpak}

// reserved maps keys that are not managers yet, but may become one, to why
// they are refused today (section 4.2, "Reserved keys").
var reserved = map[Manager]string{
	"zypper":  "zypper is not supported yet",
	"apk":     "apk is not supported yet",
	"release": "release is reserved for pinned releases (a later envmgr)",
}

// ErrInvalid is matched (errors.Is) by every error this package returns.
var ErrInvalid = errors.New("invalid value")

// Known reports whether m is a supported manager key. Keys are lower case:
// "Apt" is not known.
func Known(m Manager) bool {
	_, ok := idRules[m]
	return ok
}

// All returns the supported managers in a fixed order. The caller owns the
// returned slice.
func All() []Manager {
	return append([]Manager(nil), all...)
}

// Reserved reports whether m is a reserved key (zypper, apk, release): not a
// manager in this version, refused by strict readers with a specific reason.
func Reserved(m Manager) bool {
	_, ok := reserved[m]
	return ok
}

// MaxNameLen is the longest catalog or group name.
const MaxNameLen = 64

var nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)

// ValidName reports whether s is a valid package (catalog) or group name:
// lower-case ASCII letters, digits, '.', '_' and '-', 1-64 characters,
// starting and ending with a letter or digit, and no "..".
func ValidName(s string) bool {
	return nameRe.MatchString(s) && !strings.Contains(s, "..")
}

// invalidError is the concrete error type; it matches ErrInvalid.
type invalidError struct {
	what   string // "apt id", "bucket", "binary name", "text"
	value  string
	reason string
}

func (e *invalidError) Error() string {
	return fmt.Sprintf("invalid %s %s: %s", e.what, quote(e.value), e.reason)
}

func (e *invalidError) Is(target error) bool { return target == ErrInvalid }

func invalid(what, value, reason string) error {
	return &invalidError{what: what, value: value, reason: reason}
}

// maxQuoted caps how much of an offending value an error message repeats.
const maxQuoted = 64

// quote returns s quoted with Go escapes (so control, bidi and other
// invisible characters are visible and cannot reach the terminal raw),
// shortened when long.
func quote(s string) string {
	if len(s) <= maxQuoted {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:maxQuoted]) + fmt.Sprintf("... (%d bytes)", len(s))
}
