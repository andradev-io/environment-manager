package tui

import (
	"context"
	"slices"
	"sync"

	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// fakeChecker stands in for *secrets.Gopass in the Secrets tab and the
// reference form. It records its calls and the options it got. probe and
// verify may block on their context (a hanging gopass).
type fakeChecker struct {
	mu       sync.Mutex
	info     secrets.StoreInfo
	probeErr error
	probe    func(ctx context.Context) (secrets.StoreInfo, error)
	verify   func(ctx context.Context, refs []secrets.NamedRef) ([]secrets.VerifyResult, error)

	probes   []secrets.Options
	verifies [][]secrets.NamedRef
	vopts    []secrets.Options
}

var _ secretcheck.Gopass = (*fakeChecker)(nil)

func (f *fakeChecker) Probe(ctx context.Context, opts secrets.Options) (secrets.StoreInfo, error) {
	f.mu.Lock()
	f.probes = append(f.probes, opts)
	probe, info, err := f.probe, f.info, f.probeErr
	f.mu.Unlock()
	if probe != nil {
		return probe(ctx)
	}
	return info, err
}

func (f *fakeChecker) Verify(ctx context.Context, refs []secrets.NamedRef, opts secrets.Options) ([]secrets.VerifyResult, error) {
	f.mu.Lock()
	f.verifies = append(f.verifies, slices.Clone(refs))
	f.vopts = append(f.vopts, opts)
	verify := f.verify
	f.mu.Unlock()
	if verify != nil {
		return verify(ctx, refs)
	}
	out := make([]secrets.VerifyResult, len(refs))
	for i, r := range refs {
		out[i] = secrets.VerifyResult{ID: r.ID}
	}
	return out, nil
}

func (f *fakeChecker) counts() (probes, verifies int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.probes), len(f.verifies)
}

func (f *fakeChecker) set(fn func(f *fakeChecker)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// readyChecker: gopass 1.17.4 with a store holding paths.
func readyChecker(paths ...string) *fakeChecker {
	return &fakeChecker{info: secrets.StoreInfo{Executable: "/usr/bin/gopass", Version: "1.17.4", Paths: paths}}
}

// missingChecker: no gopass (the default of the test harnesses, so no test
// ever reaches a real gopass).
func missingChecker() *fakeChecker {
	return &fakeChecker{probeErr: secrets.ErrNotInstalled}
}
