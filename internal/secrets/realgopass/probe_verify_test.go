package realgopass_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/secrets"
)

// TestRealGopassProbeVerify checks Probe and Verify against a real gopass, in
// a sandbox of its own (same gate as TestRealGopass).
func TestRealGopassProbeVerify(t *testing.T) {
	s := newSandbox(t)
	s.createStore(t, storeEntries)

	t.Run("probe lists every secret and no folder", func(t *testing.T) {
		info, err := secrets.NewGopass().Probe(context.Background(), secrets.Options{Env: s.env})
		s.recordErr(err)
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if info.Executable == "" || info.Version == "" {
			t.Fatalf("Probe = %+v; want the executable and the version", info)
		}
		for path := range storeEntries {
			if !slices.Contains(info.Paths, path) {
				t.Errorf("Probe paths %q lack %q", info.Paths, path)
			}
		}
		if slices.Contains(info.Paths, "work/with space") || slices.Contains(info.Paths, "work") {
			t.Errorf("Probe paths %q hold a folder", info.Paths)
		}
	})
	t.Run("verify unlocked: readable, missing, folder, no field", func(t *testing.T) {
		refs := []secrets.NamedRef{}
		for _, ps := range profileSecrets {
			refs = append(refs, secrets.NamedRef{ID: ps.name, Ref: ps.ref})
		}
		refs = append(refs,
			secrets.NamedRef{ID: "AGAIN", Ref: gopassRef("work/api/dev", "")},
			secrets.NamedRef{ID: "MISSING", Ref: gopassRef("work/nope", "")},
			secrets.NamedRef{ID: "FOLDER", Ref: gopassRef("work/with space", "")},
			secrets.NamedRef{ID: "NOFIELD", Ref: gopassRef("work/api/dev", "nofield")},
		)
		results, err := secrets.NewGopass().Verify(context.Background(), refs, secrets.Options{Env: s.envWith(unlocked()...)})
		if err != nil || len(results) != len(refs) {
			t.Fatalf("Verify = %d results, %v; want %d results", len(results), err, len(refs))
		}
		want := map[string]error{"MISSING": secrets.ErrPathNotFound, "FOLDER": secrets.ErrPathNotFound, "NOFIELD": secrets.ErrFieldNotFound}
		for i, r := range results {
			s.recordErr(r.Err)
			if r.ID != refs[i].ID {
				t.Fatalf("result %d is %q, want %q", i, r.ID, refs[i].ID)
			}
			if w := want[r.ID]; w == nil && r.Err != nil || w != nil && !errors.Is(r.Err, w) {
				t.Errorf("%s: %v, want %v", r.ID, r.Err, w)
			}
		}
	})
	t.Run("verify locked fails fast without prompting and goes on", func(t *testing.T) {
		s.resetPinentryMarker(t)
		refs := []secrets.NamedRef{
			{ID: "A", Ref: gopassRef("work/api/dev", "")},
			{ID: "B", Ref: gopassRef("work/utf8", "")},
		}
		start := time.Now()
		results, err := secrets.NewGopass().Verify(context.Background(), refs, secrets.Options{Env: s.env})
		assertFast(t, time.Since(start))
		if err != nil || len(results) != 2 {
			t.Fatalf("Verify = %v, %v", results, err)
		}
		for _, r := range results {
			s.recordErr(r.Err)
			if !errors.Is(r.Err, secrets.ErrDecrypt) || !secrets.PromptMayHelp(r.Err) {
				t.Errorf("%s: %v; want ErrDecrypt that a prompt may fix", r.ID, r.Err)
			}
		}
		if s.pinentryStarted() {
			t.Fatal("a never-prompt Verify started the pinentry")
		}
	})

	s.assertNoLeak(t)
}
