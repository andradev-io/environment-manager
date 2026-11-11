package configsrc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Cache keeps the last successful response of each server/app/env so a
// profile still activates offline. Entries are written 0600 like profiles
// (the values may be secrets). The API key is never stored here.
type Cache struct{ Dir string }

type cacheEntry struct {
	Server    string            `json:"server"`
	App       string            `json:"app"`
	Env       string            `json:"env"`
	FetchedAt time.Time         `json:"fetchedAt"`
	Vars      map[string]string `json:"vars"`
}

func (c Cache) path(server, app, env string) string {
	sum := sha256.Sum256([]byte(server + "\n" + app + "\n" + env))
	return filepath.Join(c.Dir, "cache", "config", hex.EncodeToString(sum[:8])+".json")
}

// Put writes the entry atomically.
func (c Cache) Put(server, app, env string, vars map[string]string, at time.Time) error {
	p := c.path(server, app, env)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(cacheEntry{Server: server, App: app, Env: env, FetchedAt: at.UTC(), Vars: vars})
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Get returns the cached vars and when they were fetched; ok is false when
// there is no usable entry.
func (c Cache) Get(server, app, env string) (vars map[string]string, at time.Time, ok bool) {
	b, err := os.ReadFile(c.path(server, app, env))
	if err != nil {
		return nil, time.Time{}, false
	}
	var e cacheEntry
	if json.Unmarshal(b, &e) != nil || e.Server != server || e.App != app || e.Env != env || e.Vars == nil {
		return nil, time.Time{}, false
	}
	return e.Vars, e.FetchedAt, true
}

// Delete removes the entry (no error when absent).
func (c Cache) Delete(server, app, env string) error {
	err := os.Remove(c.path(server, app, env))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
