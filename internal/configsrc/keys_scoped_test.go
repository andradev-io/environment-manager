package configsrc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// fakeStore replaces keyringGet with a map; with fold it compares accounts
// case-insensitively, as the Windows Credential Manager compares target
// names (no test claims more than this fake proves). It records every
// account read.
type fakeStore struct {
	mu    sync.Mutex
	keys  map[string]string
	fold  bool
	reads []string
	err   error
}

func installStore(t *testing.T, fold bool) *fakeStore {
	t.Helper()
	t.Setenv(EnvAPIKey, "")
	f := &fakeStore{keys: map[string]string{}, fold: fold}
	saved := keyringGet
	keyringGet = func(service, acct string) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if service != keyringService {
			return "", errors.New("wrong service")
		}
		f.reads = append(f.reads, acct)
		if f.err != nil {
			return "", f.err
		}
		for k, v := range f.keys {
			if k == acct || (f.fold && strings.EqualFold(k, acct)) {
				return v, nil
			}
		}
		return "", keyring.ErrNotFound
	}
	t.Cleanup(func() { keyringGet = saved })
	return f
}

func (f *fakeStore) readList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reads...)
}

func TestFindKeyScopedOrderAndScopes(t *testing.T) {
	f := installStore(t, false)
	ctx := context.Background()
	if _, _, _, err := FindKeyScopedContext(ctx, "https://s", "a", "b"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty: %v", err)
	}
	f.keys["https://s"] = "wide"
	if k, from, scope, err := FindKeyScopedContext(ctx, "https://s", "a", "b"); k != "wide" || scope != ScopeServer || from != "the OS credential store" || err != nil {
		t.Fatalf("server-wide: %q %q %q %v", k, from, scope, err)
	}
	f.keys["https://s|a/b"] = " app "
	if k, _, scope, _ := FindKeyScopedContext(ctx, "https://s", "a", "b"); k != "app" || scope != ScopeApp {
		t.Fatalf("app: %q %q", k, scope)
	}
	// $ENVMGR_CONFIG_API_KEY only for a trusted server (main's rule): an
	// untrusted one leaves the stored key in charge.
	t.Setenv(EnvAPIKey, "envkey")
	t.Setenv(EnvServer, "")
	t.Setenv(EnvTrustedServers, "")
	if k, _, scope, _ := FindKeyScopedContext(ctx, "https://s", "a", "b"); k != "app" || scope != ScopeApp {
		t.Fatalf("untrusted env: %q %q", k, scope)
	}
	t.Setenv(EnvTrustedServers, "https://other, https://s")
	if k, from, scope, _ := FindKeyScopedContext(ctx, "https://s", "a", "b"); k != "envkey" || scope != ScopeEnv || from != "$"+EnvAPIKey {
		t.Fatalf("env: %q %q %q", k, from, scope)
	}
	// FindKeyContext keeps its order.
	if k, _, _ := FindKeyContext(ctx, "https://s", "a", "b"); k != "envkey" {
		t.Fatalf("FindKeyContext %q", k)
	}
}

// FindAppKeyContext reads only Account(server, app, env): never the
// environment variable, never the server-wide entry.
func TestFindAppKeyReadsOnlyTheExactAccount(t *testing.T) {
	f := installStore(t, false)
	t.Setenv(EnvAPIKey, "envkey")
	f.keys["https://s"] = "wide"
	ctx := context.Background()
	if _, _, err := FindAppKeyContext(ctx, "https://s", "a", "b"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	if reads := f.readList(); len(reads) != 1 || reads[0] != "https://s|a/b" {
		t.Fatalf("reads %v", reads)
	}
	f.keys["https://s|a/b"] = "app"
	if k, from, err := FindAppKeyContext(ctx, "https://s", "a", "b"); k != "app" || from != "the OS credential store" || err != nil {
		t.Fatalf("%q %q %v", k, from, err)
	}
	// An empty pair would name the server-wide entry: nothing is read.
	before := len(f.readList())
	if _, _, err := FindAppKeyContext(ctx, "https://s", "", ""); !errors.Is(err, ErrNoKey) || len(f.readList()) != before {
		t.Fatalf("empty pair: %v %v", err, f.readList())
	}
	// A blank stored value is no key.
	f.keys["https://s|a/c"] = "  "
	if _, _, err := FindAppKeyContext(ctx, "https://s", "a", "c"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("blank: %v", err)
	}
}

// The case-folding fake shows why the gate exists: the store alone answers a
// case variant.
func TestCaseFoldingStoreAnswersVariants(t *testing.T) {
	f := installStore(t, true)
	f.keys["https://a.test|billing/dev"] = "k"
	if k, _, err := FindAppKeyContext(context.Background(), "https://a.test", "Billing", "dev"); k != "k" || err != nil {
		t.Fatalf("the fake does not fold: %q %v", k, err)
	}
}

// FindAppKeyContext's own texts never mention $ENVMGR_CONFIG_API_KEY and map
// to key_store_error.
func TestFindAppKeyErrorTexts(t *testing.T) {
	f := installStore(t, false)
	f.err = errors.New("dbus: locked")
	_, _, err := FindAppKeyContext(context.Background(), "https://s", "a", "b")
	if err == nil || strings.Contains(err.Error(), EnvAPIKey) || !strings.Contains(err.Error(), "exactly its app/env") || ErrorCode(err) != "key_store_error" {
		t.Fatalf("store error: %v (%s)", err, ErrorCode(err))
	}
	if !strings.Contains(err.Error(), "dbus: locked") {
		t.Fatalf("cause not named: %v", err)
	}
	f.err = nil
	started := blockKeyring(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, _, err = FindAppKeyContext(ctx, "https://s", "a", "b")
	<-started
	if err == nil || strings.Contains(err.Error(), EnvAPIKey) || !strings.Contains(err.Error(), "did not answer in time") ||
		!errors.Is(err, context.DeadlineExceeded) || ErrorCode(err) != "key_store_error" {
		t.Fatalf("timeout: %v", err)
	}
	// The person-set lookup keeps its advice.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	_, _, _, err = FindKeyScopedContext(ctx2, "https://s", "a", "b")
	// The abandoned lookup has read keyringGet once it says it started: wait
	// for that, so the cleanup's restore does not race with its read.
	<-started
	if err == nil || !strings.Contains(err.Error(), EnvAPIKey) || ErrorCode(err) != "key_store_error" {
		t.Fatalf("person-set timeout: %v", err)
	}
}
