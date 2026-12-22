package profile

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	store "github.com/andradev-io/environment-manager/internal/profile"
	"github.com/zalando/go-keyring"
)

// configServer counts requests and answers one variable; trusted makes
// $ENVMGR_CONFIG_API_KEY go to it (ENVMGR_CONFIG_URL).
func configServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32, *store.Store) {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if status != http.StatusOK {
			http.Error(w, "x", status)
			return
		}
		w.Write([]byte("REMOTE=1\n"))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ENVMGR_CONFIG_API_KEY", "cfs_test")
	t.Setenv("ENVMGR_CONFIG_URL", srv.URL)
	t.Setenv("ENVMGR_CONFIG_TRUSTED_SERVERS", "")
	return srv, &hits, &store.Store{Dir: dir}
}

func cacheFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "cache", "config", "*.json"))
	// The status files beside the cache (admin panel phase G) are no cache.
	var out []string
	for _, f := range m {
		if !strings.HasSuffix(f, ".status.json") {
			out = append(out, f)
		}
	}
	return out
}

// --no-verify saves the source and makes no request, so nothing is cached.
func TestAddNoVerifyMakesNoRequest(t *testing.T) {
	_, hits, st := configServer(t, http.StatusOK)
	_, errOut, err := execute("profile", "add", "cfg", "--from-config", "billing/dev", "--no-verify")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if hits.Load() != 0 {
		t.Fatalf("--no-verify made %d request(s)", hits.Load())
	}
	if strings.Contains(errOut, "fetched") {
		t.Fatalf("stderr claims a fetch: %q", errOut)
	}
	p, err := st.Get("cfg")
	if err != nil || p.Source == nil || p.Source.App != "billing" || p.Source.Env != "dev" {
		t.Fatalf("profile %+v %v", p, err)
	}
	if files := cacheFiles(t, st.Dir); len(files) != 0 {
		t.Fatalf("cache written without a fetch: %v", files)
	}
}

// Without --no-verify the same command fetches once and primes the cache.
func TestAddVerifiesAndPrimesTheCache(t *testing.T) {
	_, hits, st := configServer(t, http.StatusOK)
	_, errOut, err := execute("profile", "add", "cfg", "--from-config", "billing/dev")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if hits.Load() != 1 || !strings.Contains(errOut, "fetched 1 variable(s)") {
		t.Fatalf("hits=%d stderr=%q", hits.Load(), errOut)
	}
	if files := cacheFiles(t, st.Dir); len(files) != 1 {
		t.Fatalf("cache files: %v", files)
	}
}

// A failed verification is an error, but the profile is already saved
// (documented: "the profile is still saved"; the gaps review lists it as a
// half-set profile).
func TestAddVerifyFailureKeepsTheSavedProfile(t *testing.T) {
	_, _, st := configServer(t, http.StatusNotFound)
	_, _, err := execute("profile", "add", "cfg", "--from-config", "billing/dev")
	if err == nil || !strings.Contains(err.Error(), "profile saved, but fetching it failed") {
		t.Fatalf("err = %v", err)
	}
	if p, gerr := st.Get("cfg"); gerr != nil || p.Source == nil {
		t.Fatalf("profile %+v %v", p, gerr)
	}
}

// A profile that already has a source keeps it unless --force is given.
func TestAddForceReplacesTheSource(t *testing.T) {
	srv, _, st := configServer(t, http.StatusOK)
	if _, errOut, err := execute("profile", "add", "cfg", "--from-config", "billing/dev", "--no-verify"); err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if err := st.SetVar("cfg", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}

	_, _, err := execute("profile", "add", "cfg", "--from-config", "billing/stg", "--no-verify")
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("replacing a source without --force: %v", err)
	}
	if p, _ := st.Get("cfg"); p.Source == nil || p.Source.Env != "dev" {
		t.Fatalf("the source changed without --force: %+v", p.Source)
	}

	if _, errOut, err := execute("profile", "add", "cfg", "--from-config", "billing/stg", "--no-verify", "--force"); err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	p, err := st.Get("cfg")
	if err != nil || p.Source == nil || p.Source.Env != "stg" || p.Source.Server != srv.URL {
		t.Fatalf("after --force: %+v %v", p.Source, err)
	}
	if p.Vars["LOCAL"] != "l" {
		t.Fatalf("--force dropped the local variables: %v", p.Vars)
	}
}

// --server wins over $ENVMGR_CONFIG_URL; with neither the command says what
// to set and saves nothing.
func TestAddServerFlagAndEnv(t *testing.T) {
	_, _, st := configServer(t, http.StatusOK)
	other := "https://other.example.com"
	// The env key is not trusted for "other": the command must not fail on
	// that, it just has no key to verify with.
	_, errOut, err := execute("profile", "add", "o", "--from-config", "billing/dev", "--server", other, "--no-verify")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if p, _ := st.Get("o"); p.Source == nil || p.Source.Server != other {
		t.Fatalf("source %+v", p.Source)
	}

	t.Setenv("ENVMGR_CONFIG_URL", "")
	_, _, err = execute("profile", "add", "none", "--from-config", "billing/dev", "--no-verify")
	if err == nil || !strings.Contains(err.Error(), "ENVMGR_CONFIG_URL") {
		t.Fatalf("no server: %v", err)
	}
	if _, gerr := st.Get("none"); gerr == nil {
		t.Fatal("a profile was saved without a server")
	}
}
