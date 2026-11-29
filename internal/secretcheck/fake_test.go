package secretcheck

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// fakeGopass stands in for *secrets.Gopass. It records every call and the
// options it got.
type fakeGopass struct {
	mu       sync.Mutex
	info     secrets.StoreInfo
	probeErr error
	// probe, when set, replaces info and probeErr.
	probe func(ctx context.Context) (secrets.StoreInfo, error)
	// verify, when set, answers Verify; else every reference is readable.
	verify func(ctx context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error)

	probes   []secrets.Options
	verifies []verifyCall
}

type verifyCall struct {
	refs []secrets.NamedRef
	opts secrets.Options
}

func (f *fakeGopass) Probe(ctx context.Context, opts secrets.Options) (secrets.StoreInfo, error) {
	f.mu.Lock()
	f.probes = append(f.probes, opts)
	probe := f.probe
	f.mu.Unlock()
	if probe != nil {
		return probe(ctx)
	}
	return f.info, f.probeErr
}

func (f *fakeGopass) Verify(ctx context.Context, refs []secrets.NamedRef, opts secrets.Options) ([]secrets.VerifyResult, error) {
	f.mu.Lock()
	f.verifies = append(f.verifies, verifyCall{refs: slices.Clone(refs), opts: opts})
	verify := f.verify
	f.mu.Unlock()
	if verify != nil {
		return verify(ctx, refs)
	}
	results := make([]secrets.VerifyResult, len(refs))
	for i, r := range refs {
		results[i] = secrets.VerifyResult{ID: r.ID}
	}
	return results, nil
}

func readyGopass(paths ...string) *fakeGopass {
	return &fakeGopass{info: secrets.StoreInfo{Executable: "/usr/bin/gopass", Version: "1.17.4", Paths: paths}}
}

func gopassRef(path, field string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
}

// newStore is a temp store with profiles dev (two references and a literal),
// prod (one reference), plain (no reference), and two that cannot be loaded.
func newStore(t *testing.T) *profile.Store {
	t.Helper()
	s := &profile.Store{Dir: t.TempDir()}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.SetVar("dev", "URL", "https://dev.invalid"))
	must(s.SetSecret("dev", "DB_USER", gopassRef("work/db", "user")))
	must(s.SetSecret("dev", "API_KEY", gopassRef("work/api/dev", "")))
	must(s.SetSecret("prod", "TOKEN", gopassRef("work/tok", "")))
	must(s.SetVar("plain", "A", "b"))
	dir := filepath.Join(s.Dir, "profiles")
	must(os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{not json"), 0o600))
	must(os.WriteFile(filepath.Join(dir, "marker.json"), []byte(`{"vars":{"!requires-secrets":""}}`), 0o600))
	return s
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}
