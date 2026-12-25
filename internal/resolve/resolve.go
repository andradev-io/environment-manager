// Package resolve turns a stored profile into the profile that is applied: a
// profile with a config-server source gets its remote variables fetched (or
// read from the offline cache) and merged under its local variables, and a
// profile with secret references gets their values read from the provider.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Resolver fetches remote variables and reads secret references. The zero
// value uses the real client, credential store, the default store directory
// for the cache, and gopass in never-prompt mode.
type Resolver struct {
	Client *configsrc.Client
	Cache  configsrc.Cache
	// KeyContext looks up the API key and should give up when ctx ends; it
	// wins over Key. When both are nil, configsrc.FindKeyContext is used.
	KeyContext func(ctx context.Context, server, app, env string) (key, from string, err error)
	// Key looks up the API key without a context (a stub, or an adapter that
	// captured one). Resolve and Remote still stop waiting when their ctx
	// ends: the lookup then runs on in a goroutine that is abandoned.
	Key func(server, app, env string) (key, from string, err error)
	// KeyScopedContext looks up the API key of a source the person set and
	// reports which lookup answered (configsrc.ScopeEnv, ScopeApp,
	// ScopeServer); it wins over KeyContext and Key. Never consulted for a
	// source a parent set. Only with it, or with no hook at all, does Remote
	// record the observed key state (Key and KeyContext give no scope).
	KeyScopedContext func(ctx context.Context, server, app, env string) (key, from, scope string, err error)
	// AppKeyContext replaces configsrc.FindAppKeyContext (tests): the only
	// lookup of a source a parent set, which reads the key stored for exactly
	// its server, app and env. KeyScopedContext, KeyContext and Key are never
	// consulted for such a source.
	AppKeyContext func(ctx context.Context, server, app, env string) (key, from string, err error)
	// Warn receives non-fatal notices (stale cache, skipped keys); may be nil.
	Warn io.Writer
	Now  func() time.Time

	// Secrets reads the secret references; nil means gopass. It runs only for
	// a profile that has references.
	Secrets secrets.Provider
	// Mode says whether the provider may prompt; the zero value is
	// secrets.NeverPrompt.
	Mode secrets.Mode
	// Environ is the environment the provider starts from ("NAME=value"); nil
	// means the current process environment. The active envmgr profile is
	// always undone first (shell.CleanEnviron).
	Environ []string
	// Stdin and Stderr are the terminal the provider prompts on (Interactive
	// mode only).
	Stdin  *os.File
	Stderr io.Writer
	// WaitDelay is passed to the provider (secrets.Options.WaitDelay): how
	// long a killed gopass's pipes are still read. 0 keeps its default.
	WaitDelay time.Duration
}

// ErrNotAccepted: a profile with a config-server source a parent set is
// still marked as written by the parent (RemoteWritten), so it fetches
// nothing until the person runs `envmgr config accept <profile>`.
var ErrNotAccepted = errors.New("the config-server source and values set by your parent were not accepted")

// notAcceptedError is the acceptance error of a parent-set source
// (errors.Is ErrNotAccepted).
type notAcceptedError struct{ profile string }

func (e *notAcceptedError) Error() string {
	return fmt.Sprintf("profile %q: its config-server source and its values were set by your parent; review them with \"envmgr profile show %s --reveal\", then run \"envmgr config accept %s\" to let it fetch (asked again after every change your parent makes to it)", e.profile, e.profile, e.profile)
}

func (e *notAcceptedError) Is(target error) bool { return target == ErrNotAccepted }

// parentKeyError is the key error of a parent-set source whose exact-account
// gate is closed or whose key was not found (errors.Is configsrc.ErrNoKey).
// The server stands in prose only, never inside the command.
type parentKeyError struct {
	profile string
	src     profile.Source
}

func (e *parentKeyError) Error() string {
	return fmt.Sprintf("profile %q: its config-server source was set by your parent; such a source uses only a key stored for exactly %s/%s on %s (never a server-wide key or $%s); check that you trust that server, then run \"envmgr config login --profile %s\"",
		e.profile, e.src.App, e.src.Env, prompt.Printable(e.src.Server), configsrc.EnvAPIKey, e.profile)
}

