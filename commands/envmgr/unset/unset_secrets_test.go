package unset

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestUnsetRemovesAReference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &profile.Store{Dir: dir}
	if err := st.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("dev", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}); err != nil {
		t.Fatal(err)
	}
	_, errOut, err := execute("unset", "dev", "API_KEY")
	if err != nil || !strings.Contains(errOut, `removed the secret reference API_KEY from profile "dev"`) {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	p, err := st.Get("dev")
	if err != nil || p.HasSecrets() || p.Vars["A"] != "1" {
		t.Fatalf("profile %+v %v", p, err)
	}
	if _, errOut, _ := execute("unset", "dev", "API_KEY"); !strings.Contains(errOut, "not set") {
		t.Fatalf("second unset: %q", errOut)
	}
	if _, _, err := execute("unset", "nope", "API_KEY"); err == nil || !strings.Contains(err.Error(), `profile "nope" not found`) {
		t.Fatalf("missing profile: %v", err)
	}
}

// unset matches the exact name only.
func TestUnsetIsExactName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &profile.Store{Dir: dir}
	if err := st.SetSecret("dev", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := execute("unset", "dev", "api_key"); err != nil || !strings.Contains(errOut, "not set") {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if p, _ := st.Get("dev"); len(p.Secrets) != 1 {
		t.Fatalf("profile %+v", p)
	}
}
