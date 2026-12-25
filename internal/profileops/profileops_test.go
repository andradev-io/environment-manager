package profileops

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/zalando/go-keyring"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) { os.Exit(resolvetest.Main(m, &fakeGopass)) }

var (
	refA = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/a"}
	refB = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/b", Field: "user"}
)

func newStore(t *testing.T) *profile.Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	return &profile.Store{Dir: dir}
}

func fileOf(t *testing.T, st *profile.Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(st.Dir, "profiles", name+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// markRemote writes a profile the way a parent does (RemoteWritten).
func markRemote(t *testing.T, st *profile.Store, name string) {
	t.Helper()
	if err := st.WithLock(func(l profile.Locked) error {
		return l.SetVarFromRemote(name, "HTTPS_PROXY", "http://parent.invalid:3128")
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCheckNamesMessages(t *testing.T) {
	cases := map[[2]string]string{
		{"../x", "A"}:            `invalid profile name "../x" (letters, digits, '_', '.', '-'; must start with a letter or digit)`,
		{"dev", "1A"}:            `invalid variable name "1A" (letters, digits and '_'; must not start with a digit)`,
		{"dev", "A;rm"}:          `invalid variable name "A;rm" (letters, digits and '_'; must not start with a digit)`,
		{"dev", "ENVMGR_X"}:      `variable "ENVMGR_X" uses the reserved ENVMGR_ prefix`,
		{"dev", "envmgr_pinned"}: `variable "envmgr_pinned" uses the reserved ENVMGR_ prefix`,
	}
	for in, want := range cases {
		if err := CheckNames(in[0], in[1]); err == nil || err.Error() != want {
			t.Errorf("CheckNames(%q, %q) = %v, want %s", in[0], in[1], err, want)
		}
	}
	if err := CheckNames("dev.local-1", "MY_URL"); err != nil {
		t.Fatal(err)
	}
}

func TestReplacedBy(t *testing.T) {
	p := profile.Profile{Name: "dev",
		Vars:    map[string]string{"api_key": "x", "Api_Key": "y", "OTHER": "o"},
		Secrets: map[string]profile.SecretRef{"API_KEY": refA}}
	lit := ReplacedByLiteral(p, "api_key")
	if len(lit.Literals) != 1 || lit.Literals[0] != "api_key" || len(lit.Refs) != 1 || lit.Refs[0] != (profile.ReplacedRef{Name: "API_KEY", Ref: refA}) {
		t.Fatalf("literal %+v", lit)
	}
	if got := ReplacedByLiteral(p, "NEW"); !got.Empty() {
		t.Fatalf("new %+v", got)
	}
	ref := ReplacedByReference(p, "api_key")
	if strings.Join(ref.Literals, ",") != "Api_Key,api_key" || len(ref.Refs) != 1 {
		t.Fatalf("reference %+v", ref)
	}
	other := Previous{Literals: []string{"Api_Key", "api_key"}, Refs: []profile.ReplacedRef{{Name: "API_KEY", Ref: refB}}}
	if !ref.SameNames(other) {
		t.Fatal("SameNames compares names only")
	}
	if ref.SameNames(lit) {
		t.Fatal("different names are the same")
	}
}

func TestSetLiteralReportsReplacedReferences(t *testing.T) {
	st := newStore(t)
	if err := st.SetSecret("dev", "API_KEY", refA); err != nil {
		t.Fatal(err)
	}
	got, err := SetLiteral(st, "dev", "api_key", "v", LiteralOptions{})
	if err != nil || len(got) != 1 || got[0].Name != "API_KEY" || got[0].Ref != refA {
		t.Fatalf("%+v %v", got, err)
	}
	p, _ := st.Get("dev")
	if p.HasSecrets() || p.Vars["api_key"] != "v" {
		t.Fatalf("%+v", p)
	}
}

// The store accepts any valid variable name for a literal; the reserved
// prefix rule of `envmgr set` lives here so the wizard keeps it too.
func TestSetLiteralRefusesBadNames(t *testing.T) {
	st := newStore(t)
	for _, in := range [][2]string{{"dev", "ENVMGR_PROFILE"}, {"dev", "1A"}, {"../evil", "A"}} {
		if _, err := SetLiteral(st, in[0], in[1], "x", LiteralOptions{}); err == nil {
			t.Errorf("%v accepted", in)
		}
	}
	if names, _ := st.List(); len(names) != 0 {
		t.Fatalf("written: %v", names)
	}
}

// What the person confirmed must still be what is replaced; otherwise
// nothing is written.
func TestSetLiteralPrecondition(t *testing.T) {
	st := newStore(t)
	if err := st.SetVar("dev", "A", "old"); err != nil {
		t.Fatal(err)
	}
	p, _ := st.Get("dev")
	shown := ReplacedByLiteral(p, "B") // nothing to replace
	// Meanwhile a reference B appears.
	if err := st.SetSecret("dev", "b", refA); err != nil {
		t.Fatal(err)
	}
	before := fileOf(t, st, "dev")
	if _, err := SetLiteral(st, "dev", "B", "new", LiteralOptions{Check: LiteralUnchanged("B", shown)}); !errors.Is(err, ErrChanged) {
		t.Fatalf("err %v", err)
	}
	if fileOf(t, st, "dev") != before {
		t.Fatal("written although it changed")
	}
	p, _ = st.Get("dev")
	shown = ReplacedByLiteral(p, "B")
	if _, err := SetLiteral(st, "dev", "B", "new", LiteralOptions{Check: LiteralUnchanged("B", shown)}); err != nil {
		t.Fatal(err)
	}
	// A missing profile is "found false" with an empty Previous.
	var sawFound = true
	if _, err := SetLiteral(st, "fresh", "A", "1", LiteralOptions{Check: func(cur profile.Profile, found bool) error {
		sawFound = found
		if cur.Name != "fresh" {
			t.Errorf("current name %q", cur.Name)
		}
		return nil
	}}); err != nil || sawFound {
		t.Fatalf("err %v found %v", err, sawFound)
	}
}

func TestSaveReferenceReplacesAndReports(t *testing.T) {
	st := newStore(t)
	if err := st.SetVar("dev", "api_key", "lit"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("dev", "Api_Key", refA); err != nil {
		t.Fatal(err)
	}
	res, err := SaveReference(st, "dev", "API_KEY", refB, ReferenceOptions{})
	if err != nil || res.Remote != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Was.Literals) != 0 || len(res.Was.Refs) != 1 || res.Was.Refs[0].Name != "Api_Key" {
		// SetSecret over the literal already removed it.
		t.Fatalf("was %+v", res.Was)
	}
	p, _ := st.Get("dev")
	if len(p.Secrets) != 1 || p.Secrets["API_KEY"] != refB || len(p.Vars) != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestSaveReferenceRefusesParentWrittenProfile(t *testing.T) {
	st := newStore(t)
	markRemote(t, st, "dev")
	before := fileOf(t, st, "dev")
	res, err := SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{})
	if !errors.Is(err, profile.ErrRemoteWritten) || res.Remote == nil || res.Remote.Vars["HTTPS_PROXY"] == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if fileOf(t, st, "dev") != before {
		t.Fatal("saved on a parent-written profile")
	}
	// A precondition never lets it through either.
	if _, err := SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{Check: func(profile.Profile, bool) error { return nil }}); !errors.Is(err, profile.ErrRemoteWritten) {
		t.Fatalf("with check: %v", err)
	}
	// Only the explicit acceptance saves it, and the profile is local then.
	res, err = SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{AcceptParentValues: true})
	if err != nil || res.Remote == nil {
		t.Fatalf("%+v %v", res, err)
	}
	p, _ := st.Get("dev")
	if p.RemoteWritten || p.Secrets["API_KEY"] != refA {
		t.Fatalf("%+v", p)
	}
}

func TestSaveReferencePreconditionAndValidation(t *testing.T) {
	st := newStore(t)
	shown := Previous{}
	if err := st.SetVar("dev", "API_KEY", "typed meanwhile"); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveReference(st, "dev", "API_KEY", refA, ReferenceOptions{Check: ReferenceUnchanged("API_KEY", shown)}); !errors.Is(err, ErrChanged) {
		t.Fatalf("err %v", err)
	}
	if p, _ := st.Get("dev"); p.HasSecrets() {
		t.Fatal("saved although it changed")
	}
	for _, c := range []struct {
		name, key string
		ref       profile.SecretRef
	}{
		{"dev", "ENVMGR_X", refA},
		{"../x", "A", refA},
		{"dev", "A", profile.SecretRef{Provider: "vault", Path: "x"}},
		{"dev", "A", profile.SecretRef{Provider: profile.ProviderGopass, Path: ""}},
	} {
		if _, err := SaveReference(st, c.name, c.key, c.ref, ReferenceOptions{}); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	_, err := SaveReference(st, "dev", "A", profile.SecretRef{Provider: profile.ProviderGopass}, ReferenceOptions{})
	if err == nil || !strings.HasPrefix(err.Error(), "invalid reference: ") {
		t.Fatalf("err %v", err)
	}
}

func TestWarnIfNotListed(t *testing.T) {
	newStore(t)
	cases := []struct {
		path, list, want string
	}{
		{"work/api", "work/api", ""},
		{"work/none", "work/api", `envmgr: warning: gopass has no secret at "work/none" (see ` + "`gopass ls`" + `); saved anyway, in case the store is synced later` + "\n"},
		{`work\api`, "work/api", `; gopass paths use "/" between folders, not "\"`},
	}
	for _, c := range cases {
		s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List(c.list))
		var w bytes.Buffer
		WarnIfNotListed(t.Context(), &w, c.path)
		if c.want == "" && w.Len() != 0 || !strings.Contains(w.String(), c.want) {
			t.Errorf("%q: %q", c.path, w.String())
		}
		if len(s.Shows()) != 0 {
			t.Fatal("decrypted")
		}
	}
	t.Setenv("PATH", t.TempDir())
	var w bytes.Buffer
	WarnIfNotListed(t.Context(), &w, "work/api")
	if w.String() != "envmgr: gopass was not found in PATH, so \"work/api\" could not be checked; saved anyway\n" {
		t.Fatalf("%q", w.String())
	}
}

func source(t *testing.T, server, app, env string) profile.Source {
	t.Helper()
	norm, err := configsrc.NormalizeServer(server)
	if err != nil {
		t.Fatal(err)
	}
	return profile.Source{Type: profile.SourceConfigServer, Server: norm, App: app, Env: env}
}

func TestSetSource(t *testing.T) {
	st := newStore(t)
	if err := st.SetSecret("dev", "API_KEY", refA); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	src := source(t, "https://config.example.com", "billing", "dev")
	p, err := SetSource(st, "dev", src, SourceOptions{})
	if err != nil || p.Source == nil || *p.Source != src {
		t.Fatalf("%+v %v", p, err)
	}
	got, _ := st.Get("dev")
	if got.Secrets["API_KEY"] != refA || got.Vars["LOCAL"] != "l" || got.Source == nil {
		t.Fatalf("lost local values: %+v", got)
	}

	// An existing source is refused, also an equal one (as `profile add`).
	before := fileOf(t, st, "dev")
	_, err = SetSource(st, "dev", src, SourceOptions{})
	var exists *SourceExistsError
	if !errors.As(err, &exists) || !errors.Is(err, ErrSourceExists) || err.Error() != `profile "dev" already pulls from https://config.example.com billing/dev` {
		t.Fatalf("err %v", err)
	}
	// KeepSame: an equal source is fine and nothing is written.
	if p, err := SetSource(st, "dev", src, SourceOptions{KeepSame: true}); err != nil || p.Source == nil {
		t.Fatalf("%+v %v", p, err)
	}
	if fileOf(t, st, "dev") != before {
		t.Fatal("KeepSame wrote")
	}
	other := source(t, "https://config.example.com", "billing", "prod")
	if _, err := SetSource(st, "dev", other, SourceOptions{KeepSame: true}); !errors.Is(err, ErrSourceExists) {
		t.Fatalf("different source with KeepSame: %v", err)
	}
	if p, err := SetSource(st, "dev", other, SourceOptions{Force: true}); err != nil || *p.Source != other {
		t.Fatalf("force: %+v %v", p, err)
	}
	if _, err := SetSource(st, "../x", src, SourceOptions{}); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestVerifySource(t *testing.T) {
	st := newStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("URL=remote\nLOCAL=remote\n"))
	}))
	defer srv.Close()
	t.Setenv(configsrc.EnvAPIKey, "cfs_test")
	t.Setenv(configsrc.EnvTrustedServers, srv.URL)
	if err := st.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	p, err := SetSource(st, "dev", source(t, srv.URL, "billing", "dev"), SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	n, err := VerifySource(t.Context(), st, p, &warn)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v warn=%q", n, err, warn.String())
	}
	if MergedCount(map[string]string{"A": "1", "B": "2"}, map[string]string{"B": "x", "C": "y"}) != 3 {
		t.Fatal("MergedCount")
	}
}

