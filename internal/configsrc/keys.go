package configsrc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

// EnvAPIKey overrides the credential store (CI, containers, headless Linux
// without a Secret Service).
const EnvAPIKey = "ENVMGR_CONFIG_API_KEY"

const keyringService = "envmgr-config"

// ErrNoKey: no API key for the target.
var ErrNoKey = errors.New("no API key stored")

// keyringGet reads one credential-store entry (tests replace it).
var keyringGet = keyring.Get

// Account is the credential-store account of a key: one per app/env
// ("<server>|<app>/<env>"), or server-wide when app and env are empty.
func Account(server, app, env string) string {
	if app == "" && env == "" {
		return server
	}
	return server + "|" + app + "/" + env
}

// SaveKey stores the API key in the OS credential store (Windows Credential
// Manager, macOS Keychain, Linux Secret Service).
func SaveKey(server, app, env, key string) error {
	return keyring.Set(keyringService, Account(server, app, env), key)
}

// DeleteKey removes a stored key; it is not an error when none exists.
func DeleteKey(server, app, env string) error {
	err := keyring.Delete(keyringService, Account(server, app, env))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// FindKey returns the API key for a target: ENVMGR_CONFIG_API_KEY, else the
// app/env key, else the server-wide key from the credential store. It has no
// time limit: a locked OS key store can make it wait for an unlock dialog
// (Linux Secret Service) or a `security` run (macOS). Use FindKeyContext
// where waiting is not acceptable.
func FindKey(server, app, env string) (key, from string, err error) {
	if v := envKey(); v != "" {
		return v, "$" + EnvAPIKey, nil
	}
	key, from, _, err = storedKey(server, app, env)
	return key, from, err
}

// FindKeyContext is FindKey that gives up when ctx ends. The environment
// override is answered at once; the credential store is read in a goroutine,
// and when ctx ends first the error wraps ctx.Err() (errors.Is works with
// context.DeadlineExceeded and context.Canceled). That goroutine is left
// behind and ends with the store call or with the process: a process that
// keeps running (the TUI) may keep it until exit.
func FindKeyContext(ctx context.Context, server, app, env string) (key, from string, err error) {
	key, from, _, err = FindKeyScopedContext(ctx, server, app, env)
	return key, from, err
}

// FindKeyScopedContext is FindKeyContext that also reports which lookup
// answered: ScopeEnv ($ENVMGR_CONFIG_API_KEY), ScopeApp (Account(server, app,
// env)) or ScopeServer (Account(server, "", "")). from keeps today's texts.
func FindKeyScopedContext(ctx context.Context, server, app, env string) (key, from, scope string, err error) {
	if v := envKey(); v != "" {
		return v, "$" + EnvAPIKey, ScopeEnv, nil
	}
	return AwaitScopedKey(ctx, func() (string, string, string, error) { return storedKey(server, app, env) })
}

// FindAppKeyContext reads only Account(server, app, env) from the credential
// store: no environment variable, no server-wide entry. It is the only key
// lookup of a source a parent set, and its error texts do not mention
// $ENVMGR_CONFIG_API_KEY (that variable is never used for such a source).
// An app or env that is not a valid segment finds nothing (an empty pair
// would name the server-wide entry).
func FindAppKeyContext(ctx context.Context, server, app, env string) (key, from string, err error) {
	if !ValidSegment(app) || !ValidSegment(env) {
		return "", "", ErrNoKey
	}
	return AwaitAppKey(ctx, func() (string, string, error) { return appKey(server, app, env) })
}

// AwaitKey runs lookup in a goroutine and returns its answer, or an error
// wrapping ctx.Err() as soon as ctx ends (lookup is not started when ctx has
// already ended). Use it for any key lookup that may not honour ctx.
func AwaitKey(ctx context.Context, lookup func() (key, from string, err error)) (key, from string, err error) {
	key, from, _, err = await(ctx, func() (string, string, string, error) {
		k, f, e := lookup()
		return k, f, "", e
	}, keyWaitError)
	return key, from, err
}

// AwaitScopedKey is AwaitKey for a lookup that also reports its scope.
func AwaitScopedKey(ctx context.Context, lookup func() (key, from, scope string, err error)) (key, from, scope string, err error) {
	return await(ctx, lookup, keyWaitError)
}

// AwaitAppKey is AwaitKey for the lookup of a source a parent set: its
// texts when ctx ends do not mention $ENVMGR_CONFIG_API_KEY.
func AwaitAppKey(ctx context.Context, lookup func() (key, from string, err error)) (key, from string, err error) {
	key, from, _, err = await(ctx, func() (string, string, string, error) {
		k, f, e := lookup()
		return k, f, "", e
	}, appKeyWaitError)
	return key, from, err
}

func await(ctx context.Context, lookup func() (key, from, scope string, err error), waitErr func(error) error) (key, from, scope string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", waitErr(err)
	}
	type answer struct {
		key, from, scope string
		err              error
	}
	done := make(chan answer, 1) // buffered: an abandoned lookup never blocks
	go func() {
		k, f, s, e := lookup()
		done <- answer{k, f, s, e}
	}()
	select {
	case a := <-done:
		return a.key, a.from, a.scope, a.err
	case <-ctx.Done():
		return "", "", "", waitErr(ctx.Err())
	}
}

func keyWaitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &keyStoreError{msg: fmt.Sprintf("the OS credential store did not answer in time (it may be locked or showing an unlock dialog); set $%s to skip it: %v", EnvAPIKey, err), err: err}
	}
	return fmt.Errorf("looking up the API key was cancelled: %w", err)
}

// appKeyWaitError is keyWaitError for a source a parent set.
func appKeyWaitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &keyStoreError{msg: "the OS credential store did not answer in time (it may be locked or showing an unlock dialog); a source set by your parent can use only a key stored there", err: err}
	}
	return fmt.Errorf("looking up the API key was cancelled: %w", err)
}

func envKey() string { return strings.TrimSpace(os.Getenv(EnvAPIKey)) }

// storedKey reads the app/env key, else the server-wide key, and reports the
// scope of the account that answered.
func storedKey(server, app, env string) (key, from, scope string, err error) {
	for _, try := range []struct{ acct, scope string }{{Account(server, app, env), ScopeApp}, {Account(server, "", ""), ScopeServer}} {
		v, err := keyringGet(keyringService, try.acct)
		if err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), "the OS credential store", try.scope, nil
		}
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return "", "", "", &keyStoreError{msg: "cannot read the OS credential store (" + err.Error() + "); set $" + EnvAPIKey + " instead", err: err}
		}
	}
	return "", "", "", ErrNoKey
}

// appKey reads only the app/env key (FindAppKeyContext).
func appKey(server, app, env string) (key, from string, err error) {
	v, err := keyringGet(keyringService, Account(server, app, env))
	switch {
	case err == nil && strings.TrimSpace(v) != "":
		return strings.TrimSpace(v), "the OS credential store", nil
	case err == nil, errors.Is(err, keyring.ErrNotFound):
		return "", "", ErrNoKey
	}
	return "", "", &keyStoreError{msg: "cannot read the OS credential store (" + err.Error() + "); a source set by your parent can use only a key stored there for exactly its app/env", err: err}
}
