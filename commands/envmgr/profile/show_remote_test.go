package profile

import (
	"strings"
	"testing"

	store "github.com/andradev-io/environment-manager/internal/profile"
)

func TestShowNotesProfileWrittenFromAnotherMachine(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &store.Store{Dir: dir}
	if err := st.Save(store.Profile{Name: "dev", Vars: map[string]string{"API_URL": "https://parent.invalid"}, RemoteWritten: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("local", "A", "1"); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute("profile", "show", "dev")
	if err != nil || out != "API_URL=********\n" {
		t.Fatalf("%v %q", err, out)
	}
	if !strings.Contains(errOut, "written from another machine") || !strings.Contains(errOut, "--accept-parent-values") {
		t.Fatalf("no note: %q", errOut)
	}
	if _, errOut, _ := execute("profile", "show", "local"); strings.Contains(errOut, "another machine") {
		t.Fatalf("note on a local profile: %q", errOut)
	}
}
