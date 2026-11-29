package secrets

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// Production limits. NeverPrompt reads must fail fast (prompt hook, TUI); an
// Interactive read waits for the user to type a passphrase.
const (
	defaultNeverPromptCommandLimit = 10 * time.Second
	defaultNeverPromptBatchLimit   = 15 * time.Second
	defaultInteractiveCommandLimit = 120 * time.Second
	// How long Wait keeps reading output after gopass exits, in case a process
	// it started still holds the pipes.
	defaultWaitDelay = 2 * time.Second
)

// Gopass reads secrets through the gopass CLI (1.17.0 or newer). It never
// writes, syncs or decrypts anything it was not asked for. The executable and
// the store are chosen by Options.Env only. On Windows that environment must
// be complete (SystemRoot and the like), as the caller's process environment
// is not added.
type Gopass struct {
	neverPromptCommandLimit time.Duration
	neverPromptBatchLimit   time.Duration
	interactiveCommandLimit time.Duration
	waitDelay               time.Duration
}

var _ Provider = (*Gopass)(nil)

// NewGopass returns the gopass provider with the production time limits.
func NewGopass() *Gopass {
	return &Gopass{
		neverPromptCommandLimit: defaultNeverPromptCommandLimit,
		neverPromptBatchLimit:   defaultNeverPromptBatchLimit,
		interactiveCommandLimit: defaultInteractiveCommandLimit,
		waitDelay:               defaultWaitDelay,
	}
}

// Name is profile.ProviderGopass.
func (g *Gopass) Name() string { return profile.ProviderGopass }

// Read resolves every reference, in variable-name order, one gopass call per
// distinct path and field. It is all or nothing: on error the map is nil and
// the error (a *Error or *RefError) never holds a value. An empty refs runs
// nothing.
func (g *Gopass) Read(ctx context.Context, refs map[string]profile.SecretRef, opts Options) (map[string]string, error) {
	if len(refs) == 0 {
		return map[string]string{}, nil
	}
	names, err := checkedNames(refs)
	if err != nil {
		return nil, err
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
	if err := missingRefs(names, refs, stored); err != nil {
		return nil, err
	}
	return b.readAll(names, refs)
}

// Missing returns the paths, in the given order and without repeats, that are
// not secrets in `gopass ls --flat`. It never decrypts anything. Use it to warn
// when a reference is saved.
func (g *Gopass) Missing(ctx context.Context, paths []string, opts Options) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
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
	var missing []string
	for _, path := range paths {
		if !stored[path] && !slices.Contains(missing, path) {
			missing = append(missing, path)
		}
	}
	return missing, nil
}