func (e *parentKeyError) Unwrap() error { return configsrc.ErrNoKey }

// ErrParentServer: a source a parent set names a server URL that fails the
// attach rule (a hand-edited profile file); nothing is read or fetched.
var ErrParentServer = errors.New("the config-server source set by your parent has a server URL envmgr does not accept")

// parentServerError is the server-rule error of a parent-set source
// (errors.Is ErrParentServer).
type parentServerError struct{ profile string }

func (e *parentServerError) Error() string {
	return fmt.Sprintf("profile %q: its config-server source was set by your parent with a server URL envmgr does not accept; remove it with \"envmgr config detach %s\"", e.profile, e.profile)
}

func (e *parentServerError) Is(target error) bool { return target == ErrParentServer }

// personKeyError is the no-key error of a source the person set
// (errors.Is configsrc.ErrNoKey). The server stands in prose only.
type personKeyError struct {
	profile string
	src     profile.Source
}

func (e *personKeyError) Error() string {
	return fmt.Sprintf("profile %q: no API key for %s/%s on %s; run \"envmgr config login --profile %s\" (or set $%s)",
		e.profile, e.src.App, e.src.Env, prompt.Printable(e.src.Server), e.profile, configsrc.EnvAPIKey)
}

func (e *personKeyError) Unwrap() error { return configsrc.ErrNoKey }

// statusLoginWait is how long the parent-set path waits to clear a login
// record whose key is gone (as config logout does).
const statusLoginWait = 2 * time.Second

// SecretsError is a failure to read a profile's secret references. Err never
// holds a secret value. Hint, when set, is the caller's next step (see
// WithTerminalHint).
type SecretsError struct {
	Profile string
	Err     error
	Hint    string
}

func (e *SecretsError) Error() string {
	if e.Hint == "" {
		return fmt.Sprintf("profile %q: %v", e.Profile, e.Err)
	}
	return fmt.Sprintf("profile %q: %v; %s", e.Profile, e.Err, e.Hint)
}

func (e *SecretsError) Unwrap() error { return e.Err }

// WithTerminalHint adds "run <cmdline> in a terminal" to err when it is a
// SecretsError that a read where gopass may prompt could fix
// (secrets.PromptMayHelp); any other err is returned unchanged. cmdline is
// the command of the caller (use, run, follow).
func WithTerminalHint(err error, cmdline string) error {
	var se *SecretsError
	if !errors.As(err, &se) || !secrets.PromptMayHelp(se.Err) {
		return err
	}
	hinted := *se
	hinted.Hint = "run `" + cmdline + "` in a terminal so gopass can ask"
	return &hinted
}

// ForStore builds a Resolver that caches under the store's directory.
func ForStore(s *profile.Store, warn io.Writer) *Resolver {
	return &Resolver{Cache: configsrc.Cache{Dir: s.Dir}, Warn: warn}
}

// TerminalMode is secrets.Interactive when f is a terminal (a console, or the
// Cygwin/MSYS pty of Git Bash and mintty), else secrets.NeverPrompt.
func TerminalMode(f *os.File) secrets.Mode {
	if f != nil && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())) {
		return secrets.Interactive
	}
	return secrets.NeverPrompt
}

// Prompting sets r up so the provider may prompt on the command's terminal:
// the mode is mode(in) (use TerminalMode), with in and errOut as the
// terminal. in is an *os.File in production; any other reader counts as nil.
func (r *Resolver) Prompting(mode func(*os.File) secrets.Mode, in io.Reader, errOut io.Writer) *Resolver {
	f, _ := in.(*os.File)
	r.Mode, r.Stdin, r.Stderr = mode(f), f, errOut
	return r
}

func (r *Resolver) warnf(format string, a ...any) {
	if r.Warn != nil {
		fmt.Fprintf(r.Warn, "envmgr: warning: "+format+"\n", a...)
	}
}

