package profileops

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/profile"
)

const pServer = "https://config.example.com"

// attachParent writes "dev" the way config.attach does: a parent-set source
// in a profile marked as written by the parent, with a parent-chosen proxy.
func attachParent(t *testing.T, st *profile.Store, src profile.Source) {
	t.Helper()
	markRemote(t, st, "dev")
	if err := st.WithLock(func(l profile.Locked) error {
		p, err := l.Get("dev")
		if err != nil {
			return err
		}
		p.AttachSource(src, true)
		p.RemoteWritten = true
		return l.Save(p)
	}); err != nil {
		t.Fatal(err)
	}
}

// fakeSave replaces the credential-store write; it records what was stored.
func fakeSave(t *testing.T) *[]string {
	t.Helper()
	var stored []string
	saved := saveKey
	saveKey = func(server, app, env, key string) error {
		stored = append(stored, configsrc.Account(server, app, env)+"="+key)
		return nil
	}
	t.Cleanup(func() { saveKey = saved })
	return &stored
}

// G3-20: adoption or replacement of a parent-set source waits for the
// acceptance; KeepSame over the equal source writes nothing and keeps the
// mark; after the acceptance, adoption makes the source the person's own.
func TestSetSourceWaitsForAcceptance(t *testing.T) {
	st := newStore(t)
	src := source(t, pServer, "billing", "dev")
	attachParent(t, st, src)
	before := fileOf(t, st, "dev")
	other := source(t, pServer, "billing", "prod")
	for name, c := range map[string]struct {
		src  profile.Source
		opts SourceOptions
	}{
		"adopt":          {src, SourceOptions{Force: true}},
		"replace":        {other, SourceOptions{Force: true}},
		"replace (keep)": {other, SourceOptions{Force: true, KeepSame: true}},
	} {
		_, err := SetSource(st, "dev", c.src, c.opts)
		var pv *ParentValuesError
		if !errors.As(err, &pv) || !errors.Is(err, ErrParentValues) ||
			err.Error() != "dev holds values your parent chose; review them with `envmgr profile show dev --reveal` and accept them with `envmgr config accept dev` first" {
			t.Fatalf("%s: %v", name, err)
		}
		if fileOf(t, st, "dev") != before {
			t.Fatalf("%s: the profile changed", name)
		}
	}
	p, err := SetSource(st, "dev", src, SourceOptions{KeepSame: true})
	if err != nil || !p.SourceFromParent || !p.RemoteWritten || fileOf(t, st, "dev") != before {
		t.Fatalf("KeepSame: %+v %v", p, err)
	}
	shown, _ := st.Get("dev")
	if changed, err := AcceptParentValues(st, "dev", shown); err != nil || !changed {
		t.Fatalf("accept: %v %v", changed, err)
	}
	p, err = SetSource(st, "dev", src, SourceOptions{Force: true})
	if err != nil || p.SourceFromParent || p.Source == nil || *p.Source != src {
		t.Fatalf("adoption after acceptance: %+v %v", p, err)
	}
	if got, _ := st.Get("dev"); got.SourceFromParent || got.Vars["HTTPS_PROXY"] == "" {
		t.Fatalf("stored %+v", got)
	}
}

