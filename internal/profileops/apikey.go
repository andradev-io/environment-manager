package profileops

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

// ErrEmptyKey: the API key was empty (or only spaces).
var ErrEmptyKey = errors.New("empty API key")

// SaveAPIKey stores the API key for server and app/env (both empty: one key
// for the whole server) in the OS credential store, trimmed of surrounding
// spaces. The key comes from hidden input or piped stdin, never from a flag;
// it is never written to a profile and never part of an error.
func SaveAPIKey(server, app, env, key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrEmptyKey
	}
	if err := configsrc.SaveKey(server, app, env, key); err != nil {
		return fmt.Errorf("cannot write to the OS credential store: %w (set $%s instead)", err, configsrc.EnvAPIKey)
	}
	return nil
}

// SaveAPIKeyIn is SaveAPIKey for the envmgr home home: after the key is
// stored it writes the login record of exactly that account
// (RecordSavedKey), which opens the exact-account gate of a source a parent
// set.
//
// C0 contract: the record and the saveKey seam are wp-cfglocal's; the stub
// stores the key as SaveAPIKey does and records nothing.
func SaveAPIKeyIn(home, server, app, env, key string) error {
	_ = home
	return SaveAPIKey(server, app, env, key)
}

// RecordSavedKey writes the login record of (server, app, env) in home
// (configsrc.RecordLogin, waiting up to 2 s), failing loudly: the gate of a
// parent-set source depends on it.
//
// C0 contract: the body is wp-cfglocal's; the stub records nothing.
func RecordSavedKey(home, server, app, env string) error {
	_, _, _, _ = home, server, app, env
	return nil
}
