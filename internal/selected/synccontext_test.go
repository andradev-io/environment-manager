package selected

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// countingProvider records reads and answers "v" for every reference.
type countingProvider struct{ calls int }

func (c *countingProvider) Name() string { return profile.ProviderGopass }

func (c *countingProvider) Read(_ context.Context, refs map[string]profile.SecretRef, _ secrets.Options) (map[string]string, error) {
	c.calls++
	out := map[string]string{}
	for name := range refs {
		out[name] = "v"
	}
	return out, nil
}

// secretSelector has "plain" (literal only), "secret" (one reference) and
// "remote" (config-server source) profiles; the resolver records what it is
// asked.
func secretSelector(t *testing.T) (*Selector, *countingProvider, *int) {
	t.Helper()
	s := newSelector(t, map[string]map[string]string{"plain": {"URL": "p"}})
	must(t, s.Profiles.SetVar("secret", "URL", "s"))
	must(t, s.Profiles.SetSecret("secret", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/x"}))
	must(t, s.Profiles.Save(profile.Profile{Name: "remote", Source: &profile.Source{Type: profile.SourceConfigServer, Server: "http://127.0.0.1:1", App: "app", Env: "dev"}}))
	cp := &countingProvider{}
	keyCalls := 0
	s.Resolver = &resolve.Resolver{
		Cache:   configsrc.Cache{Dir: s.Profiles.Dir},
		Secrets: cp,
		Key: func(string, string, string) (string, string, error) {
			keyCalls++
			return "", "", configsrc.ErrNoKey
		},
	}
	return s, cp, &keyCalls
}

func emptyLookup(string) (string, bool) { return "", false }

func TestNoResolveRefusesBeforeReadingAnything(t *testing.T) {
	for _, name := range []string{"secret", "remote"} {
		t.Run(name, func(t *testing.T) {
			s, cp, keyCalls := secretSelector(t)
			s.NoResolve = true
			called := false
			s.OnResolve = func(profile.Profile) { called = true }
			must(t, s.Set(name))
			res, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
			if !errors.Is(err, ErrResolveOff) || res.Code != "" || res.Decision.Action != Activate || res.Decision.Profile != name {
				t.Fatalf("res=%+v err=%v", res, err)
			}
			if cp.calls != 0 || *keyCalls != 0 || called {
				t.Fatalf("read something: provider %d, key %d, OnResolve %v", cp.calls, *keyCalls, called)
			}
		})
	}
}

func TestNoResolveStillAppliesPlainProfiles(t *testing.T) {
	s, _, _ := secretSelector(t)
	s.NoResolve = true
	called := false
	s.OnResolve = func(profile.Profile) { called = true }
	must(t, s.Set("plain"))
	res, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if err != nil || res.Code == "" || called {
		t.Fatalf("res=%+v err=%v OnResolve=%v", res, err, called)
	}
}

// The cmd refusal still comes first, also with NoResolve.
func TestCmdRefusalComesBeforeNoResolve(t *testing.T) {
	s, cp, _ := secretSelector(t)
	s.NoResolve = true
	must(t, s.Set("secret"))
	_, err := s.SyncContext(context.Background(), shell.Cmd, emptyLookup, false)
	if err == nil || errors.Is(err, ErrResolveOff) || cp.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, cp.calls)
	}
}

func TestOnResolveIsCalledOnlyWhenResolving(t *testing.T) {
	s, cp, _ := secretSelector(t)
	var seen []string
	s.OnResolve = func(p profile.Profile) { seen = append(seen, p.Name) }
	must(t, s.Set("plain"))
	if _, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false); err != nil {
		t.Fatal(err)
	}
	must(t, s.Set("secret"))
	res, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if err != nil || res.Code == "" || cp.calls != 1 {
		t.Fatalf("res=%+v err=%v calls=%d", res, err, cp.calls)
	}
	if len(seen) != 1 || seen[0] != "secret" {
		t.Fatalf("OnResolve saw %v", seen)
	}
}

// The context reaches the resolver: a key lookup that never answers is given
// up when it ends.
func TestSyncContextBoundsTheResolve(t *testing.T) {
	s, _, _ := secretSelector(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.Resolver.Key = func(string, string, string) (string, string, error) {
		<-release
		return "", "", errors.New("released")
	}
	must(t, s.Set("remote"))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	res, err := s.SyncContext(ctx, shell.Bash, emptyLookup, false)
	if !errors.Is(err, context.DeadlineExceeded) || res.Code != "" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}
