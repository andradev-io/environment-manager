package profileops

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
)

// ErrSourceExists: the profile already pulls from a config server (see
// SourceExistsError).
var ErrSourceExists = errors.New("the profile already has a config-server source")

// SourceExistsError: SetSource found a source and was not told to replace it.
type SourceExistsError struct {
	Profile string
	Current profile.Source
}

func (e *SourceExistsError) Error() string {
	return fmt.Sprintf("profile %q already pulls from %s %s/%s", e.Profile, e.Current.Server, e.Current.App, e.Current.Env)
}

func (e *SourceExistsError) Is(target error) bool { return target == ErrSourceExists }

// ErrParentValues: the profile holds values a parent chose and the person
// has not accepted them (see ParentValuesError and ParentSourceError).
var ErrParentValues = errors.New("the profile holds values your parent chose that were not accepted")

// ParentValuesError: SetSource would adopt or replace a config-server source
// a parent set while the profile is still marked as written by the parent.
//
// C0 contract: the type and its text; SetSource returns it from wp-cfglocal.
type ParentValuesError struct {
	Profile string
}

func (e *ParentValuesError) Error() string {
	return fmt.Sprintf("%s holds values your parent chose; review them with `envmgr profile show %s --reveal` and accept them with `envmgr config accept %s` first", e.Profile, e.Profile, e.Profile)
}

func (e *ParentValuesError) Is(target error) bool { return target == ErrParentValues }

// SourceOptions tune SetSource.
type SourceOptions struct {
	// Force replaces an existing source (`profile add --force`).
	Force bool
	// KeepSame: an existing source equal to the new one is not an error and
	// nothing is written (a re-run of the wizard). Without it an equal
	// source is refused like any other, as `profile add` does.
	KeepSame bool
	// Check, when set, runs under the lock before the write, with the
	// profile as it is on disk (see SourceUnchanged).
	Check Precondition
}

// SourceUnchanged allows a SetSource only while the profile's source is
// still expect (nil: it has none), as it was when the person confirmed;
// otherwise ErrChanged.
func SourceUnchanged(expect *profile.Source) Precondition {
	return func(current profile.Profile, _ bool) error {
		switch {
		case expect == nil && current.Source == nil:
			return nil
		case expect != nil && current.Source != nil && *expect == *current.Source:
			return nil
		}
		return ErrChanged
	}
}

// SetSource points the profile (created when missing) at src as one
// read-modify-write under the store lock, so literals and secret references
// written meanwhile are kept. An existing source gives a *SourceExistsError
// unless opts allow it. It returns the profile as saved (or as found, when
// KeepSame wrote nothing). The API key is never part of a profile.
func SetSource(store *profile.Store, name string, src profile.Source, opts SourceOptions) (profile.Profile, error) {
	var saved profile.Profile
	err := store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		found := err == nil
		if opts.Check != nil && (found || errors.Is(err, profile.ErrNotFound)) {
			cur := p
			if !found {
				cur = profile.Profile{Name: name}
			}
			if err := opts.Check(cur, found); err != nil {
				return err
			}
		}
		switch {
		case errors.Is(err, profile.ErrNotFound):
			p = profile.Profile{Name: name, Vars: map[string]string{}}
		case err != nil:
			return err
		case p.Source != nil && opts.KeepSame && *p.Source == src:
			saved = p
			return nil
		case p.Source != nil && !opts.Force:
			return &SourceExistsError{Profile: name, Current: *p.Source}
		}
		p.Source = &src
		saved = p
		return l.Save(p)
	})
	return saved, err
}

// VerifySource fetches the remote part of p once (secret references are not
// read), which also primes the offline cache, and returns how many variables
// the remote ones and p's literals make together. Notices of the resolver
// (an offline cache in use, for example) go to warn.
func VerifySource(ctx context.Context, store *profile.Store, p profile.Profile, warn io.Writer) (int, error) {
	return VerifyWith(ctx, resolve.ForStore(store, warn), p)
}

// VerifyWith is VerifySource with a resolver the caller configured (its key
// lookup, for example: the setup wizard passes its own, bounded one). r
// should cache under the store's directory (resolve.ForStore).
func VerifyWith(ctx context.Context, r *resolve.Resolver, p profile.Profile) (int, error) {
	remote, err := r.Remote(ctx, p)
	if err != nil {
		return 0, err
	}
	return MergedCount(remote, p.Vars), nil
}

// MergedCount is how many variables the remote ones and the local literals
// make together (a local literal overrides the remote one of the same name).
func MergedCount(remote, local map[string]string) int {
	n := len(local)
	for k := range remote {
		if _, overridden := local[k]; !overridden {
			n++
		}
	}
	return n
}
