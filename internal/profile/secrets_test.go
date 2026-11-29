package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var gopassRef = SecretRef{Provider: ProviderGopass, Path: "work/api/dev"}

func readProfileFile(t *testing.T, s *Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.Dir, "profiles", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestValidateSecrets(t *testing.T) {
	cases := []struct {
		name string
		p    Profile
	}{
		{"invalid name", Profile{Name: "x", Secrets: map[string]SecretRef{"A-B": gopassRef}}},
		{"reserved prefix", Profile{Name: "x", Secrets: map[string]SecretRef{"ENVMGR_PROFILE": gopassRef}}},
		{"reserved prefix lower case", Profile{Name: "x", Secrets: map[string]SecretRef{"envmgr_x": gopassRef}}},
		{"marker as secret name", Profile{Name: "x", Secrets: map[string]SecretRef{SecretsMarker: gopassRef}}},
		{"unknown provider", Profile{Name: "x", Secrets: map[string]SecretRef{"A": {Provider: "vault", Path: "p"}}}},
		{"empty path", Profile{Name: "x", Secrets: map[string]SecretRef{"A": {Provider: ProviderGopass}}}},
		{"control in path", Profile{Name: "x", Secrets: map[string]SecretRef{"A": {Provider: ProviderGopass, Path: "a\nb"}}}},
		{"field flag", Profile{Name: "x", Secrets: map[string]SecretRef{"A": {Provider: ProviderGopass, Path: "p", Field: "-o"}}}},
		{"both maps", Profile{Name: "x", Vars: map[string]string{"A": "1"}, Secrets: map[string]SecretRef{"A": gopassRef}}},
		{"both maps, case differs", Profile{Name: "x", Vars: map[string]string{"api_key": "1"}, Secrets: map[string]SecretRef{"API_KEY": gopassRef}}},
		{"two references, case differs", Profile{Name: "x", Secrets: map[string]SecretRef{"Api_Key": gopassRef, "API_KEY": gopassRef}}},
		{"marker in memory vars", Profile{Name: "x", Vars: map[string]string{SecretsMarker: ""}, Secrets: map[string]SecretRef{"A": gopassRef}}},
	}
	for _, c := range cases {
		if err := c.p.Validate(); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
		if err := newStore(t).Save(c.p); err == nil {
			t.Errorf("%s: saved", c.name)
		}
	}
	ok := Profile{Name: "x", Vars: map[string]string{"URL": "u"}, Secrets: map[string]SecretRef{"API_KEY": gopassRef, "DB_USER": {Provider: ProviderGopass, Path: "work/db", Field: "username"}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid profile refused: %v", err)
	}
}

// previousVarRule is the vars check of every envmgr version before secret
// references, pinned here on purpose (not ValidVar, which may change).
var previousVarRule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func previousLoaderAccepts(t *testing.T, raw string) bool {
	t.Helper()
	var old struct {
		Vars map[string]string `json:"vars"`
	}
	if err := json.Unmarshal([]byte(raw), &old); err != nil {
		t.Fatal(err)
	}
	for k := range old.Vars {
		if !previousVarRule.MatchString(k) {
			return false
		}
	}
	return true
}

func TestSecretsMarkerRoundTrip(t *testing.T) {
	s := newStore(t)
	if err := s.SetVar("dev", "URL", "https://dev.invalid"); err != nil {
		t.Fatal(err)
	}
	before := readProfileFile(t, s, "dev")
	if err := s.SetSecret("dev", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	raw := readProfileFile(t, s, "dev")
	if !strings.Contains(raw, `"`+SecretsMarker+`": ""`) || !strings.Contains(raw, `"secrets"`) {
		t.Fatalf("file without marker or secrets:\n%s", raw)
	}
	if previousLoaderAccepts(t, raw) {
		t.Fatalf("an older envmgr would load this file:\n%s", raw)
	}
	p, err := s.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Vars[SecretsMarker]; ok {
		t.Fatal("marker reached Profile.Vars")
	}
	if !p.HasSecrets() || p.Secrets["API_KEY"] != gopassRef || !reflect.DeepEqual(p.Vars, map[string]string{"URL": "https://dev.invalid"}) {
		t.Fatalf("%+v", p)
	}
	// Re-saving what was loaded keeps exactly one marker and the reference.
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if again := readProfileFile(t, s, "dev"); again != raw {
		t.Fatalf("re-save changed the file:\n%s\n---\n%s", raw, again)
	}
	// Removing the last reference removes the marker: the file is the old format again.
	if err := s.UnsetVar("dev", "API_KEY"); err != nil {
		t.Fatal(err)
	}
	after := readProfileFile(t, s, "dev")
	if after != before || !previousLoaderAccepts(t, after) {
		t.Fatalf("after removing the last reference:\n%s\nwant:\n%s", after, before)
	}
}

func TestProfileWithoutSecretsHasNoMarker(t *testing.T) {
	s := newStore(t)
	if err := s.Save(Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Secrets: map[string]SecretRef{}}); err != nil {
		t.Fatal(err)
	}
	raw := readProfileFile(t, s, "dev")
	if want := "{\n  \"name\": \"dev\",\n  \"vars\": {\n    \"A\": \"1\"\n  }\n}"; raw != want {
		t.Fatalf("got\n%s", raw)
	}
}

func TestMarkerAndSecretsDisagree(t *testing.T) {
	s := newStore(t)
	// Marker without references: the references were lost; never load it.
	writeRaw(t, s, "lost", `{"name":"lost","vars":{"!requires-secrets":"","A":"1"}}`)
	if _, err := s.Get("lost"); err == nil || !strings.Contains(err.Error(), "marked") {
		t.Fatalf("marker without secrets: %v", err)
	}
	// A marker with a value is not ours.
	writeRaw(t, s, "odd", `{"name":"odd","vars":{"!requires-secrets":"x"},"secrets":{"K":{"provider":"gopass","path":"p"}}}`)
	if _, err := s.Get("odd"); err == nil {
		t.Fatal("marker with a value loaded")
	}
	// References without the marker (hand-written): load, and the next save adds it.
	writeRaw(t, s, "hand", `{"name":"hand","vars":{"A":"1"},"secrets":{"K":{"provider":"gopass","path":"p"}}}`)
	p, err := s.Get("hand")
	if err != nil || !p.HasSecrets() || p.Vars["A"] != "1" {
		t.Fatalf("hand-written: %+v %v", p, err)
	}
	if err := s.SetVar("hand", "B", "2"); err != nil {
		t.Fatal(err)
	}
	if raw := readProfileFile(t, s, "hand"); previousLoaderAccepts(t, raw) {
		t.Fatalf("marker not added on save:\n%s", raw)
	}
	// An invalid reference in a file does not load.
	writeRaw(t, s, "badref", `{"name":"badref","vars":{"!requires-secrets":""},"secrets":{"K":{"provider":"vault","path":"p"}}}`)
	if _, err := s.Get("badref"); err == nil {
		t.Fatal("unknown provider loaded")
	}
}

func TestSetSecretSetVarUnsetVar(t *testing.T) {
	s := newStore(t)
	// SetSecret creates the profile.
	if err := s.SetSecret("new", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Get("new"); err != nil || p.Secrets["API_KEY"] != gopassRef || len(p.Vars) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	// SetSecret over a literal replaces it.
	if err := s.SetVar("dev", "API_KEY", "literal"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret("dev", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	p, _ := s.Get("dev")
	if _, ok := p.Vars["API_KEY"]; ok || p.Secrets["API_KEY"] != gopassRef {
		t.Fatalf("SetSecret over literal: %+v", p)
	}
	// SetVar over a reference replaces it.
	if err := s.SetVar("dev", "API_KEY", "again"); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Get("dev"); p.HasSecrets() || p.Vars["API_KEY"] != "again" {
		t.Fatalf("SetVar over reference: %+v", p)
	}
	// UnsetVar removes either kind.
	_ = s.SetSecret("dev", "TOKEN", gopassRef)
	if err := s.UnsetVar("dev", "TOKEN"); err != nil {
		t.Fatal(err)
	}
	if err := s.UnsetVar("dev", "API_KEY"); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Get("dev"); p.HasSecrets() || len(p.Vars) != 0 {
		t.Fatalf("after unset: %+v", p)
	}
	// Invalid input is refused and changes nothing.
	for _, err := range []error{
		s.SetSecret("dev", "A-B", gopassRef),
		s.SetSecret("dev", "ENVMGR_X", gopassRef),
		s.SetSecret("dev", "K", SecretRef{Provider: ProviderGopass}),
		s.SetSecret("../x", "K", gopassRef),
	} {
		if err == nil {
			t.Error("invalid SetSecret accepted")
		}
	}
	// A reference replaces literals and references of its name in any case,
	// and a literal replaces references of its name in any case; literals
	// differing only by case stay distinct.
	_ = s.SetVar("dev", "api_key", "x")
	_ = s.SetVar("dev", "Api_Key", "y")
	if err := s.SetSecret("dev", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Get("dev"); len(p.Vars) != 0 || len(p.Secrets) != 1 || p.Secrets["API_KEY"] != gopassRef {
		t.Fatalf("SetSecret over case variants: %+v", p)
	}
	if err := s.SetSecret("dev", "api_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Get("dev"); len(p.Secrets) != 1 || p.Secrets["api_KEY"] != gopassRef {
		t.Fatalf("SetSecret over a case-variant reference: %+v", p)
	}
	if err := s.SetVar("dev", "api_key", "z"); err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Get("dev"); p.HasSecrets() || len(p.Vars) != 1 || p.Vars["api_key"] != "z" {
		t.Fatalf("SetVar over a case-variant reference: %+v", p)
	}
}

func TestSameVariable(t *testing.T) {
	p := Profile{Vars: map[string]string{"api_key": "1", "Api_Key": "2", "B": "3"}, Secrets: map[string]SecretRef{"API_KEY": gopassRef}}
	lits, refs := p.SameVariable("API_KEY")
	if !reflect.DeepEqual(lits, []string{"Api_Key", "api_key"}) || !reflect.DeepEqual(refs, []string{"API_KEY"}) {
		t.Fatalf("%v %v", lits, refs)
	}
	if lits, refs := p.SameVariable("C"); lits != nil || refs != nil {
		t.Fatalf("%v %v", lits, refs)
	}
}

func TestResolved(t *testing.T) {
	src := Profile{
		Name:    "dev",
		Vars:    map[string]string{"URL": "u", "SAME": "literal"},
		Secrets: map[string]SecretRef{"API_KEY": gopassRef},
		Hosts:   []HostEntry{{IP: "10.0.0.1", Names: []string{"a.local"}}},
		Source:  &Source{Type: SourceConfigServer, Server: "https://c.invalid", App: "a", Env: "e"},
	}
	values := map[string]string{"API_KEY": "s3cr3t", "SAME": "resolved"}
	r := src.Resolved(values)
	if !reflect.DeepEqual(r.Vars, map[string]string{"URL": "u", "SAME": "resolved", "API_KEY": "s3cr3t"}) || r.Secrets != nil || r.HasSecrets() {
		t.Fatalf("resolved %+v", r)
	}
	// The input is untouched and shares nothing mutable with the copy.
	r.Vars["URL"] = "changed"
	r.Hosts[0].Names[0] = "changed.local"
	r.Source.App = "changed"
	if src.Vars["URL"] != "u" || src.Vars["SAME"] != "literal" || len(src.Vars) != 2 || src.Secrets["API_KEY"] != gopassRef ||
		src.Hosts[0].Names[0] != "a.local" || src.Source.App != "a" || values["SAME"] != "resolved" {
		t.Fatalf("input mutated: %+v", src)
	}
	s := newStore(t)
	if err := s.Save(r); !errors.Is(err, ErrResolvedSave) {
		t.Fatalf("Save(resolved) = %v", err)
	}
	err := s.WithLock(func(l Locked) error { return l.Save(r) })
	if !errors.Is(err, ErrResolvedSave) {
		t.Fatalf("Locked.Save(resolved) = %v", err)
	}
	if names, _ := s.List(); len(names) != 0 {
		t.Fatalf("resolved profile reached disk: %v", names)
	}
	// A copy of a resolved profile is still resolved.
	cp := r
	cp.Name = "other"
	if err := s.Save(cp); !errors.Is(err, ErrResolvedSave) {
		t.Fatalf("copy saved: %v", err)
	}
}

func TestWriteReferences(t *testing.T) {
	p := Profile{Name: "dev",
		Vars:    map[string]string{"URL": "https://x", "B_VAR": "b"},
		Secrets: map[string]SecretRef{"API_KEY": gopassRef, "DB_USER": {Provider: ProviderGopass, Path: "work/db/dev", Field: "username"}},
	}
	want := "API_KEY -> gopass work/api/dev\nB_VAR=" + MaskedValue + "\nDB_USER -> gopass work/db/dev field username\nURL=" + MaskedValue + "\n"
	for _, section := range []string{SectionAll, "all", SectionVars} {
		var buf bytes.Buffer
		if err := Write(&buf, p, false, section); err != nil || buf.String() != want {
			t.Fatalf("section %q: %q %v", section, buf.String(), err)
		}
	}
	var buf bytes.Buffer
	_ = Write(&buf, p, true, SectionAll)
	if want := "API_KEY -> gopass work/api/dev\nB_VAR=b\nDB_USER -> gopass work/db/dev field username\nURL=https://x\n"; buf.String() != want {
		t.Fatalf("reveal: %q", buf.String())
	}
	// Only references, with hosts: the variables header is still printed.
	only := Profile{Name: "dev", Secrets: map[string]SecretRef{"API_KEY": gopassRef}, Hosts: []HostEntry{{IP: "10.0.0.1", Names: []string{"a.local"}}}}
	buf.Reset()
	_ = Write(&buf, only, true, SectionAll)
	if want := "# variables\nAPI_KEY -> gopass work/api/dev\n# hosts\n10.0.0.1 a.local\n"; buf.String() != want {
		t.Fatalf("refs and hosts: %q", buf.String())
	}
	buf.Reset()
	_ = Write(&buf, only, false, SectionHosts)
	if buf.String() != "10.0.0.1 a.local\n" {
		t.Fatalf("hosts section: %q", buf.String())
	}
	// No references: byte-identical to the format before references.
	plain := Profile{Name: "dev", Vars: map[string]string{"B": "2", "A": "1"}, Hosts: []HostEntry{{IP: "10.0.0.1", Names: []string{"a.local", "b.local"}, Comment: "c"}}}
	buf.Reset()
	_ = Write(&buf, plain, false, SectionAll)
	if want := "# variables\nA=" + MaskedValue + "\nB=" + MaskedValue + "\n# hosts\n10.0.0.1 a.local b.local  # c\n"; buf.String() != want {
		t.Fatalf("plain: %q", buf.String())
	}
	buf.Reset()
	_ = Write(&buf, Profile{Name: "dev", Vars: map[string]string{"A": "1"}}, true, SectionAll)
	if buf.String() != "A=1\n" {
		t.Fatalf("vars only: %q", buf.String())
	}
}
