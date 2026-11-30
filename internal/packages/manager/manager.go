// Package manager builds the command lines that install one package with one
// package manager (phase 4 plan, sections 3.2 and 3.5), and asks the
// managers read-only questions about it (phase 5 plan, sections 3.2 to 3.4):
// is it installed, does the exact name exist, and what an install's exit code
// means.
//
// Building a command (Install) starts no process, reads no file and no
// environment. The queries (Installed, Available) start programs only through
// the proc.Runner the caller passes in Query, never directly, and look at
// files only through the platform.Probe it passes; they never start an
// installer. A Driver turns a detected manager (platform.ManagerInfo) and a
// catalog or file source (catalog.Source) into a Command, and refuses
// anything suspect instead of building it:
//
//   - the id is checked again (pkgid.CheckID, the deny list) and so is the
//     scoop bucket (pkgid.CheckBucket, and it must already be added), even
//     though the readers checked them;
//   - a source with any requires token is refused (version 1 knows none);
//   - every id is exactly one argument, and the id patterns make a leading
//     '-' impossible; where the manager supports it, "--" comes before it;
//   - managers that run as root (apt, dnf, pacman) use their fixed path
//     only, whatever the detection reported;
//   - on Windows the program is always an .exe (never a .cmd or .bat, never
//     cmd.exe); scoop runs through Windows PowerShell's full path with -File;
//   - yes flags, licence and agreement flags, and the flags that may accept
//     a repository signing key appear only under the Mode conditions of
//     section 3.5.
package manager

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Mode is how a command will be run (section 3.5). The zero value is the
// default: an interactive run after envmgr's own confirmation.
type Mode struct {
	// Unattended (--yes): no person answers; the managers get their
	// non-interactive flags.
	Unattended bool
	// Ask (--ask): the person answers the manager's own questions, so every
	// yes flag is left out (HOMEBREW_NO_ASK included).
	Ask bool
	// AcceptAgreements (--accept-agreements) is the only way a flag that
	// accepts a licence or agreement is added.
	AcceptAgreements bool
	// AcceptRepoKeys (--accept-repo-keys) is the only way dnf's -y and
	// pacman's --noconfirm are added: they may also accept a repository
	// signing key.
	AcceptRepoKeys bool
}

// Check refuses contradictory modes: Unattended with Ask (nobody would be
// there to answer).
func (m Mode) Check() error {
	if m.Unattended && m.Ask {
		return fmt.Errorf("%w: an unattended run cannot leave the questions to a person (--yes with --ask)", ErrUnsafe)
	}
	return nil
}

// Command is one planned command. Path is the absolute program; Args do not
// include it. Env holds only the variables the driver adds (NAME=value);
// commands that run as root get none (sudo passes no environment). Elevate is
// the driver's NeedsRoot: the command needs root (sudo) on Unix or an elevated
// terminal on Windows. Notes are fixed texts from envmgr to show with it.
type Command struct {
	Path    string
	Args    []string
	Env     []string
	Elevate bool
	Notes   []string
}

// Driver builds install commands for one manager.
type Driver interface {
	Name() pkgid.Manager
	// NeedsRoot reports whether the manager's installs need root (apt, dnf,
	// pacman) or, on Windows, an elevated terminal (choco).
	NeedsRoot() bool
	// Install builds the command that installs s. It re-runs every check of
	// the id and bucket and returns an error rather than a command built
	// from anything suspect.
	Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error)
	// Querier is the read-only side of phase 5: presence, the exact-name
	// preflight and exit-code verdicts (query.go).
	Querier
}

// ErrUnsafe is matched (errors.Is) by every Install error caused by its
// input: an invalid or denied id, a bad bucket, a requires token, a suspect
// path, a mismatched manager, a contradictory Mode. Such input should never
// have reached a driver; a planner refuses the whole plan.
var ErrUnsafe = errors.New("refused")

// ErrUnavailable is matched by Install errors that only say the command
// cannot be built on this machine as it is: the manager is not usable, a
// scoop bucket is not added, Windows PowerShell cannot be located. A planner
// reports the entry as blocked.
var ErrUnavailable = errors.New("not available")

// Config is what drivers need besides ManagerInfo.
type Config struct {
	// SystemRoot is %SystemRoot% from the cleaned environment (C:\Windows).
	// scoop needs it to run Windows PowerShell by its full path; without an
	// absolute value scoop entries cannot be built (ErrUnavailable).
	SystemRoot string
}

// For returns the driver of m.
func For(m pkgid.Manager, cfg Config) (Driver, error) {
	switch m {
	case pkgid.Apt:
		return apt{}, nil
	case pkgid.Dnf:
		return dnf{}, nil
	case pkgid.Pacman:
		return pacman{}, nil
	case pkgid.Brew:
		return brew{cask: false}, nil
	case pkgid.BrewCask:
		return brew{cask: true}, nil
	case pkgid.Winget:
		return winget{}, nil
	case pkgid.Scoop:
		return scoop{systemRoot: cfg.SystemRoot}, nil
	case pkgid.Choco:
		return choco{}, nil
	case pkgid.Nix:
		return nix{}, nil
	case pkgid.Flatpak:
		return flatpak{}, nil
	}
	if err := pkgid.CheckID(m, "x"); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafe, err)
	}
	return nil, fmt.Errorf("%w: no driver for %s", ErrUnsafe, quote(string(m)))
}

