package profileops

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// ErrEmptyKey: the API key was empty (or only spaces).
var ErrEmptyKey = errors.New("empty API key")

// saveKey writes a key to the OS credential store (tests replace it; no test
// reaches the real store).
var saveKey = configsrc.SaveKey

// recordWait is how long the login record waits for its status entry.
const recordWait = 2 * time.Second

// SaveAPIKey stores the API key for server and app/env (both empty: one key
// for the whole server) in the OS credential store, trimmed of surrounding
// spaces, and records the login of exactly that account in the envmgr home
// (profile.DefaultDir). The key comes from hidden input or piped stdin, never
// from a flag; it is never written to a profile and never part of an error.
func SaveAPIKey(server, app, env, key string) error {
	home, err := profile.DefaultDir()
	if err != nil {
		return err
	}
	return SaveAPIKeyIn(home, server, app, env, key)
}

// SaveAPIKeyIn is SaveAPIKey for the envmgr home home: after the key is
// stored it writes the login record of exactly that account
// (RecordSavedKey), which opens the exact-account gate of a source a parent
// set. It is the one save path: `config login` (through SaveAPIKey) and the
// wizard.
func SaveAPIKeyIn(home, server, app, env, key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrEmptyKey
	}
	if err := saveKey(server, app, env, key); err != nil {
		return fmt.Errorf("cannot write to the OS credential store: %w (set $%s instead)", err, configsrc.EnvAPIKey)
	}
	return RecordSavedKey(home, server, app, env)
}

// errNotRecorded is RecordSavedKey's fixed failure: the key is stored, but
// the gate of a parent-set source depends on the record.
type errNotRecorded struct{ cause error }

func (e *errNotRecorded) Error() string {
	return "the key is stored, but envmgr could not record it; run `envmgr config login` again"
}
func (e *errNotRecorded) Unwrap() error { return e.cause }

// RecordSavedKey writes the login record of (server, app, env) in home
// (configsrc.RecordLogin, waiting up to 2 s), failing loudly: the gate of a
// parent-set source depends on it.
func RecordSavedKey(home, server, app, env string) error {
	if err := configsrc.RecordLogin(home, server, app, env, time.Now(), recordWait); err != nil {
		return &errNotRecorded{cause: err}
	}
	return nil
}
