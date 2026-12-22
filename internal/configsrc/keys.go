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

// EnvTrustedServers lists, comma separated, the config servers $ENVMGR_CONFIG_API_KEY
// may be sent to, besides $ENVMGR_CONFIG_URL.
const EnvTrustedServers = "ENVMGR_CONFIG_TRUSTED_SERVERS"

const keyringService = "envmgr-config"

// ErrNoKey: no API key for the target.
var ErrNoKey = errors.New("no API key stored")

// ErrEnvKeyUntrusted: $ENVMGR_CONFIG_API_KEY is set but the server is not one
// it may be sent to, and no stored key exists either.
var ErrEnvKeyUntrusted = errors.New("$" + EnvAPIKey + " is set but not sent to this server")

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

// FindKey returns the API key for a target: ENVMGR_CONFIG_API_KEY (only for a
// trusted server, see envKeyFor), else the app/env key, else the server-wide
// key from the credential store. It has no
// time limit: a locked OS key store can make it wait for an unlock dialog
// (Linux Secret Service) or a `security` run (macOS). Use FindKeyContext
// where waiting is not acceptable.
func FindKey(server, app, env string) (key, from string, err error) {
	if v, trusted := envKeyFor(server); v != "" && trusted {
		return v, "$" + EnvAPIKey, nil
	}
	return storedOrUntrusted(server, app, env)
}

// FindKeyContext is FindKey that gives up when ctx ends. The environment
// override is answered at once; the credential store is read in a goroutine,
// and when ctx ends first the error wraps ctx.Err() (errors.Is works with
// context.DeadlineExceeded and context.Canceled). That goroutine is left
// behind and ends with the store call or with the process: a process that
// keeps running (the TUI) may keep it until exit.
func FindKeyContext(ctx context.Context, server, app, env string) (key, from string, err error) {
	if v, trusted := envKeyFor(server); v != "" && trusted {
		return v, "$" + EnvAPIKey, nil
	}
	return AwaitKey(ctx, func() (string, string, error) { return storedOrUntrusted(server, app, env) })
}

// FindKeyScopedContext is FindKeyContext that also reports which lookup
// answered: ScopeEnv ($ENVMGR_CONFIG_API_KEY), ScopeApp (Account(server, app,
// env)) or ScopeServer (Account(server, "", "")). from keeps today's texts.
//
// C0 contract: the body is wp-cfglocal's; the stub answers ErrNoKey.
func FindKeyScopedContext(ctx context.Context, server, app, env string) (key, from, scope string, err error) {
	_, _, _, _ = ctx, server, app, env
	return "", "", "", ErrNoKey
}

// FindAppKeyContext reads only Account(server, app, env) from the credential
// store: no environment variable, no server-wide entry. It is the only key
// lookup of a source a parent set, and its error texts do not mention
// $ENVMGR_CONFIG_API_KEY.
//
// C0 contract: the body is wp-cfglocal's; the stub answers ErrNoKey.
func FindAppKeyContext(ctx context.Context, server, app, env string) (key, from string, err error) {
	_, _, _, _ = ctx, server, app, env
	return "", "", ErrNoKey
}

// AwaitKey runs lookup in a goroutine and returns its answer, or an error
// wrapping ctx.Err() as soon as ctx ends (lookup is not started when ctx has
// already ended). Use it for any key lookup that may not honour ctx.
func AwaitKey(ctx context.Context, lookup func() (key, from string, err error)) (key, from string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", keyWaitError(err)
	}
	type answer struct {
		key, from string
		err       error
	}
	done := make(chan answer, 1) // buffered: an abandoned lookup never blocks
	go func() {
		k, f, e := lookup()
		done <- answer{k, f, e}
	}()
	select {
	case a := <-done:
		return a.key, a.from, a.err
	case <-ctx.Done():
		return "", "", keyWaitError(ctx.Err())
	}
}

func keyWaitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("the OS credential store did not answer in time (it may be locked or showing an unlock dialog); set $%s to skip it: %w", EnvAPIKey, err)
	}
	return fmt.Errorf("looking up the API key was cancelled: %w", err)
}

// envKeyFor returns $ENVMGR_CONFIG_API_KEY and whether it may be sent to
// server. A profile file can name any server (it can arrive through a
// dotfiles pull or a shared repo), so the key from the environment goes only
// to $ENVMGR_CONFIG_URL or a server in $ENVMGR_CONFIG_TRUSTED_SERVERS. Keys
// in the credential store are bound to their server by their account name.
func envKeyFor(server string) (key string, trusted bool) {
	key = strings.TrimSpace(os.Getenv(EnvAPIKey))
	if key == "" {
		return "", false
	}
	want, err := NormalizeServer(server)
	if err != nil {
		return key, false
	}
	candidates := append([]string{os.Getenv(EnvServer)}, strings.Split(os.Getenv(EnvTrustedServers), ",")...)
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		if got, err := NormalizeServer(c); err == nil && strings.EqualFold(got, want) {
			return key, true
		}
	}
	return key, false
}

// storedOrUntrusted reads the credential store; when it has nothing and an
// environment key was withheld, the error says why.
func storedOrUntrusted(server, app, env string) (key, from string, err error) {
	key, from, err = storedKey(server, app, env)
	if errors.Is(err, ErrNoKey) {
		if v, trusted := envKeyFor(server); v != "" && !trusted {
			return "", "", fmt.Errorf("%w %s: set $%s to that address, or list it in $%s", ErrEnvKeyUntrusted, server, EnvServer, EnvTrustedServers)
		}
	}
	return key, from, err
}

func storedKey(server, app, env string) (key, from string, err error) {
	for _, acct := range []string{Account(server, app, env), Account(server, "", "")} {
		v, err := keyringGet(keyringService, acct)
		if err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), "the OS credential store", nil
		}
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return "", "", errors.New("cannot read the OS credential store (" + err.Error() + "); set $" + EnvAPIKey + " instead")
		}
	}
	return "", "", ErrNoKey
}