// Resolve returns the profile to apply: remote variables are the base, the
// profile's literals and secret references override them, and references
// are read only after the remote fetch succeeded. The result is made with
// Profile.Resolved (Save refuses it). A profile without source and without
// references is returned unchanged. All or nothing: on error the profile is
// empty, so callers print nothing on stdout.
//
// ctx bounds everything, the API key lookup included (also a Key that
// ignores contexts). With a deadline on ctx, the config-server part (key
// lookup and fetch) gets at most half of the time left, so that falling back
// to the offline cache still leaves time for the secrets, and the secrets
// read gets the rest as its budget: running out fails with
// secrets.ErrBatchBudget in never-prompt mode.
func (r *Resolver) Resolve(ctx context.Context, p profile.Profile) (profile.Profile, error) {
	if p.Source == nil && !p.HasSecrets() {
		return p, nil
	}
	remote, err := r.remoteWithin(ctx, p)
	if err != nil {
		return profile.Profile{}, err
	}
	if err := ctx.Err(); err != nil {
		// Ended during the fetch: a cache fallback must not hide that.
		return profile.Profile{}, fmt.Errorf("profile %q: %w", p.Name, err)
	}
	values, err := r.readSecrets(ctx, p)
	if err != nil {
		return profile.Profile{}, err
	}
	base := p
	base.Vars = mergeRemote(remote, p)
	return base.Resolved(values).WithRevision(p.Revision()), nil
}

// remoteWithin is Remote with at most half of ctx's remaining time.
func (r *Resolver) remoteWithin(ctx context.Context, p profile.Profile) (map[string]string, error) {
	if p.Source == nil {
		return nil, nil
	}
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Now().Add(time.Until(deadline)/2))
		defer cancel()
	}
	return r.Remote(ctx, p)
}

// Remote returns the profile's config-server variables (nil without a
// source). A fresh fetch updates the offline cache; when the server is
// unavailable the cached copy is used unless it is older than
// configsrc.CacheMaxAge or over the limits. It never reads secrets. A key lookup
// that fails, or does not answer before ctx ends, is an error: the cache is
// not served then.
//
// A source the person set looks its key up in today's order
// ($ENVMGR_CONFIG_API_KEY, the app/env key, the server-wide key). A source a
// parent set (SourceFromParent) fetches only when its server passes the
// attach rule, the profile was accepted (not RemoteWritten), the person
// saved a key for exactly its server, app and env (configsrc.LoginRecorded)
// and that key is found; before its key lookup it writes no status.
//
// Bookkeeping (best effort, never failing the activation): the observed key
// state and the fetch result go to the status entry of the source's account
// under r.Cache.Dir; an empty Cache.Dir records nothing (and keeps the gate
// of a parent-set source closed). A cancelled lookup or fetch records
// nothing.
func (r *Resolver) Remote(ctx context.Context, p profile.Profile) (map[string]string, error) {
	if p.Source == nil {
		return nil, nil
	}
	k, err := r.LookupKey(ctx, p)
	if err != nil {
		return nil, err
	}
	return r.fetch(ctx, p, *p.Source, k.Key)
}

// KeyResult is the key LookupKey found for a profile's source.
type KeyResult struct {
	// Key is the API key; never print or log it.
	Key string
	// Scope is the lookup that answered: configsrc.ScopeEnv, ScopeApp or
	// ScopeServer; "" when a Key or KeyContext hook gave none. A parent-set
	// source always answers ScopeApp.
	Scope string
}

// LookupKey is the key part of Remote, with the same rules and the same
// bookkeeping, for a caller that makes its own request (`envmgr config
// status`) and then reports the outcome with RecordFetch. p must have a
// source.
//
// A source the person set: $ENVMGR_CONFIG_API_KEY (only for a trusted
// server), the app/env key, the server-wide key; the observed key state is
// recorded (missing for configsrc.ErrNoKey and configsrc.ErrEnvKeyUntrusted)
// and a failed lookup records its code as the fetch result.
//
// A source a parent set: the server rule (ErrParentServer), the acceptance
// (ErrNotAccepted) and the exact-account gate (an error matching
// configsrc.ErrNoKey) first, with no status read or write and no
// credential-store read; then only the key stored for exactly that account
// (a key removed by hand clears the login record and records no_key).
func (r *Resolver) LookupKey(ctx context.Context, p profile.Profile) (KeyResult, error) {
	if p.Source == nil {
		return KeyResult{}, fmt.Errorf("profile %q has no config-server source", p.Name)
	}
	if p.SourceFromParent {
		return r.keyParent(ctx, p)
	}
	return r.keyPerson(ctx, p)
}