func TestSaveAPIKey(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ENVMGR_HOME", t.TempDir()) // the login record goes there
	t.Setenv(configsrc.EnvAPIKey, "")
	for _, k := range []string{"", "  ", "\t\n"} {
		if err := SaveAPIKey("https://s", "a", "b", k); !errors.Is(err, ErrEmptyKey) || err.Error() != "empty API key" {
			t.Fatalf("%q: %v", k, err)
		}
	}
	if err := SaveAPIKey("https://s", "a", "b", "  key-1 "); err != nil {
		t.Fatal(err)
	}
	if k, _, err := configsrc.FindKey("https://s", "a", "b"); k != "key-1" || err != nil {
		t.Fatalf("%q %v", k, err)
	}
}

// A source a parent set: the refusal says so, names `config accept` only
// while the parent's values are not accepted, never hints at --force
// (G3-20), and prints the server through prompt.Printable.
func TestSetSourceExistsFromParent(t *testing.T) {
	st := newStore(t)
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}}
	p.AttachSource(source(t, "https://cfg.example.com", "billing", "dev"), true)
	p.RemoteWritten = true
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	src := source(t, "https://config.example.com", "billing", "dev")
	_, err := SetSource(st, "dev", src, SourceOptions{})
	var exists *SourceExistsError
	if !errors.As(err, &exists) || !exists.FromParent || !exists.Marked {
		t.Fatalf("err %v", err)
	}
	want := `profile "dev" already pulls from https://cfg.example.com billing/dev; its source was set by your parent; to let it fetch, review and accept its values with ` + "`envmgr config accept dev`"
	if err.Error() != want {
		t.Fatalf("text %q\nwant %q", err.Error(), want)
	}
	// Accepted: who set it, nothing more.
	p.RemoteWritten = false
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	_, err = SetSource(st, "dev", src, SourceOptions{})
	if err == nil || err.Error() != `profile "dev" already pulls from https://cfg.example.com billing/dev; its source was set by your parent` {
		t.Fatalf("accepted: %v", err)
	}
	// The server is made safe to print whoever set it (the store keeps
	// servers normalized; this is the text's own guard).
	for _, fromParent := range []bool{false, true} {
		e := &SourceExistsError{Profile: "dev", Current: profile.Source{Server: "https://a.test/\x1b[2J\u202e", App: "billing", Env: "dev"}, FromParent: fromParent}
		if msg := e.Error(); strings.ContainsAny(msg, "\x1b\u202e") || strings.Contains(msg, "force") {
			t.Fatalf("text %q", msg)
		}
	}
}
