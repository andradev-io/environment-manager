package secretcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// ListState says whether a reference's path is a secret in the store.
type ListState int

const (
	// ListUnknown: not checked (gopass not Ready, or not reached).
	ListUnknown ListState = iota
	// Listed: the path is a line of `gopass ls --flat`.
	Listed
	// Missing: the path is not a secret (absent, or a folder).
	Missing
)

func (s ListState) String() string {
	switch s {
	case Listed:
		return "listed"
	case Missing:
		return "missing"
	default:
		return "unknown"
	}
}

// DecryptState says whether a reference was read.
type DecryptState int

const (
	// NotTested: no read was tried (Decrypt false, the path is missing, or
	// the check was cancelled first).
	NotTested DecryptState = iota
	// Readable: gopass returned a usable value, which was thrown away.
	Readable
	// Unreadable: the read failed; Reference.Err says why.
	Unreadable
)

func (s DecryptState) String() string {
	switch s {
	case Readable:
		return "readable"
	case Unreadable:
		return "unreadable"
	default:
		return "not tested"
	}
}

// Reference is one secret reference of one profile and what was found out
// about it.
type Reference struct {
	Profile, Var string
	Ref          profile.SecretRef
	Listing      ListState
	Decrypt      DecryptState
	// Err is why the reference is Missing or Unreadable. It never holds a
	// value (a failed read is a fixed envmgr message; gopass's stderr of a
	// read is never quoted). Use secrets.PromptMayHelp on it to tell whether
	// a read in a terminal could succeed.
	Err error
}

// Problem is a profile that cannot be loaded (bad JSON, a damaged marker, an
// invalid reference: Store.Get validates the whole profile). Its references
// are unknown.
type Problem struct {
	Profile string
	Err     error
}

// References lists every secret reference of every profile in the store, in
// profile then variable order, and the profiles that cannot be loaded. It
// runs no gopass. The error is for a store that cannot be enumerated.
func References(store *profile.Store) ([]Reference, []Problem, error) {
	_, refs, problems, err := load(store)
	return refs, problems, err
}

// load returns the profile names, their references and their problems.
func load(store *profile.Store) ([]string, []Reference, []Problem, error) {
	if store == nil {
		return nil, nil, nil, errors.New("no profile store")
	}
	names, err := store.List()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("listing the profiles: %w", err)
	}
	refs := []Reference{}
	problems := []Problem{}
	for _, name := range names {
		p, err := store.Get(name)
		if errors.Is(err, profile.ErrNotFound) {
			continue // deleted since the listing
		}
		if err != nil {
			problems = append(problems, Problem{Profile: name, Err: err})
			continue
		}
		for _, v := range slices.Sorted(maps.Keys(p.Secrets)) {
			refs = append(refs, Reference{Profile: name, Var: v, Ref: p.Secrets[v]})
		}
	}
	return names, refs, problems, nil
}

// CheckOptions narrow and extend Check.
type CheckOptions struct {
	// Profiles limits the check to these profiles; empty means all. An
	// unknown name is an error, before gopass runs.
	Profiles []string
	// Decrypt also reads every listed reference (secrets.Gopass.Verify) and
	// throws the values away. False never runs `gopass show`.
	Decrypt bool
	// Mode of the reads; the zero value is secrets.NeverPrompt. Interactive
	// lets gopass prompt on Stdin and Stderr (the terminal), and gopass's own
	// messages then go to Stderr.
	Mode   secrets.Mode
	Stdin  *os.File
	Stderr io.Writer
}

// Report is the result of Check. It holds no secret value.
type Report struct {
	Status     StoreStatus
	References []Reference
	Problems   []Problem
}

// OK reports whether everything is fine: gopass is Ready, every profile
// loads, every reference is Listed and none is Unreadable.
func (r Report) OK() bool {
	if r.Status.State != Ready || len(r.Problems) > 0 {
		return false
	}
	for _, ref := range r.References {
		if ref.Listing != Listed || ref.Decrypt == Unreadable || ref.Err != nil {
			return false
		}
	}
	return true
}