// RecordFetch records the result of a request made with a key from
// LookupKey: ferr nil is a success, any other error its configsrc.ErrorCode;
// a cancellation records nothing. Best effort, as in Remote.
func (r *Resolver) RecordFetch(src profile.Source, ferr error) {
	if ferr == nil {
		r.recordFetch(src, "")
		return
	}
	if code := configsrc.ErrorCode(ferr); code != "" {
		r.recordFetch(src, code)
	}
}

// keyPerson is LookupKey for a source the person set.
func (r *Resolver) keyPerson(ctx context.Context, p profile.Profile) (KeyResult, error) {
	src := *p.Source
	key, scope, scoped, err := r.findKey(ctx, src)
	if scoped {
		switch {
		case err == nil && scope == configsrc.ScopeEnv:
			r.recordKey(src, configsrc.KeyEnv, "")
		case err == nil:
			r.recordKey(src, configsrc.KeyStored, scope)
		case errors.Is(err, configsrc.ErrNoKey), errors.Is(err, configsrc.ErrEnvKeyUntrusted):
			r.recordKey(src, configsrc.KeyMissing, "")
		}
	}
	if err != nil {
		if code := configsrc.LookupErrorCode(err); code != "" {
			r.recordFetch(src, code)
		}
		if errors.Is(err, configsrc.ErrNoKey) {
			return KeyResult{}, &personKeyError{profile: p.Name, src: src}
		}
		return KeyResult{}, fmt.Errorf("profile %q: %w", p.Name, err)
	}
	return KeyResult{Key: key, Scope: scope}, nil
}

// keyParent is LookupKey for a source a parent set (4.5 of the phase G
// note): the server rule, the acceptance and the exact-account gate first,
// with no status read or write and no credential-store read; then only the
// key stored for exactly that account.
func (r *Resolver) keyParent(ctx context.Context, p profile.Profile) (KeyResult, error) {
	src := *p.Source
	if configsrc.ValidAttachServer(src.Server) != nil {
		return KeyResult{}, &parentServerError{profile: p.Name}
	}
	if p.RemoteWritten {
		return KeyResult{}, &notAcceptedError{profile: p.Name}
	}
	dir := r.Cache.Dir
	if dir == "" || !configsrc.LoginRecorded(dir, src.Server, src.App, src.Env) {
		return KeyResult{}, &parentKeyError{profile: p.Name, src: src}
	}
	key, _, err := r.findAppKey(ctx, src)
	switch {
	case errors.Is(err, configsrc.ErrNoKey):
		// Removed by hand: the gate closes until the next save.
		_ = configsrc.ClearLogin(dir, src.Server, src.App, src.Env, r.now(), statusLoginWait)
		r.recordFetch(src, "no_key")
		return KeyResult{}, &parentKeyError{profile: p.Name, src: src}
	case err != nil:
		if code := configsrc.LookupErrorCode(err); code != "" {
			r.recordFetch(src, code)
		}
		return KeyResult{}, fmt.Errorf("profile %q: %w", p.Name, err)
	}
	r.recordKey(src, configsrc.KeyStored, configsrc.ScopeApp)
	return KeyResult{Key: key, Scope: configsrc.ScopeApp}, nil
}

// fetch asks the server with key, updates the cache, serves it when the
// server is unavailable, and records the outcome.
func (r *Resolver) fetch(ctx context.Context, p profile.Profile, src profile.Source, key string) (map[string]string, error) {
	res, ferr := r.Client.Fetch(ctx, src.Server, src.App, src.Env, key)
	if ferr == nil {
		r.recordFetch(src, "")
		for _, k := range res.Skipped {
			r.warnf("config server key %q is not a valid variable name, uses the ENVMGR_ prefix or is a variable a server may not set (PATH, LD_*, shell start-up...): skipped; set it in the profile itself if you need it", k)
		}
		if err := r.Cache.Put(src.Server, src.App, src.Env, res.Vars, r.now()); err != nil {
			r.warnf("could not update the offline cache: %v", err)
		}
		return res.Vars, nil
	}
	// A cancelled fetch (code "") records nothing: never a success.
	r.RecordFetch(src, ferr)
	var un *configsrc.Unavailable
	if !errors.As(ferr, &un) {
		if errors.Is(ferr, configsrc.ErrAuth) {
			return nil, fmt.Errorf("profile %q: %w; run \"envmgr config login --profile %s\" to store another key", p.Name, ferr, p.Name)
		}
		return nil, fmt.Errorf("profile %q: %w", p.Name, ferr)
	}
	return r.fromCache(p.Name, src, ferr)
}

