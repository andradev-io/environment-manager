package profile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fileOf(t *testing.T, s *Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.Dir, "profiles", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// markedStore has "dev" as a parent writes it: a literal, a hosts entry and
// the mark.
func markedStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	err := s.WithLock(func(l Locked) error {
		return l.Save(Profile{Name: "dev", Vars: map[string]string{"HTTPS_PROXY": "http://parent.invalid:3128"},
			Hosts: []HostEntry{{IP: "10.6.6.6", Names: []string{"api.dev.local"}}}, RemoteWritten: true})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Files without the mark are written byte for byte as before it existed.
func TestUnmarkedFileBytesUnchanged(t *testing.T) {
	s := newStore(t)
	const old = "{\n  \"name\": \"dev\",\n  \"vars\": {\n    \"!requires-secrets\": \"\",\n    \"A\": \"1\"\n  },\n" +
		"  \"hosts\": [\n    {\n      \"ip\": \"10.0.0.1\",\n      \"names\": [\n        \"a.local\"\n      ]\n    }\n  ],\n" +
		"  \"secrets\": {\n    \"K\": {\n      \"provider\": \"gopass\",\n      \"path\": \"work/api/dev\"\n    }\n  }\n}"
	writeRaw(t, s, "dev", old)
	p, err := s.Get("dev")
	if err != nil || p.RemoteWritten {
		t.Fatalf("%+v %v", p, err)
	}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if got := fileOf(t, s, "dev"); got != old {
		t.Fatalf("file changed:\n%s", got)
	}
	if err := s.Save(Profile{Name: "plain", Vars: map[string]string{"A": "1"}}); err != nil {
		t.Fatal(err)
	}
	if got := fileOf(t, s, "plain"); got != "{\n  \"name\": \"plain\",\n  \"vars\": {\n    \"A\": \"1\"\n  }\n}" {
		t.Fatalf("plain file:\n%s", got)
	}
}

func TestMarkPersists(t *testing.T) {
	s := markedStore(t)
	if !strings.Contains(fileOf(t, s, "dev"), `"remoteWritten": true`) {
		t.Fatal("mark not on disk")
	}
	if p, err := s.Get("dev"); err != nil || !p.RemoteWritten {
		t.Fatalf("%+v %v", p, err)
	}
}

func assertRemoteWrittenRefusal(t *testing.T, err error) {
	t.Helper()
	var rw *RemoteWrittenError
	if !errors.Is(err, ErrRemoteWritten) || !errors.As(err, &rw) || rw.Profile != "dev" {
		t.Fatalf("not a RemoteWrittenError: %v", err)
	}
}

func TestSetSecretRefusedOnMarkedProfile(t *testing.T) {
	s := markedStore(t)
	before := fileOf(t, s, "dev")
	assertRemoteWrittenRefusal(t, s.SetSecret("dev", "API_KEY", gopassRef))
	assertRemoteWrittenRefusal(t, s.WithLock(func(l Locked) error { return l.SetSecret("dev", "API_KEY", gopassRef) }))
	// Replacing the parent's literal by a reference is refused the same way.
	assertRemoteWrittenRefusal(t, s.SetSecret("dev", "HTTPS_PROXY", gopassRef))
	// So is a Save that would put references in a marked profile.
	p, _ := s.Get("dev")
	p.Secrets = map[string]SecretRef{"API_KEY": gopassRef}
	assertRemoteWrittenRefusal(t, s.Save(p))
	if fileOf(t, s, "dev") != before {
		t.Fatal("marked profile changed")
	}
}

func TestSetSecretAcceptedClearsTheMark(t *testing.T) {
	s := markedStore(t)
	if err := s.SetSecretAccepted("dev", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
	p, err := s.Get("dev")
	if err != nil || p.RemoteWritten || p.Secrets["API_KEY"] != gopassRef || p.Vars["HTTPS_PROXY"] == "" || len(p.Hosts) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if strings.Contains(fileOf(t, s, "dev"), "remoteWritten") {
		t.Fatal("mark still on disk")
	}
	// Further references are plain local edits now.
	if err := s.SetSecret("dev", "DB_PASS", gopassRef); err != nil {
		t.Fatal(err)
	}
	// On an unmarked or missing profile it is SetSecret.
	if err := s.SetSecretAccepted("new", "K", gopassRef); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get("new"); p.Secrets["K"] != gopassRef || p.RemoteWritten {
		t.Fatalf("%+v", p)
	}
}

// Local edits keep the mark: values chosen elsewhere may remain.
func TestLocalEditsKeepTheMark(t *testing.T) {
	s := markedStore(t)
	edits := map[string]func() error{
		"set":        func() error { return s.SetVar("dev", "LOCAL", "1") },
		"unset":      func() error { return s.UnsetVar("dev", "LOCAL") },
		"unset all":  func() error { return s.UnsetVar("dev", "HTTPS_PROXY") },
		"host":       func() error { return s.SetHost("dev", "10.0.0.2", "b.local") },
		"unset host": func() error { return s.UnsetHost("dev", "api.dev.local") },
	}
	for _, label := range []string{"set", "unset", "unset all", "host", "unset host"} {
		if err := edits[label](); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if p, err := s.Get("dev"); err != nil || !p.RemoteWritten {
			t.Fatalf("%s dropped the mark: %+v %v", label, p, err)
		}
		assertRemoteWrittenRefusal(t, s.SetSecret("dev", "API_KEY", gopassRef))
	}
}

func TestRemoteVariantsMark(t *testing.T) {
	s := newStore(t)
	if err := s.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithLock(func(l Locked) error { return l.UnsetVarFromRemote("dev", "NOPE") }); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get("dev"); !p.RemoteWritten || p.Vars["A"] != "1" {
		t.Fatalf("unset from remote: %+v", p)
	}
	if err := s.WithLock(func(l Locked) error { return l.SetVarFromRemote("other", "B", "2") }); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get("other"); !p.RemoteWritten || p.Vars["B"] != "2" {
		t.Fatalf("set from remote: %+v", p)
	}
	err := s.WithLock(func(l Locked) error { return l.UnsetVarFromRemote("missing", "B") })
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("unset of a missing profile: %v", err)
	}
	if _, err := s.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal("unset created a profile")
	}
}

func TestDeleteRemovesTheMark(t *testing.T) {
	s := markedStore(t)
	if err := s.Delete("dev"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret("dev", "API_KEY", gopassRef); err != nil {
		t.Fatal(err)
	}
}

func TestResolvedKeepsTheMarkInMemoryOnly(t *testing.T) {
	s := markedStore(t)
	p, _ := s.Get("dev")
	if r := p.Resolved(nil); !r.RemoteWritten {
		t.Fatal("Resolved dropped the mark")
	}
}