// All returns the driver of every manager, in pkgid.All order.
func All(cfg Config) []Driver {
	var out []Driver
	for _, m := range pkgid.All() {
		d, err := For(m, cfg)
		if err == nil {
			out = append(out, d)
		}
	}
	return out
}

// checkCommon applies the checks every driver shares: the mode, the manager
// info, the id and deny list, the bucket rule, and requires tokens.
func checkCommon(d Driver, info platform.ManagerInfo, s catalog.Source, mode Mode) error {
	if err := mode.Check(); err != nil {
		return err
	}
	return checkSource(d, info, s, true)
}

// checkSource is checkCommon without the mode. requireBucket says whether a
// scoop bucket must already be added (an install needs it; a presence query
// looks at the app folder, which does not depend on the bucket).
func checkSource(d Driver, info platform.ManagerInfo, s catalog.Source, requireBucket bool) error {
	m := d.Name()
	if info.Manager != m {
		return unsafe("manager info is for %s, not %s", quote(string(info.Manager)), m)
	}
	if !info.Usable || info.Path == "" {
		return fmt.Errorf("%w: %s is not usable here", ErrUnavailable, m)
	}
	if err := pkgid.CheckID(m, s.ID); err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafe, err)
	}
	if reason, denied := pkgid.Denied(m, s.ID); denied {
		return unsafe("%s id %s is on envmgr's deny list: %s", m, quote(s.ID), reason)
	}
	if m == pkgid.Scoop {
		if s.Bucket == "" {
			return unsafe("a scoop source needs a bucket")
		}
		if err := pkgid.CheckBucket(s.Bucket); err != nil {
			return fmt.Errorf("%w: %v", ErrUnsafe, err)
		}
		if requireBucket && !HasBucket(info, s.Bucket) {
			return fmt.Errorf("%w: the scoop bucket %s is not added", ErrUnavailable, s.Bucket)
		}
	} else if s.Bucket != "" {
		return unsafe("a bucket is for scoop only, not %s", m)
	}
	if len(s.Requires) > 0 {
		// Version 1 knows no requires token, so any token means the source
		// is for a newer envmgr.
		return unsafe("the source requires %s, which this envmgr does not know", quoteList(s.Requires))
	}
	return nil
}

// HasBucket reports whether info lists the scoop bucket (compared ignoring
// case, as Windows folder names are).
func HasBucket(info platform.ManagerInfo, bucket string) bool {
	for _, b := range info.Buckets {
		if strings.EqualFold(b, bucket) {
			return true
		}
	}
	return false
}

func unsafe(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafe, fmt.Sprintf(format, a...))
}

// checkFixedPath: a manager that runs as root must be at its fixed path.
func checkFixedPath(m pkgid.Manager, got, want string) error {
	if got != want {
		return unsafe("%s runs as root and only from %s, not %s", m, want, quote(got))
	}
	return nil
}

// checkUnixPath accepts an absolute Unix path whose last element is base,
// with no control, format or other invisible characters.
func checkUnixPath(m pkgid.Manager, p, base string) error {
	if !strings.HasPrefix(p, "/") || !cleanPathText(p) || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") {
		return unsafe("%s path %s is not a clean absolute path", m, quote(p))
	}
	if p[strings.LastIndexByte(p, '/')+1:] != base {
		return unsafe("%s path %s does not end in %s", m, quote(p), base)
	}
	return nil
}

// checkWindowsPath accepts an absolute Windows path (C:\... or \\server\...)
// whose last element is base (ignoring case), with no quote, control, format
// or other invisible characters. base is never a .cmd or .bat file.
func checkWindowsPath(m pkgid.Manager, p, base string) error {
	abs := len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '\\' ||
		len(p) >= 3 && p[0] == '\\' && p[1] == '\\' && p[2] != '\\' && p[2] != '?' && p[2] != '.'
	if !abs || !cleanPathText(p) || strings.ContainsAny(p, `"/*?<>|`) || strings.Contains(p, `\..\`) || strings.Contains(p[2:], ":") {
		return unsafe("%s path %s is not a clean absolute Windows path", m, quote(p))
	}
	last := p[strings.LastIndexByte(p, '\\')+1:]
	if !strings.EqualFold(last, base) {
		return unsafe("%s path %s does not end in %s", m, quote(p), base)
	}
	lower := strings.ToLower(last)
	if lower == "cmd.exe" || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		return unsafe("%s path %s is a batch file or cmd.exe, which envmgr never starts", m, quote(p))
	}
	return nil
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// cleanPathText: valid text with no control, format, line separator or
// private-use characters (pkgid.CheckText's rule, any length).
func cleanPathText(p string) bool {
	if p == "" || strings.ContainsRune(p, unicode.ReplacementChar) {
		return false
	}
	return pkgid.CheckText(p, len(p)) == nil
}

func quote(s string) string {
	const max = 64
	if len(s) <= max {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:max]) + fmt.Sprintf("... (%d bytes)", len(s))
}

func quoteList(list []string) string {
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = quote(s)
	}
	return strings.Join(q, ", ")
}