// fromCache answers an unavailable server from the offline cache: the copy is
// checked like a live answer (Cache.Load) and must not be older than
// configsrc.CacheMaxAge. Every refusal returns ferr with a note.
func (r *Resolver) fromCache(name string, src profile.Source, ferr error) (map[string]string, error) {
	cached, err := r.Cache.Load(src.Server, src.App, src.Env)
	if errors.Is(err, configsrc.ErrNoCache) {
		return nil, fmt.Errorf("profile %q: %w (and there is no cached copy to fall back on)", name, ferr)
	}
	if err != nil {
		return nil, fmt.Errorf("profile %q: %w (and the cached copy of %s/%s cannot be used: %v)", name, ferr, src.App, src.Env, err)
	}
	if len(cached.Dropped) > 0 {
		r.warnf("the cached copy of %s/%s holds %d variable(s) a config server may not set (invalid name, ENVMGR_ prefix, or PATH, LD_*, shell start-up...): %s: skipped",
			src.App, src.Env, len(cached.Dropped), strings.Join(cached.Dropped, ", "))
	}
	age := configsrc.CacheAge(cached.FetchedAt, r.now())
	maxAge := configsrc.CacheMaxAge()
	when := cached.FetchedAt.Local().Format("2006-01-02 15:04")
	if age > maxAge {
		return nil, fmt.Errorf("profile %q: %w (the cached copy of %s/%s from %s is %s old: expired, older than the max age of %s set by $%s, so it is not used)",
			name, ferr, src.App, src.Env, when, configsrc.FormatAge(age), configsrc.FormatAge(maxAge), configsrc.EnvCacheMaxAge)
	}
	if configsrc.CacheNearlyExpired(age, maxAge) {
		r.warnf("%v; using the cached copy of %s/%s from %s (%s old); IT EXPIRES SOON: in %s (max age %s, $%s), after which it is no longer used until the config server answers",
			ferr, src.App, src.Env, when, configsrc.FormatAge(age), configsrc.FormatAge(maxAge-age), configsrc.FormatAge(maxAge), configsrc.EnvCacheMaxAge)
		return cached.Vars, nil
	}
	r.warnf("%v; using the cached copy of %s/%s from %s (%s old)", ferr, src.App, src.Env, when, configsrc.FormatAge(age))
	return cached.Vars, nil
}

// recordKey writes the observed key state of src's app/env entry (best
// effort: a busy entry or any error is ignored).
func (r *Resolver) recordKey(src profile.Source, state, scope string) {
	if r.Cache.Dir == "" {
		return
	}
	_ = configsrc.RecordKey(r.Cache.Dir, src.Server, src.App, src.Env, state, scope, r.now())
}

// recordFetch writes the fetch result of src's app/env entry; code "" is a
// success. Called only with a success or a non-empty code (best effort).
func (r *Resolver) recordFetch(src profile.Source, code string) {
	if r.Cache.Dir == "" {
		return
	}
	_ = configsrc.RecordFetch(r.Cache.Dir, src.Server, src.App, src.Env, r.now(), code)
}

// findKey looks up the API key of a source the person set and stops waiting
// when ctx ends, whichever lookup is configured. scoped reports whether the
// lookup said which account answered (KeyScopedContext, or the default
// configsrc.FindKeyScopedContext): only then is the key state recorded.
func (r *Resolver) findKey(ctx context.Context, src profile.Source) (key, scope string, scoped bool, err error) {
	switch {
	case r.KeyScopedContext != nil:
		key, _, scope, err = configsrc.AwaitScopedKey(ctx, func() (string, string, string, error) {
			return r.KeyScopedContext(ctx, src.Server, src.App, src.Env)
		})
		return key, scope, true, err
	case r.KeyContext != nil:
		key, _, err = configsrc.AwaitKey(ctx, func() (string, string, error) { return r.KeyContext(ctx, src.Server, src.App, src.Env) })
		return key, "", false, err
	case r.Key != nil:
		key, _, err = configsrc.AwaitKey(ctx, func() (string, string, error) { return r.Key(src.Server, src.App, src.Env) })
		return key, "", false, err
	}
	key, _, scope, err = configsrc.FindKeyScopedContext(ctx, src.Server, src.App, src.Env)
	return key, scope, true, err
}

