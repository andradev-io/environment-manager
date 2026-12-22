package configsrc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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

// ErrNoCache means there is no usable cached copy: none was written, or the
// file is unreadable, not an entry, or belongs to another server/app/env.
var ErrNoCache = errors.New("no cached copy")

// Cached is an entry read back from the cache and checked like a live answer.
type Cached struct {
	Vars      map[string]string
	FetchedAt time.Time
	// Dropped are the names removed from Vars because a config server may not
	// set them (invalid, ENVMGR_ prefix, Unsafe): a copy written before a rule
	// existed, or a file changed by hand. They are made safe to print.
	Dropped []string
}

// createTemp is os.CreateTemp (O_EXCL, a random name, mode 0600); tests
// replace it to see the names used.
var createTemp = os.CreateTemp

func (c Cache) path(server, app, env string) string {
	sum := sha256.Sum256([]byte(server + "\n" + app + "\n" + env))
	return filepath.Join(c.Dir, "cache", "config", hex.EncodeToString(sum[:8])+".json")
}

// Put writes the entry atomically: to a new temporary file with a random
// name, created exclusively with mode 0600 (never an existing file or link),
// then renamed over the entry. vars over the limits (MaxVars...) are refused
// and nothing is written.
func (c Cache) Put(server, app, env string, vars map[string]string, at time.Time) error {
	if err := checkLimits(vars, nil); err != nil {
		return fmt.Errorf("not cached: %w", err)
	}
	p := c.path(server, app, env)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(cacheEntry{Server: server, App: app, Env: env, FetchedAt: at.UTC(), Vars: vars})
	if err != nil {
		return err
	}
	f, err := createTemp(dir, filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	done = true
	return nil
}

// Load reads the cached copy and applies the rules of a live answer again:
// names a server may not set are dropped (listed in Dropped), and a copy over
// the limits is refused whole with an ErrLimits error. ErrNoCache when there
// is no usable entry. The age is not checked here (see CacheMaxAge).
func (c Cache) Load(server, app, env string) (Cached, error) {
	b, err := os.ReadFile(c.path(server, app, env))
	if err != nil {
		return Cached{}, ErrNoCache
	}
	var e cacheEntry
	if json.Unmarshal(b, &e) != nil || e.Server != server || e.App != app || e.Env != env || e.Vars == nil {
		return Cached{}, ErrNoCache
	}
	out := Cached{Vars: make(map[string]string, len(e.Vars)), FetchedAt: e.FetchedAt}
	for k, v := range e.Vars {
		if !allowedName(k) {
			out.Dropped = append(out.Dropped, printableName(k))
			continue
		}
		out.Vars[k] = v
	}
	sort.Strings(out.Dropped)
	if err := checkLimits(out.Vars, nil); err != nil {
		return Cached{}, fmt.Errorf("cached copy refused: %w", err)
	}
	return out, nil
}

// Get returns the cached vars and when they were fetched, checked as Load
// does; ok is false when there is no usable entry or it is over the limits.
// Use Load to learn which names were dropped and why a copy was refused.
func (c Cache) Get(server, app, env string) (vars map[string]string, at time.Time, ok bool) {
	e, err := c.Load(server, app, env)
	if err != nil {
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

// printableName is a name read from a cache file made safe for a warning.
func printableName(name string) string {
	if s := capRunes(sanitize(name)); s != "" {
		return s
	}
	return "(unprintable name)"
}
