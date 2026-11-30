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