// findAppKey is the only key lookup of a parent-set source: the key stored
// for exactly its account (AppKeyContext in tests).
func (r *Resolver) findAppKey(ctx context.Context, src profile.Source) (key, from string, err error) {
	if r.AppKeyContext != nil {
		return configsrc.AwaitAppKey(ctx, func() (string, string, error) { return r.AppKeyContext(ctx, src.Server, src.App, src.Env) })
	}
	return configsrc.FindAppKeyContext(ctx, src.Server, src.App, src.Env)
}

// readSecrets reads every reference of p (nil when it has none).
func (r *Resolver) readSecrets(ctx context.Context, p profile.Profile) (map[string]string, error) {
	if !p.HasSecrets() {
		return nil, nil
	}
	// A never-prompt gopass runs in its own process group (its own session on
	// Unix), so Ctrl-C, a closed terminal (SIGHUP) or a SIGTERM to envmgr does
	// not reach it and it would outlive envmgr: catch them while reading and
	// let the provider stop what it started. stop restores the previous
	// handling (default, or ignored as under nohup) before Resolve returns.
	// The shared helper (not signal.NotifyContext directly) keeps the cause
	// at context.Canceled on every Go version: callers classify an
	// interruption by errors.Is(err, context.Canceled), and Go 1.25+ would
	// give NotifyContext a per-signal cause instead.
	ctx, stop := secrets.WithCancelSignals(ctx)
	defer stop()
	values, err := r.provider().Read(ctx, maps.Clone(p.Secrets), r.options(ctx))
	if err != nil {
		return nil, &SecretsError{Profile: p.Name, Err: err}
	}
	for name := range p.Secrets {
		if _, ok := values[name]; !ok {
			return nil, &SecretsError{Profile: p.Name, Err: fmt.Errorf("%s: the secret provider returned no value", name)}
		}
	}
	return values, nil
}

func (r *Resolver) provider() secrets.Provider {
	if r.Secrets != nil {
		return r.Secrets
	}
	return secrets.NewGopass()
}

// options are the provider options of one read. With a deadline on ctx the
// time left is the batch budget (never-prompt only; secrets ignores it in
// Interactive mode), so running out is secrets.ErrBatchBudget, which
// secrets.PromptMayHelp reports as fixable in a terminal.
func (r *Resolver) options(ctx context.Context) secrets.Options {
	environ := r.Environ
	if environ == nil {
		environ = os.Environ()
	}
	opts := secrets.Options{Mode: r.Mode, Env: shell.CleanEnviron(environ), Stdin: r.Stdin, Stderr: r.Stderr, WaitDelay: r.WaitDelay}
	if deadline, ok := ctx.Deadline(); ok {
		// At least 1ns: 0 means "no limit given" to the provider.
		opts.BatchLimit = max(time.Until(deadline), time.Nanosecond)
	}
	return opts
}

// mergeRemote returns the remote variables with the profile's literals over
// them. A remote variable is dropped when a reference has the same name in
// any case (it must never replace a secret), and on Windows also when a
// literal does, since there both names are one variable.
func mergeRemote(remote map[string]string, p profile.Profile) map[string]string {
	out := make(map[string]string, len(remote)+len(p.Vars))
	for k, v := range remote {
		if !overriddenLocally(k, p) {
			out[k] = v
		}
	}
	for k, v := range p.Vars {
		out[k] = v
	}
	return out
}

func overriddenLocally(remoteName string, p profile.Profile) bool {
	if containsFold(p.Secrets, remoteName) {
		return true
	}
	return runtime.GOOS == "windows" && containsFold(p.Vars, remoteName)
}

func containsFold[V any](m map[string]V, name string) bool {
	for k := range m {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

func (r *Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
