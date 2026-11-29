package profile

import (
	"errors"
	"testing"
)

func TestSetVarReplacingReturnsTheRemovedReferences(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	a := SecretRef{Provider: ProviderGopass, Path: "work/a"}
	if err := st.SetSecret("dev", "API_KEY", a); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("dev", "OTHER", "o"); err != nil {
		t.Fatal(err)
	}
	got, err := st.SetVarReplacing("dev", "api_key", "lit")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "API_KEY" || got[0].Ref != a {
		t.Fatalf("replaced %+v", got)
	}
	p, err := st.Get("dev")
	if err != nil || p.HasSecrets() || p.Vars["api_key"] != "lit" || p.Vars["OTHER"] != "o" {
		t.Fatalf("profile %+v %v", p, err)
	}
	// A literal over a literal replaces no reference; case variants of
	// literals stay distinct.
	if got, err := st.SetVarReplacing("dev", "API_KEY", "x"); err != nil || len(got) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if p, _ := st.Get("dev"); p.Vars["api_key"] != "lit" || p.Vars["API_KEY"] != "x" {
		t.Fatalf("profile %+v", p)
	}
}

func TestSetVarReplacingCreatesAndValidates(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	if got, err := st.SetVarReplacing("new", "A", "1"); err != nil || len(got) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if p, err := st.Get("new"); err != nil || p.Vars["A"] != "1" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := st.SetVarReplacing("../evil", "A", "1"); err == nil {
		t.Fatal("bad profile name accepted")
	}
	if _, err := st.SetVarReplacing("new", "1BAD", "1"); err == nil {
		t.Fatal("bad variable name accepted")
	}
	if _, err := st.Get("evil"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get evil: %v", err)
	}
}

// The references reported are the ones the write removed, read under the
// same lock (a remote-written mark is kept, as SetVar does).
func TestLockedSetVarReplacingKeepsRemoteMark(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	if err := st.WithLock(func(l Locked) error { return l.SetVarFromRemote("dev", "A", "1") }); err != nil {
		t.Fatal(err)
	}
	err := st.WithLock(func(l Locked) error {
		_, err := l.SetVarReplacing("dev", "B", "2")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := st.Get("dev"); !p.RemoteWritten || p.Vars["B"] != "2" {
		t.Fatalf("profile %+v", p)
	}
}
