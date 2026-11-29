package set

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestSetOverAReferenceSaysItReplacedIt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &profile.Store{Dir: dir}
	if err := st.SetSecret("dev", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api", Field: "token"}); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := execute("set", "dev", "API_KEY", "--gopass")
	if err != nil || !strings.Contains(errOut, `API_KEY in profile "dev" was a reference to gopass work/api field token; replaced it with the literal value`) {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	p, _ := st.Get("dev")
	if p.HasSecrets() || p.Vars["API_KEY"] != "--gopass" {
		t.Fatalf("profile %+v", p)
	}
	// A plain set says nothing about references.
	if _, errOut, _ := execute("set", "dev", "OTHER", "x"); strings.Contains(errOut, "reference") {
		t.Fatalf("stderr %q", errOut)
	}
}

// Names differing only by case are one variable for a reference: set
// replaces it and names the exact reference it removed.
func TestSetOverACaseVariantReferenceReplacesIt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &profile.Store{Dir: dir}
	if err := st.SetSecret("dev", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("dev", "OTHER", "o"); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := execute("set", "dev", "api_key", "x")
	if err != nil {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if !strings.Contains(errOut, `removed the reference API_KEY (to gopass work/api) from profile "dev"; the literal api_key replaces it`) {
		t.Fatalf("stderr %q", errOut)
	}
	p, err := st.Get("dev")
	if err != nil || p.HasSecrets() || p.Vars["api_key"] != "x" || p.Vars["OTHER"] != "o" || len(p.Vars) != 2 {
		t.Fatalf("profile %+v %v", p, err)
	}
	// Literals differing only by case stay distinct (Unix variables).
	if _, errOut, err := execute("set", "dev", "Api_Key", "y"); err != nil || strings.Contains(errOut, "removed") {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if p, _ := st.Get("dev"); p.Vars["api_key"] != "x" || p.Vars["Api_Key"] != "y" {
		t.Fatalf("profile %+v", p)
	}
}

func TestSetHelpMentionsSecretsRef(t *testing.T) {
	out, _, err := execute("set", "--help")
	if err != nil || !strings.Contains(out, "envmgr secrets ref") {
		t.Fatalf("%v %q", err, out)
	}
}
