package secrets

import (
	"context"
	"errors"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// StoreInfo is what Probe learned about gopass and its store. It holds secret
// names only, never a value.
type StoreInfo struct {
	// Executable is the gopass that was found ("" when none).
	Executable string
	// Version is the version gopass reported, such as "1.17.4"; "" when it
	// could not be read or parsed (possibly an unrelated program).
	Version string
	// Paths are the lines of `gopass ls --flat` in its order: the secret
	// names, not folders. Non-nil only when Probe succeeded.
	Paths []string
}

// Probe runs `gopass --version` and `gopass ls --flat`; it never decrypts. The
// error matches ErrNotInstalled, ErrVersion, ErrNoStore or ErrReadFailed (or,
// when a command did not finish, ErrTimeout, ErrBatchBudget, ErrStartFailed or
// a context error). StoreInfo holds what was learned before the failure:
// Executable once gopass was found, Version once it was parsed (so ErrVersion
// with Version "" means the version could not be read, and with a Version that
// it is too old). Mode, Env and the limits of opts apply as for Read.
func (g *Gopass) Probe(ctx context.Context, opts Options) (StoreInfo, error) {
	b, info, err := g.openBatch(ctx, opts)
	if err != nil {
		return info, err
	}
	defer b.finish()
	names, err := b.listingNames()
	if err != nil {
		return info, err
	}
	info.Paths = names
	return info, nil
}

// NamedRef is one reference for Verify. ID is the caller's name for it; it
// names the reference in error messages the way a variable name does in Read.
type NamedRef struct {
	ID  string
	Ref profile.SecretRef
}

// VerifyResult is the outcome of one NamedRef. Err nil means readable. It has
// no value field: the value is thrown away as soon as it was read (Go cannot
// reliably wipe a string from memory).
type VerifyResult struct {
	ID  string
	Err error
}

// Verify reads each reference on its own and discards the value, so one
// failure does not stop the rest. It runs one version check and one listing
// per call; a path missing from the listing fails with ErrPathNotFound without
// a read, an invalid reference with ErrInvalidReference; the same path and
// field is read once and its result is given to every reference using it.
// After the never-prompt budget, the remaining references get ErrBatchBudget
// without a read. Per-reference errors are *RefError with Var set to the ID
// and never hold a value.
//
// Results are in the order of refs, one per reference. The error is not nil
// only when nothing could be read at all (gopass missing, version, store,
// listing; the results are nil then), or when ctx was cancelled: then the
// results are those finished before (a prefix of refs; the others were not
// tested) and the error is ctx.Err(). An empty refs runs nothing.
func (g *Gopass) Verify(ctx context.Context, refs []NamedRef, opts Options) ([]VerifyResult, error) {
	if len(refs) == 0 {
		return []VerifyResult{}, nil
	}
	b, err := g.startBatch(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer b.finish()
	stored, err := b.listing()
	if err != nil {
		return nil, err
	}
	results := make([]VerifyResult, 0, len(refs))
	done := map[readKey]error{}
	for _, r := range refs {
		if b.stopped(ctx) {
			return results, ctx.Err()
		}
		err := b.verifyOne(r, stored, done)
		if err != nil && b.stopped(ctx) {
			// Interrupted by the cancel: not tested.
			return results, ctx.Err()
		}
		results = append(results, VerifyResult{ID: r.ID, Err: err})
	}
	return results, nil
}

// stopped: the caller's ctx ended, and not only because its deadline is the
// budget (then the remaining references get ErrBatchBudget instead).
func (b *batch) stopped(ctx context.Context) bool {
	return ctx.Err() != nil && !b.callerBudgetOver(ctx)
}

func (b *batch) verifyOne(r NamedRef, stored map[string]bool, done map[readKey]error) error {
	if err := checkRef(r.ID, r.Ref); err != nil {
		return err
	}
	if !stored[r.Ref.Path] {
		return newRefError(r.ID, r.Ref, ErrPathNotFound, "", missingHint)
	}
	key := readKey{r.Ref.Path, r.Ref.Field}
	if err, read := done[key]; read {
		return renamed(err, r.ID)
	}
	// The value is dropped here and never kept (not even in readValues: no
	// command whose stderr is summarised runs after the reads).
	_, err := b.show(r.ID, r.Ref)
	done[key] = err
	return err
}

// renamed gives an earlier result of the same path and field to another ID.
func renamed(err error, id string) error {
	var refErr *RefError
	if errors.As(err, &refErr) {
		return refErr.forVar(id)
	}
	return err
}