// checkedNames validates every reference before anything runs and returns the
// variable names sorted.
func checkedNames(refs map[string]profile.SecretRef) ([]string, error) {
	names := slices.Sorted(maps.Keys(refs))
	for _, name := range names {
		if err := checkRef(name, refs[name]); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func checkRef(name string, ref profile.SecretRef) error {
	if ref.Provider != profile.ProviderGopass {
		return newRefError(name, ref, ErrInvalidReference, fmt.Sprintf("provider %q is not gopass", ref.Provider), "fix the reference with envmgr secrets ref")
	}
	if err := ref.Validate(); err != nil {
		return newRefError(name, ref, ErrInvalidReference, err.Error(), "fix the reference with envmgr secrets ref")
	}
	return nil
}

func (g *Gopass) startBatch(ctx context.Context, opts Options) (*batch, error) {
	b, _, err := g.openBatch(ctx, opts)
	return b, err
}

// openBatch finds gopass and checks its version. The StoreInfo holds what was
// learned (executable, parsed version), also when err is not nil.
func (g *Gopass) openBatch(ctx context.Context, opts Options) (*batch, StoreInfo, error) {
	sentinel, err := newAgeSentinel()
	if err != nil {
		return nil, StoreInfo{}, newError(ErrStartFailed, "no random source: "+err.Error(), "")
	}
	env := childEnv(opts.Env, opts.Mode, opts.Stdin, sentinel)
	exe, found := execpath.Find(env, "gopass")
	if !found {
		return nil, StoreInfo{}, newError(ErrNotInstalled, "", "install gopass "+minimumVersion.String()+" or newer and put it on PATH")
	}
	info := StoreInfo{Executable: exe}
	b := g.newBatch(ctx, opts, exe, env)
	info.Version, err = b.checkVersion()
	if err != nil {
		b.finish()
		return nil, info, err
	}
	return b, info, nil
}

func (g *Gopass) newBatch(ctx context.Context, opts Options, exe string, env []string) *batch {
	b := &batch{exe: exe, env: env, opts: opts, waitDelay: g.waitDelay}
	if opts.WaitDelay > 0 {
		b.waitDelay = opts.WaitDelay
	}
	if opts.Mode == Interactive {
		b.commandLimit = g.interactiveCommandLimit
		b.ctx, b.cancel = context.WithCancel(ctx)
		return b
	}
	b.commandLimit = g.neverPromptCommandLimit
	b.batchLimit = g.neverPromptBatchLimit
	if opts.BatchLimit > 0 {
		b.lowerBudget(ctx, opts.BatchLimit)
	}
	b.ctx, b.cancel = context.WithTimeoutCause(ctx, b.batchLimit, errBatchLimit)
	return b
}

// lowerBudget applies Options.BatchLimit: it can only lower the budget, and a
// caller deadline that comes first becomes the budget.
func (b *batch) lowerBudget(ctx context.Context, limit time.Duration) {
	if limit < b.batchLimit {
		b.batchLimit = limit
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return
	}
	if left := time.Until(deadline); left <= b.batchLimit {
		// Rounded for the message; the caller's deadline still ends it.
		b.batchLimit = max(left, 0).Round(100 * time.Millisecond)
		b.callerDeadlineIsBudget = true
	}
}

// checkVersion returns the version gopass reported ("" when none could be
// read) and an error unless it is supported.
func (b *batch) checkVersion() (string, error) {
	const hint = "update gopass to 1.17.0 or newer"
	result, f := b.run([]string{"--version"}, false, maxListingBytes)
	if f != nil {
		return "", b.batchError(f)
	}
	if result.exitCode != 0 {
		return "", newError(ErrVersion, b.exitDetail(result), hint)
	}
	found, ok := parseVersion(string(result.stdout))
	if !ok {
		return "", newError(ErrVersion, "`gopass --version` printed no version envmgr understands", hint)
	}
	if !found.atLeast(minimumVersion) {
		return found.String(), newError(ErrVersion, "found "+found.String()+", need "+minimumVersion.String()+" or newer", hint)
	}
	return found.String(), nil
}

// listing returns the secrets of `gopass ls --flat`, one per line; folders are
// not lines.
func (b *batch) listing() (map[string]bool, error) {
	names, err := b.listingNames()
	if err != nil {
		return nil, err
	}
	stored := make(map[string]bool, len(names))
	for _, name := range names {
		stored[name] = true
	}
	return stored, nil
}

// listingNames returns the lines of `gopass ls --flat` in its order, without
// empty lines or repeats; never nil on success.
func (b *batch) listingNames() ([]string, error) {
	result, f := b.run([]string{"ls", "--flat"}, false, maxListingBytes)
	if f != nil {
		return nil, b.batchError(f)
	}
	if result.exitCode == 6 {
		return nil, newError(ErrNoStore, b.exitDetail(result), "set one up with `gopass setup`, or check GOPASS_HOMEDIR and PASSWORD_STORE_DIR")
	}
	if result.exitCode != 0 || result.stdoutTooLarge {
		detail := b.exitDetail(result)
		return nil, &Error{Cause: ErrReadFailed, Detail: detail, msg: compose("gopass could not list the store", detail, "run `gopass ls` to see why")}
	}
	names := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(result.stdout), "\n") {
		name := strings.TrimSuffix(line, "\r")
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, nil
}

const (
	missingHint  = "check it with `gopass ls` (exact spelling, \"/\" separators; a folder is not a secret) and fix the reference with envmgr secrets ref"
	missingHints = "check them with `gopass ls` (exact spelling, \"/\" separators; a folder is not a secret) and fix the references with envmgr secrets ref"
)

// missingRefs reports every reference whose path is not a secret: a *RefError
// for one, an *Error with Refs for several, nil for none.
func missingRefs(names []string, refs map[string]profile.SecretRef, stored map[string]bool) error {
	var missing []*RefError
	for _, name := range names {
		if ref := refs[name]; !stored[ref.Path] {
			missing = append(missing, newRefError(name, ref, ErrPathNotFound, "", missingHint))
		}
	}
	switch len(missing) {
	case 0:
		return nil
	case 1:
		return missing[0]
	default:
		return newMissingError(missing, missingHints)
	}
}

type readKey struct{ path, field string }

func (b *batch) readAll(names []string, refs map[string]profile.SecretRef) (map[string]string, error) {
	byKey := map[readKey]string{}
	values := make(map[string]string, len(names))
	for _, name := range names {
		ref := refs[name]
		key := readKey{ref.Path, ref.Field}
		value, alreadyRead := byKey[key]
		if !alreadyRead {
			read, err := b.show(name, ref)
			if err != nil {
				return nil, err
			}
			value = read
			byKey[key] = read
			b.readValues = append(b.readValues, read)
		}
		values[name] = value
	}
	return values, nil
}

func (b *batch) show(name string, ref profile.SecretRef) (string, error) {
	interactive := b.opts.Mode == Interactive
	result, f := b.run(showArgs(ref), interactive, maxValueBytes)
	if f != nil {
		refErr := newRefError(name, ref, f.cause, f.detail, b.hintFor(f.cause))
		refErr.promptMayHelp = b.promptMayHelp(f.cause)
		return "", refErr
	}
	if result.exitCode != 0 {
		return "", classifyShow(result.stderr, result.exitCode, ref, interactive).refError(name, ref)
	}
	if reason := unusableReason(result, ref); reason != "" {
		return "", newRefError(name, ref, ErrUnusableValue, reason, "")
	}
	return string(result.stdout), nil
}

func showArgs(ref profile.SecretRef) []string {
	args := []string{"show", "--nosync", "--nofuzzysearch", "--alsoclip=false"}
	if ref.Field == "" {
		return append(args, "-o", "--", ref.Path)
	}
	return append(args, "--", ref.Path, ref.Field)
}

func unusableReason(result commandResult, ref profile.SecretRef) string {
	switch {
	case result.stdoutTooLarge:
		return "it is larger than 1 MiB"
	case bytes.IndexByte(result.stdout, 0) >= 0:
		return "it contains a NUL byte"
	case ref.Field == "" && bytes.IndexByte(result.stdout, '\n') >= 0:
		return "the password line contains a newline; reference a field instead"
	default:
		return ""
	}
}

// exitDetail is the exit code and a short sanitised stderr line, for the
// commands that never decrypt (--version, ls). A failed show never uses it
// (classifyShow).
func (b *batch) exitDetail(result commandResult) string {
	detail := fmt.Sprintf("exit code %d", result.exitCode)
	summary := summarizeStderr(result.stderr, b.readValues)
	if summary == "" {
		return detail
	}
	return detail + ", gopass said: " + summary
}

// batchError is a command of the batch that did not run to an exit code.
func (b *batch) batchError(f *failure) *Error {
	err := newError(f.cause, f.detail, b.hintFor(f.cause))
	err.promptMayHelp = b.promptMayHelp(f.cause)
	return err
}

// promptMayHelp: only the never-prompt time budget goes away in a terminal
// (Interactive reads have none).
func (b *batch) promptMayHelp(cause error) bool {
	return b.opts.Mode != Interactive && cause == ErrBatchBudget
}

// hintFor is the next step for a command that did not run to an exit code. It
// names no envmgr command: callers add the one that fits (PromptMayHelp).
func (b *batch) hintFor(cause error) string {
	interactive := b.opts.Mode == Interactive
	switch {
	case cause == ErrTimeout && interactive:
		return "try again, and check gpg-agent and pinentry"
	case cause == ErrTimeout:
		return "gpg-agent may be waiting on another passphrase prompt; answer or close it and try again"
	case cause == ErrBatchBudget:
		return "many age references without a running age agent can exceed it (each such read takes about half a second); enable the age agent (age.agent-enabled)"
	case cause == ErrStartFailed:
		return "check the gopass installation"
	default:
		return ""
	}
}
