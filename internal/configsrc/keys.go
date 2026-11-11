package configsrc

import (
	"errors"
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
// app/env key, else the server-wide key from the credential store.
func FindKey(server, app, env string) (key, from string, err error) {
	if v := strings.TrimSpace(os.Getenv(EnvAPIKey)); v != "" {
		return v, "$" + EnvAPIKey, nil
	}
	for _, acct := range []string{Account(server, app, env), Account(server, "", "")} {
		v, err := keyring.Get(keyringService, acct)
		if err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), "the OS credential store", nil
		}
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return "", "", errors.New("cannot read the OS credential store (" + err.Error() + "); set $" + EnvAPIKey + " instead")
		}
	}
	return "", "", ErrNoKey
}
