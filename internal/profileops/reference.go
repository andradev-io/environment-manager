package profileops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ReferenceOptions tune SaveReference.
type ReferenceOptions struct {
	// AcceptParentValues adds the reference to a profile written from
	// another machine, after a person reviewed its values (`secrets ref
	// --accept-parent-values`); the profile counts as local from then on.
	// The wizard never sets it.
	AcceptParentValues bool
	// Check, when set, runs under the lock before the write (see
	// ReferenceUnchanged).
	Check Precondition
}

// ParentSourceError: SaveReference with AcceptParentValues refused a profile
// marked as written by the parent that has a config-server source a parent
// set; `envmgr config accept` is the only way to accept such a profile.
// errors.Is ErrParentValues.
type ParentSourceError struct {
	Profile string
}

func (e *ParentSourceError) Error() string {
	return fmt.Sprintf("%s has a config-server source set by your parent; review and accept its values with `envmgr config accept %s` first, then add the reference", e.Profile, e.Profile)
}

func (e *ParentSourceError) Is(target error) bool { return target == ErrParentValues }

// ReferenceResult is what SaveReference saw under the lock.
type ReferenceResult struct {
	// Was is what the reference replaced (ReplacedByReference).
	Was Previous
	// Remote is the profile as it was, when it is marked as written from
	// another machine (set whether or not the save was refused).
	Remote *profile.Profile
}

// SaveReference points key at ref in the profile (created when missing). The
// check of the remote-written mark, what key was before, opts.Check and the
// write happen under one store lock. A profile written from another machine
// is refused (errors.Is profile.ErrRemoteWritten, nothing saved) unless
// opts.AcceptParentValues is set; one that also has a config-server source a
// parent set is refused even then (*ParentSourceError: `envmgr config
// accept` first). The secret is never read.
func SaveReference(store *profile.Store, name, key string, ref profile.SecretRef, opts ReferenceOptions) (ReferenceResult, error) {
	var res ReferenceResult
	if err := CheckNames(name, key); err != nil {
		return res, err
	}
	if err := ref.Validate(); err != nil {
		return res, fmt.Errorf("invalid reference: %w", err)
	}
	err := store.WithLock(func(l profile.Locked) error {
		p, found, err := current(l, name)
		if err != nil {
			return err
		}
		res.Was = ReplacedByReference(p, key)
		if p.RemoteWritten {
			cp := p
			res.Remote = &cp
		}
		if opts.AcceptParentValues && p.RemoteWritten && p.Source != nil && p.SourceFromParent {
			// Accepting would let the parent-set source fetch with no
			// question asked: `config accept` is the only way (G3-21).
			return &ParentSourceError{Profile: name}
		}
		if opts.Check != nil {
			if err := opts.Check(p, found); err != nil {
				return err
			}
		}
		if opts.AcceptParentValues {
			return l.SetSecretAccepted(name, key, ref)
		}
		return l.SetSecret(name, key, ref)
	})
	return res, err
}

// WarnIfNotListed checks path against `gopass ls --flat` (never decrypting,
// never prompting, with the environment of the process minus the active
// profile) and writes a line to w when it is not listed or cannot be
// checked. It is a warning only: the reference is saved either way, since the
// store may be synced later.
func WarnIfNotListed(ctx context.Context, w io.Writer, path string) {
	opts := secrets.Options{Mode: secrets.NeverPrompt, Env: shell.CleanEnviron(os.Environ())}
	missing, err := secrets.NewGopass().Missing(ctx, []string{path}, opts)
	switch {
	case errors.Is(err, secrets.ErrNotInstalled):
		fmt.Fprintf(w, "envmgr: gopass was not found in PATH, so %q could not be checked; saved anyway\n", path)
	case err != nil:
		fmt.Fprintf(w, "envmgr: could not check %q in gopass (%v); saved anyway\n", path, err)
	case len(missing) > 0:
		fmt.Fprintf(w, "envmgr: warning: gopass has no secret at %q (see `gopass ls`)%s; saved anyway, in case the store is synced later\n", path, slashHint(path))
	}
}

// slashHint points out a Windows-style separator: gopass paths use "/".
func slashHint(path string) string {
	if !strings.Contains(path, `\`) {
		return ""
	}
	return `; gopass paths use "/" between folders, not "\"`
}