// Check runs one version check and listing (Report.Status), so a caller that
// needs the status and the listing calls only Check, and marks each reference
// Listed or Missing. With Decrypt it then reads the listed references (one
// more version check and listing, inside Verify). If gopass is not Ready, the
// references come back ListUnknown and the error is nil. Profiles with
// problems never stop the others.
//
// The error is for: the store cannot be enumerated, an unknown name in
// Profiles (errors.Is profile.ErrNotFound; the Report is empty), or ctx ended
// (errors.Is context.Canceled, or context.DeadlineExceeded for a deadline;
// the Report holds what was done, the rest stays ListUnknown or NotTested).
// Ctrl-C (and SIGTERM, SIGHUP on Unix) while gopass runs cancels it the same
// way and stops gopass.
func Check(ctx context.Context, e Env, store *profile.Store, o CheckOptions) (Report, error) {
	names, refs, problems, err := load(store)
	if err != nil {
		return Report{}, err
	}
	if len(o.Profiles) > 0 {
		refs, problems, err = narrow(names, refs, problems, o.Profiles)
		if err != nil {
			return Report{}, err
		}
	}
	report := Report{References: refs, Problems: problems}
	ctx, stop := secrets.WithCancelSignals(ctx)
	defer stop()
	g := e.gopass()
	info, err := g.Probe(ctx, e.options(secrets.NeverPrompt, nil, nil))
	report.Status = statusFrom(info, err)
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	if report.Status.State != Ready {
		return report, nil
	}
	markListing(report.References, info.Paths)
	if !o.Decrypt {
		return report, nil
	}
	return report, decrypt(ctx, g, e.options(o.Mode, o.Stdin, o.Stderr), report.References)
}

// narrow keeps the references and problems of the named profiles.
func narrow(names []string, refs []Reference, problems []Problem, wanted []string) ([]Reference, []Problem, error) {
	for _, name := range wanted {
		if !slices.Contains(names, name) {
			return nil, nil, fmt.Errorf("profile %q: %w", name, profile.ErrNotFound)
		}
	}
	keptRefs := []Reference{}
	for _, r := range refs {
		if slices.Contains(wanted, r.Profile) {
			keptRefs = append(keptRefs, r)
		}
	}
	keptProblems := []Problem{}
	for _, p := range problems {
		if slices.Contains(wanted, p.Profile) {
			keptProblems = append(keptProblems, p)
		}
	}
	return keptRefs, keptProblems, nil
}

const missingHint = "check it with `gopass ls` (exact spelling, \"/\" separators; a folder is not a secret) and fix the reference with envmgr secrets ref"

func markListing(refs []Reference, paths []string) {
	listed := make(map[string]bool, len(paths))
	for _, p := range paths {
		listed[p] = true
	}
	for i := range refs {
		r := &refs[i]
		if listed[r.Ref.Path] {
			r.Listing = Listed
			continue
		}
		r.Listing = Missing
		r.Err = fmt.Errorf("%s (%s): %w; %s", r.Var, r.Ref.Describe(), secrets.ErrPathNotFound, missingHint)
	}
}

// decrypt reads the listed references and records each result.
func decrypt(ctx context.Context, g Gopass, opts secrets.Options, refs []Reference) error {
	var named []secrets.NamedRef
	var at []int
	for i, r := range refs {
		if r.Listing == Listed {
			named = append(named, secrets.NamedRef{ID: r.Var, Ref: r.Ref})
			at = append(at, i)
		}
	}
	if len(named) == 0 {
		return nil
	}
	results, err := g.Verify(ctx, named, opts)
	for k, res := range results {
		if k < len(at) {
			record(&refs[at[k]], res.Err)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && len(results) == 0 {
		// Nothing could be read at all (gopass gone, timeout, store).
		for _, i := range at {
			refs[i].Decrypt = Unreadable
			refs[i].Err = err
		}
	}
	return nil
}

func record(r *Reference, err error) {
	switch {
	case err == nil:
		r.Decrypt = Readable
		r.Err = nil
	case errors.Is(err, secrets.ErrPathNotFound):
		// Gone between the two listings.
		r.Listing = Missing
		r.Err = err
	default:
		r.Decrypt = Unreadable
		r.Err = err
	}
}