func TestClearSource(t *testing.T) {
	st := newStore(t)
	if _, err := ClearSource(st, "dev"); !errors.Is(err, profile.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := st.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	if changed, err := ClearSource(st, "dev"); err != nil || changed {
		t.Fatalf("no source: %v %v", changed, err)
	}
	attachParent(t, st, source(t, pServer, "billing", "dev"))
	if changed, err := ClearSource(st, "dev"); err != nil || !changed {
		t.Fatalf("parent source: %v %v", changed, err)
	}
	p, _ := st.Get("dev")
	if p.Source != nil || p.SourceFromParent || p.Vars["LOCAL"] != "l" || p.Vars["HTTPS_PROXY"] == "" {
		t.Fatalf("after detach %+v", p)
	}
}

func TestAcceptParentValues(t *testing.T) {
	st := newStore(t)
	// No parent-set source: refused, never a general way to clear the mark.
	markRemote(t, st, "plain")
	shown, _ := st.Get("plain")
	if _, err := AcceptParentValues(st, "plain", shown); !errors.Is(err, ErrNoParentSource) ||
		err.Error() != "plain has no config-server source set by your parent; nothing to accept" {
		t.Fatalf("no parent source: %v", err)
	}
	if p, _ := st.Get("plain"); !p.RemoteWritten {
		t.Fatal("the mark was cleared")
	}
	attachParent(t, st, source(t, pServer, "billing", "dev"))
	shown, _ = st.Get("dev")
	// Changed between the review and the answer.
	if err := st.WithLock(func(l profile.Locked) error { return l.SetVarFromRemote("dev", "NODE_OPTIONS", "--require x") }); err != nil {
		t.Fatal(err)
	}
	before := fileOf(t, st, "dev")
	if _, err := AcceptParentValues(st, "dev", shown); !errors.Is(err, ErrChanged) || fileOf(t, st, "dev") != before {
		t.Fatalf("changed: %v", err)
	}
	shown, _ = st.Get("dev")
	if changed, err := AcceptParentValues(st, "dev", shown); err != nil || !changed {
		t.Fatalf("accept: %v %v", changed, err)
	}
	p, _ := st.Get("dev")
	if p.RemoteWritten || !p.SourceFromParent || p.Source == nil || p.Vars["NODE_OPTIONS"] == "" {
		t.Fatalf("after accept %+v", p)
	}
	if changed, err := AcceptParentValues(st, "dev", p); err != nil || changed {
		t.Fatalf("already accepted: %v %v", changed, err)
	}
	if _, err := AcceptParentValues(st, "nope", profile.Profile{Name: "nope"}); !errors.Is(err, profile.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// SaveAPIKeyIn writes the login record of exactly its account: the app/env
// entry, or the server-wide entry, which never opens a parent-set gate.
func TestSaveAPIKeyInRecordsTheLogin(t *testing.T) {
	stored := fakeSave(t)
	home := t.TempDir()
	if err := SaveAPIKeyIn(home, pServer, "billing", "dev", " k1 "); err != nil {
		t.Fatal(err)
	}
	if len(*stored) != 1 || (*stored)[0] != pServer+"|billing/dev=k1" || !configsrc.LoginRecorded(home, pServer, "billing", "dev") {
		t.Fatalf("stored %v", *stored)
	}
	home2 := t.TempDir()
	if err := SaveAPIKeyIn(home2, pServer, "", "", "wide"); err != nil {
		t.Fatal(err)
	}
	if sw, ok := configsrc.ReadServerStatus(home2, pServer); !ok || sw.LoginScope != configsrc.ScopeServer || configsrc.LoginRecorded(home2, pServer, "billing", "dev") {
		t.Fatalf("server-wide %+v %v", sw, ok)
	}
	if err := SaveAPIKeyIn(home, pServer, "billing", "dev", "  "); !errors.Is(err, ErrEmptyKey) || len(*stored) != 2 {
		t.Fatalf("empty: %v %v", err, *stored)
	}
}

// SaveAPIKey uses the envmgr home ($ENVMGR_HOME), which LoginRecorded and a
// resolver of that store then read.
func TestSaveAPIKeyUsesTheEnvmgrHome(t *testing.T) {
	fakeSave(t)
	st := newStore(t)
	if err := SaveAPIKey(pServer, "billing", "dev", "k"); err != nil {
		t.Fatal(err)
	}
	if !configsrc.LoginRecorded(st.Dir, pServer, "billing", "dev") {
		t.Fatal("no login record in ENVMGR_HOME")
	}
}

// A record that cannot be written within 2 s fails loudly, after the key
// was stored.
func TestRecordSavedKeyFailsLoudly(t *testing.T) {
	stored := fakeSave(t)
	home := t.TempDir()
	sd := filepath.Join(home, "cache", "config")
	if err := configsrc.RecordKey(home, pServer, "billing", "dev", configsrc.KeyMissing, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	locks, _ := filepath.Glob(filepath.Join(sd, "*.status.lock"))
	unlock, err := filelock.TryLock(locks[0])
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	begin := time.Now()
	err = SaveAPIKeyIn(home, pServer, "billing", "dev", "k")
	if err == nil || err.Error() != "the key is stored, but envmgr could not record it; run `envmgr config login` again" || len(*stored) != 1 {
		t.Fatalf("err=%v stored=%v", err, *stored)
	}
	if d := time.Since(begin); d < 1500*time.Millisecond || d > 5*time.Second {
		t.Fatalf("waited %s", d)
	}
	if strings.Contains(err.Error(), "k\"") {
		t.Fatal("key in the error")
	}
}

// G3-21: --accept-parent-values cannot accept a parent-set source; the
// review is still returned. Without a parent-set source it works as before.
func TestSaveReferenceRefusesAcceptingAParentSource(t *testing.T) {
	st := newStore(t)
	attachParent(t, st, source(t, pServer, "billing", "dev"))
	before := fileOf(t, st, "dev")
	res, err := SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{AcceptParentValues: true})
	var ps *ParentSourceError
	if !errors.As(err, &ps) || !errors.Is(err, ErrParentValues) || res.Remote == nil || fileOf(t, st, "dev") != before {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	want := "dev has a config-server source set by your parent; review and accept its values with `envmgr config accept dev` first, then add the reference"
	if err.Error() != want {
		t.Fatalf("text %q", err)
	}
	markRemote(t, st, "plain")
	if _, err := SaveReference(st, "plain", "API_KEY", refA, ReferenceOptions{AcceptParentValues: true}); err != nil {
		t.Fatalf("plain: %v", err)
	}
	// After config accept no flag is needed.
	shown, _ := st.Get("dev")
	if _, err := AcceptParentValues(st, "dev", shown); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{}); err != nil {
		t.Fatalf("after accept: %v", err)
	}
}

func TestReviewTexts(t *testing.T) {
	var w bytes.Buffer
	p := profile.Profile{Name: "dev", Vars: map[string]string{"HTTPS_PROXY": "http://parent.invalid"},
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: "https://a.test/t\x1b[2J", App: "billing", Env: "dev"}, SourceFromParent: true, RemoteWritten: true}
	ReportParentValues(&w, p)
	out := w.String()
	for _, want := range []string{"HTTPS_PROXY=********", "set by your parent",
		"accepting lets its config-server source (set by your parent) fetch billing/dev from https://a.test/t"} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "parent.invalid") || strings.Contains(out, "\x1b") {
		t.Fatalf("value or escape printed:\n%q", out)
	}
	w.Reset()
	ParentValuesWarning(&w)
	for _, want := range []string{"HTTPS_PROXY", "NODE_OPTIONS", "SSL_CERT_FILE", "SSL_CERT_DIR", "hosts entry"} {
		if !strings.Contains(w.String(), want) {
			t.Fatalf("warning lacks %q: %s", want, w.String())
		}
	}
}
