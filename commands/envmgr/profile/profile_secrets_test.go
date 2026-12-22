package profile

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	store "github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) { os.Exit(resolvetest.Main(m, &fakeGopass)) }

var apiRef = store.SecretRef{Provider: store.ProviderGopass, Path: "work/api", Field: "token"}

func setupRefs(t *testing.T) (*store.Store, *resolvetest.Script) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	st := &store.Store{Dir: dir}
	if err := st.SetSecret("dev", "API_KEY", apiRef); err != nil {
		t.Fatal(err)
	}
	// Any gopass run would be recorded (and would find this fake only).
	return st, fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api"), resolvetest.Field("work/api", "token", "never-read"))
}

func TestShowListsReferencesAndReadsNothing(t *testing.T) {
	_, script := setupRefs(t)
	for _, args := range [][]string{{"show", "dev"}, {"show", "dev", "--reveal"}, {"show", "dev", "--section", "vars"}} {
		out, errOut, err := execute(append([]string{"profile"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		if out != "API_KEY -> gopass work/api field token\n" {
			t.Fatalf("%v: stdout %q", args, out)
		}
		if strings.Contains(errOut, "no variables") || strings.Contains(out+errOut, "never-read") {
			t.Fatalf("%v: stderr %q", args, errOut)
		}
	}
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("show ran gopass: %v", calls)
	}
}

// add --from-config over a profile with references keeps them (one locked
// read-modify-write) and checks only the remote part.
func TestAddFromConfigKeepsReferences(t *testing.T) {
	st, script := setupRefs(t)
	if err := st.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("URL=remote\nLOCAL=remote\n"))
	}))
	defer srv.Close()
	t.Setenv("ENVMGR_CONFIG_API_KEY", "cfs_test")
	t.Setenv("ENVMGR_CONFIG_URL", srv.URL)
	_, errOut, err := execute("profile", "add", "dev", "--from-config", "billing/dev", "--server", srv.URL)
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "2 local variable(s) in the profile override the remote ones") || !strings.Contains(errOut, "fetched 2 variable(s)") {
		t.Fatalf("stderr %q", errOut)
	}
	p, err := st.Get("dev")
	if err != nil || p.Secrets["API_KEY"] != apiRef || p.Vars["LOCAL"] != "l" || p.Source == nil {
		t.Fatalf("profile %+v %v", p, err)
	}
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("add ran gopass: %v", calls)
	}
}

func TestProfileHostsRemoveKeepsReferences(t *testing.T) {
	st, _ := setupRefs(t)
	if err := st.SetHost("dev", "10.0.0.5", "a.dev.local", "b.dev.local"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute("profile", "hosts", "remove", "dev", "a.dev.local"); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := execute("profile", "hosts", "remove", "dev", "nope.local"); err != nil || !strings.Contains(errOut, "in profile") {
		t.Fatalf("%v %q", err, errOut)
	}
	if _, _, err := execute("profile", "hosts", "remove", "missing", "a.dev.local"); err == nil || !strings.Contains(err.Error(), `profile "missing" not found`) {
		t.Fatalf("missing profile: %v", err)
	}
	p, err := st.Get("dev")
	if err != nil || p.Secrets["API_KEY"] != apiRef || len(p.Hosts) != 1 || len(p.Hosts[0].Names) != 1 {
		t.Fatalf("profile %+v %v", p, err)
	}
}
