package resolve

import (
	"context"
	"errors"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// LookupKey is Remote's key part: the same refusals, the same bookkeeping,
// and the scope that answered; RecordFetch records what the caller's own
// request did.
func TestLookupKeyAndRecordFetch(t *testing.T) {
	dir := t.TempDir()
	g := newGServer(t)
	r, h := gResolver(t, dir)

	// Person-set: the scoped hook answers, the scope is reported and recorded.
	k, err := r.LookupKey(context.Background(), personProfile("mine", g.URL, "billing", "dev"))
	if err != nil || k.Key != gKey || k.Scope != configsrc.ScopeEnv {
		t.Fatalf("%+v %v", k, err)
	}
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.KeyState != configsrc.KeyEnv || st.LastOkAt != nil || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
	r.RecordFetch(*personProfile("mine", g.URL, "billing", "dev").Source, nil)
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.LastOkAt == nil {
		t.Fatalf("success not recorded: %+v", st)
	}
	r.RecordFetch(*personProfile("mine", g.URL, "billing", "dev").Source, context.Canceled)
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.LastError != "" {
		t.Fatalf("a cancellation was recorded: %+v", st)
	}

	// Person-set, $ENVMGR_CONFIG_API_KEY withheld from an untrusted server and
	// nothing stored: missing and no_key, the trust error kept.
	h.scopedAnswer = func() (string, string, string, error) {
		return "", "", "", configsrc.ErrEnvKeyUntrusted
	}
	if _, err := r.LookupKey(context.Background(), personProfile("mine", g.URL, "billing", "dev")); !errors.Is(err, configsrc.ErrEnvKeyUntrusted) {
		t.Fatalf("untrusted: %v", err)
	}
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.KeyState != configsrc.KeyMissing || st.LastError != "no_key" {
		t.Fatalf("status %+v", st)
	}

	// Person-set ErrNoKey: matches configsrc.ErrNoKey, names --profile.
	h.scopedAnswer = func() (string, string, string, error) { return "", "", "", configsrc.ErrNoKey }
	if _, err := r.LookupKey(context.Background(), personProfile("mine", g.URL, "billing", "dev")); !errors.Is(err, configsrc.ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}

	// Parent-set: a server breaking the attach rule, then not accepted:
	// nothing looked up, nothing recorded.
	before := snapshotStatus(t, dir)
	lookups := h.lookups()
	if _, err := r.LookupKey(context.Background(), parentProfile("dev", "https://Cfg.Example.com/$(x)", "billing", "dev", true)); !errors.Is(err, ErrParentServer) {
		t.Fatalf("server rule: %v", err)
	}
	if _, err := r.LookupKey(context.Background(), parentProfile("dev", g.URL, "billing", "dev", false)); !errors.Is(err, ErrNotAccepted) {
		t.Fatalf("not accepted: %v", err)
	}
	if h.lookups() != lookups || snapshotStatus(t, dir) != before || g.hits.Load() != 0 {
		t.Fatal("a refused parent-set source looked up, recorded or fetched")
	}

	// Parent-set with the gate open: ScopeApp, only AppKeyContext.
	login(t, dir, g.URL, "billing", "dev")
	h.appKeys[configsrc.Account(g.URL, "billing", "dev")] = "exact"
	scoped := h.scoped.Load()
	k, err = r.LookupKey(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true))
	if err != nil || k.Key != "exact" || k.Scope != configsrc.ScopeApp || h.scoped.Load() != scoped {
		t.Fatalf("%+v %v", k, err)
	}
	if _, err := r.LookupKey(context.Background(), profile.Profile{Name: "x"}); err == nil {
		t.Fatal("a profile without source looked a key up")
	}
}
