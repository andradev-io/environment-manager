// Package secretcheck tells whether gopass is usable and whether the secret
// references of the profiles can be found and read, for the commands, the TUI
// and the setup wizard. It only reads: it never decrypts unless asked
// (CheckOptions.Decrypt), and then throws every value away at once. Nothing
// it returns holds a secret value. It writes nothing to any output.
package secretcheck

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Gopass is the part of *secrets.Gopass this package uses (tests and the TUI
// pass a fake).
type Gopass interface {
	Probe(context.Context, secrets.Options) (secrets.StoreInfo, error)
	Verify(context.Context, []secrets.NamedRef, secrets.Options) ([]secrets.VerifyResult, error)
}

var _ Gopass = (*secrets.Gopass)(nil)

// Env is where gopass comes from. A nil Gopass is secrets.NewGopass(); a nil
// Environ is os.Environ(). Every function applies shell.CleanEnviron to the
// environment itself, so no caller can forget it: the active profile never
// chooses which gopass or which store is checked.
type Env struct {
	Gopass  Gopass
	Environ []string
}

func (e Env) gopass() Gopass {
	if e.Gopass != nil {
		return e.Gopass
	}
	return secrets.NewGopass()
}

// options builds the provider options from the clean environment. stdin and
// stderr are used by Interactive reads only.
func (e Env) options(mode secrets.Mode, stdin *os.File, stderr io.Writer) secrets.Options {
	environ := e.Environ
	if environ == nil {
		environ = os.Environ()
	}
	return secrets.Options{Mode: mode, Env: shell.CleanEnviron(environ), Stdin: stdin, Stderr: stderr}
}

// State is how far gopass is usable. The zero value is not a state (nothing
// was checked) and is never Ready.
type State int

const (
	// Ready: a supported gopass with a store; StoreStatus.Secrets is known.
	Ready State = iota + 1
	// NotInstalled: no gopass in the PATH of the clean environment.
	NotInstalled
	// UnknownVersion: `gopass --version` failed or printed nothing envmgr
	// could parse (possibly the unrelated Debian and Ubuntu tool).
	UnknownVersion
	// TooOld: gopass is older than secrets.MinimumVersion().
	TooOld
	// NoStore: gopass works but has no password store.
	NoStore
	// Failed: anything else, including a timeout and a cancel (see Err).
	Failed
)

func (s State) String() string {
	switch s {
	case Ready:
		return "ready"
	case NotInstalled:
		return "not installed"
	case UnknownVersion:
		return "unknown version"
	case TooOld:
		return "too old"
	case NoStore:
		return "no store"
	case Failed:
		return "failed"
	default:
		return "not checked"
	}
}

// StoreStatus is the state of gopass and its store. Executable, Version and
// Secrets are set as far as they were learned; the store is only known when
// State is Ready or NoStore. Err is the error of the check (nil when Ready);
// it never holds a secret value, but may hold text gopass printed (sanitised),
// so escape it before showing it.
type StoreStatus struct {
	State      State
	Executable string
	Version    string
	// Secrets is the number of secrets in the store (Ready only).
	Secrets int
	Err     error
}

// Status checks gopass and its store: `gopass --version` and `gopass ls
// --flat`. It never prompts and never decrypts. Ctrl-C (and SIGTERM, SIGHUP
// on Unix) during the check cancels it and stops gopass.
func Status(ctx context.Context, e Env) StoreStatus {
	_, s := probe(ctx, e)
	return s
}

// Paths is Status plus the secret names of the store (nil unless Ready), for
// a path picker and the "is this path listed" check. The names come from the
// store, possibly synced from elsewhere: escape them before showing them.
func Paths(ctx context.Context, e Env) ([]string, StoreStatus) {
	return probe(ctx, e)
}

func probe(ctx context.Context, e Env) ([]string, StoreStatus) {
	ctx, stop := secrets.WithCancelSignals(ctx)
	defer stop()
	info, err := e.gopass().Probe(ctx, e.options(secrets.NeverPrompt, nil, nil))
	s := statusFrom(info, err)
	if s.State != Ready {
		return nil, s
	}
	return info.Paths, s
}

func statusFrom(info secrets.StoreInfo, err error) StoreStatus {
	s := StoreStatus{Executable: info.Executable, Version: info.Version, Err: err}
	switch {
	case err == nil:
		s.State = Ready
		s.Secrets = len(info.Paths)
	case errors.Is(err, secrets.ErrNotInstalled):
		s.State = NotInstalled
	case errors.Is(err, secrets.ErrVersion) && info.Version == "":
		s.State = UnknownVersion
	case errors.Is(err, secrets.ErrVersion):
		s.State = TooOld
	case errors.Is(err, secrets.ErrNoStore):
		s.State = NoStore
	default:
		s.State = Failed
	}
	return s
}

const (
	docsHint   = "see the gopass docs"
	debianNote = "on Debian and Ubuntu the distro package \"gopass\" is a different tool"
)

// Hint is the one user-facing text for a status: what is wrong and what to do
// ("" for Ready). It names the minimum version, the gopass docs and the Debian
// trap, but no per-OS install commands. For Failed it includes Err's message,
// so escape it before showing it.
func Hint(s StoreStatus) string {
	minimum := secrets.MinimumVersion()
	switch s.State {
	case Ready:
		return ""
	case NotInstalled:
		return "gopass was not found: install gopass " + minimum + " or newer, " + docsHint + "; " + debianNote
	case UnknownVersion:
		return "`gopass --version` printed no version envmgr understands, so this may be an unrelated program called gopass (" + debianNote + "): install gopass " + minimum + " or newer, " + docsHint
	case TooOld:
		found := "gopass"
		if s.Version != "" {
			found += " " + s.Version
		}
		return found + " is too old: update it to " + minimum + " or newer, " + docsHint
	case NoStore:
		return "gopass has no password store yet: set one up with `gopass setup`, or clone an existing one with `gopass clone <url>`"
	case Failed:
		return failedHint(s.Err)
	default:
		return "gopass was not checked"
	}
}

func failedHint(err error) string {
	switch {
	case err == nil:
		return "could not check gopass"
	case errors.Is(err, context.Canceled):
		return "the gopass check was cancelled"
	case errors.Is(err, secrets.ErrTimeout), errors.Is(err, secrets.ErrBatchBudget), errors.Is(err, context.DeadlineExceeded):
		return "gopass did not answer in time (gpg-agent may be waiting on another passphrase prompt): answer or close it and try again"
	default:
		return "could not check gopass: " + err.Error()
	}
}
