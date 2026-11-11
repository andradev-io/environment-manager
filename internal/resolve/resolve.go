// Package resolve turns a stored profile into the profile that is applied: a
// profile with a config-server source gets its remote variables fetched (or
// read from the offline cache) and merged under its local overrides.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dev-vinicius-andrade/environment-manager/internal/configsrc"
	"github.com/dev-vinicius-andrade/environment-manager/internal/profile"
)

// Resolver fetches remote variables. The zero value uses the real client,
// credential store and the default store directory for the cache.
type Resolver struct {
	Client *configsrc.Client
	Cache  configsrc.Cache
	// Key looks up the API key; nil means configsrc.FindKey.
	Key func(server, app, env string) (key, from string, err error)
	// Warn receives non-fatal notices (stale cache, skipped keys); may be nil.
	Warn io.Writer
	Now  func() time.Time
}

// ForStore builds a Resolver that caches under the store's directory.
func ForStore(s *profile.Store, warn io.Writer) *Resolver {
	return &Resolver{Cache: configsrc.Cache{Dir: s.Dir}, Warn: warn}
}

func (r *Resolver) warnf(format string, a ...any) {
	if r.Warn != nil {
		fmt.Fprintf(r.Warn, "envmgr: warning: "+format+"\n", a...)
	}
}

// Resolve returns p with the remote variables merged in: remote values are
// the base and the profile's own Vars override them. A profile without a
// source is returned unchanged. On error nothing is returned, so callers
// print nothing on stdout.
func (r *Resolver) Resolve(ctx context.Context, p profile.Profile) (profile.Profile, error) {
	if p.Source == nil {
		return p, nil
	}
	src := *p.Source
	find := r.Key
	if find == nil {
		find = configsrc.FindKey
	}
	key, _, err := find(src.Server, src.App, src.Env)
	if err != nil {
		if errors.Is(err, configsrc.ErrNoKey) {
			return profile.Profile{}, fmt.Errorf("profile %q: no API key for %s/%s on %s; run \"envmgr config login %s/%s --server %s\" (or set $%s)",
				p.Name, src.App, src.Env, src.Server, src.App, src.Env, src.Server, configsrc.EnvAPIKey)
		}
		return profile.Profile{}, fmt.Errorf("profile %q: %w", p.Name, err)
	}
	res, ferr := r.Client.Fetch(ctx, src.Server, src.App, src.Env, key)
	var remote map[string]string
	switch {
	case ferr == nil:
		remote = res.Vars
		for _, k := range res.Skipped {
			r.warnf("config server key %q is not a valid variable name (or uses the ENVMGR_ prefix): skipped", k)
		}
		if err := r.Cache.Put(src.Server, src.App, src.Env, remote, r.now()); err != nil {
			r.warnf("could not update the offline cache: %v", err)
		}
	default:
		var un *configsrc.Unavailable
		if !errors.As(ferr, &un) {
			return profile.Profile{}, fmt.Errorf("profile %q: %w", p.Name, ferr)
		}
		cached, at, ok := r.Cache.Get(src.Server, src.App, src.Env)
		if !ok {
			return profile.Profile{}, fmt.Errorf("profile %q: %w (and there is no cached copy to fall back on)", p.Name, ferr)
		}
		r.warnf("%v; using the cached copy of %s/%s from %s", ferr, src.App, src.Env, at.Local().Format("2006-01-02 15:04"))
		remote = cached
	}
	out := p
	out.Vars = make(map[string]string, len(remote)+len(p.Vars))
	for k, v := range remote {
		out.Vars[k] = v
	}
	for k, v := range p.Vars {
		out.Vars[k] = v
	}
	return out, nil
}

func (r *Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}
