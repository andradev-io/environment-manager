package refresh_test

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/refresh"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
)

const testKey = "cfs_refresh_test_key_0123456789"

func execute(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	refresh.CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetIn(strings.NewReader(""))
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

// fakeServer answers GET /config/billing/dev with the body in body (status
// in status), only for the test key.
type fakeServer struct {
	url      string
	body     atomic.Value
	status   atomic.Int32
	requests atomic.Int32
}

func newServer(t *testing.T, body string) *fakeServer {
	t.Helper()
	f := &fakeServer{}
	f.body.Store(body)
	f.status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if r.URL.Path != "/config/billing/dev" || r.Header.Get("X-Api-Key") != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if s := int(f.status.Load()); s != http.StatusOK {
			w.WriteHeader(s)
			return
		}
		fmt.Fprint(w, f.body.Load().(string))
	}))
	t.Cleanup(srv.Close)
	norm, err := configsrc.NormalizeServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.url = norm
	return f
}

// setup is a temporary envmgr home with profile "dev" sourced from server
// (plus the local variable LOCAL), the env key trusted for that server, the
// in-memory key store, and a shell with no profile.
func TestMain(m *testing.M) {
	// The tests compare the code without the Git Bash in-shell copies.
	os.Unsetenv("MSYSTEM")
	os.Exit(m.Run())
}

func setup(t *testing.T, server string) *profile.Store {
	t.Helper()
	keyring.MockInit()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, k := range []string{shell.EnvProfile, shell.EnvVars, shell.EnvPinned, shell.EnvRev, "API_URL", "LOCAL", "NEW", shell.PrevPrefix + "API_URL", shell.PrevPrefix + "LOCAL", shell.PrevPrefix + "NEW"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv(configsrc.EnvAPIKey, testKey)
	t.Setenv(configsrc.EnvServer, server)
	t.Setenv(configsrc.EnvTrustedServers, "")
	t.Setenv(configsrc.EnvTimeout, "10s")
	st := &profile.Store{Dir: home}
	p := profile.Profile{Name: "dev", Vars: map[string]string{"LOCAL": "l"}}
	if server != "" {
		p.Source = &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}
	}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	return st
}

// activeShell makes this process look like a shell that applied "dev" with
// API_URL=old (and "orig" from before the first activation).
func activeShell(t *testing.T, st *profile.Store, pinned bool) {
	t.Helper()
	p, err := st.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(shell.EnvProfile, "dev")
	t.Setenv(shell.EnvVars, "API_URL,LOCAL")
	t.Setenv(shell.EnvRev, p.Revision())
	t.Setenv("API_URL", "old")
	t.Setenv("LOCAL", "l")
	t.Setenv(shell.PrevPrefix+"API_URL", "orig")
	if pinned {
		t.Setenv(shell.EnvPinned, "1")
	}
}

func revision(t *testing.T, st *profile.Store) string {
	t.Helper()
	p, err := st.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	return p.Revision()
}

func TestRefreshAppliesAChangedValueAndKeepsThePin(t *testing.T) {
	cases := []struct {
		shell  string
		pinned bool
		want   []string
	}{
		{"bash", false, []string{"export API_URL='new'\n", "export NEW='n'\n", "export LOCAL='l'\n", "export ENVMGR_PREV_API_URL='orig'\n", "unset ENVMGR_PINNED\n"}},
		{"bash", true, []string{"export API_URL='new'\n", "export NEW='n'\n", "export ENVMGR_PREV_API_URL='orig'\n", "export ENVMGR_PINNED='1'\n"}},
		{"powershell", false, []string{"$env:API_URL = 'new'\n", "$env:NEW = 'n'\n", "$env:ENVMGR_PREV_API_URL = 'orig'\n", "$env:ENVMGR_PINNED = $null\n"}},
		{"powershell", true, []string{"$env:API_URL = 'new'\n", "$env:NEW = 'n'\n", "$env:ENVMGR_PREV_API_URL = 'orig'\n", "$env:ENVMGR_PINNED = '1'\n"}},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s pinned=%v", c.shell, c.pinned), func(t *testing.T) {
			srv := newServer(t, "API_URL=new\nNEW=n\n")
			st := setup(t, srv.url)
			activeShell(t, st, c.pinned)
			out, errOut, err := execute("refresh", "--shell", c.shell)
			if err != nil {
				t.Fatalf("err=%v stderr=%q", err, errOut)
			}
			rev := revision(t, st)
			want := append(c.want, map[string]string{"bash": "export ENVMGR_REV='" + rev + "'\n", "powershell": "$env:ENVMGR_REV = '" + rev + "'\n"}[c.shell])
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in:\n%s", w, out)
				}
			}
			if !strings.Contains(errOut, `refreshed profile "dev" from billing/dev (3 variables, 2 changed in this shell)`) {
				t.Errorf("stderr %q", errOut)
			}
			if strings.Contains(errOut, "new") || strings.Contains(out+errOut, testKey) {
				t.Errorf("a value or the key reached the output: %q %q", out, errOut)
			}
			if srv.requests.Load() != 1 {
				t.Errorf("%d requests", srv.requests.Load())
			}
		})
	}
}

// parseBash applies the bash code that refresh printed to env.
func parseBash(t *testing.T, env map[string]string, code string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(code), "\n") {
		switch {
		case strings.HasPrefix(line, "unset "):
			delete(env, strings.TrimPrefix(line, "unset "))
		case strings.HasPrefix(line, "export "):
			name, value, _ := strings.Cut(strings.TrimPrefix(line, "export "), "=")
			env[name] = strings.Trim(value, "'")
		default:
			t.Fatalf("unexpected line %q", line)
		}
	}
}

// After the refresh is evaluated, the prompt hook's sync finds the shell up
// to date (ENVMGR_REV is the stored revision): it neither reapplies the
// profile nor fetches again, and the new value stays.
func TestRefreshedShellIsUpToDateForTheHook(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned=%v", pinned), func(t *testing.T) {
			srv := newServer(t, "API_URL=new\n")
			st := setup(t, srv.url)
			activeShell(t, st, pinned)
			out, _, err := execute("refresh", "--shell", "bash")
			if err != nil {
				t.Fatal(err)
			}
			env := map[string]string{}
			for _, k := range []string{shell.EnvProfile, shell.EnvVars, shell.EnvRev, shell.EnvPinned, "API_URL", "LOCAL", shell.PrevPrefix + "API_URL"} {
				if v, ok := os.LookupEnv(k); ok {
					env[k] = v
				}
			}
			parseBash(t, env, out)
			if env["API_URL"] != "new" || shell.Pinned(shell.MapLookup(env)) != pinned {
				t.Fatalf("after refresh: %v", env)
			}
			sel := selected.For(st)
			if err := sel.Set("dev"); err != nil {
				t.Fatal(err)
			}
			res, err := sel.Sync(shell.Bash, shell.MapLookup(env), false)
			if err != nil || res.Decision.Action != selected.NoChange || res.Code != "" {
				t.Fatalf("sync after refresh: %+v %v", res, err)
			}
			if srv.requests.Load() != 1 {
				t.Errorf("sync fetched again: %d requests", srv.requests.Load())
			}
		})
	}
}

// With no argument and no active profile, refresh says to name one.
func TestRefreshNeedsAnActiveProfileOrAName(t *testing.T) {
	srv := newServer(t, "API_URL=new\n")
	setup(t, srv.url)
	out, _, err := execute("refresh", "--shell", "bash")
	if err == nil || out != "" || !strings.Contains(err.Error(), "no envmgr profile is active in this shell") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestRefreshWithoutSourceFails(t *testing.T) {
	st := setup(t, "")
	activeShell(t, st, false)
	out, _, err := execute("refresh", "--shell", "bash")
	if err == nil || out != "" || !strings.Contains(err.Error(), `profile "dev" has no config-server source`) {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestRefreshUnknownProfile(t *testing.T) {
	srv := newServer(t, "")
	setup(t, srv.url)
	if out, _, err := execute("refresh", "nope", "--shell", "bash"); err == nil || out != "" || !strings.Contains(err.Error(), `profile "nope" not found`) {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// A rejected key or a missing app/env never falls back to the cache: stdout
// stays empty and the shell keeps its values.
func TestRefreshDoesNotUseTheCacheOn4xx(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := newServer(t, "")
			st := setup(t, srv.url)
			if err := (configsrc.Cache{Dir: st.Dir}).Put(srv.url, "billing", "dev", map[string]string{"API_URL": "cached"}, time.Now()); err != nil {
				t.Fatal(err)
			}
			srv.status.Store(int32(status))
			activeShell(t, st, false)
			out, errOut, err := execute("refresh", "--shell", "bash")
			if err == nil || out != "" || strings.Contains(errOut, "cached copy") {
				t.Fatalf("out=%q stderr=%q err=%v", out, errOut, err)
			}
		})
	}
}

// An unavailable server falls back to the cache with a warning, as use does.
func TestRefreshFallsBackToTheCacheWhenTheServerFails(t *testing.T) {
	srv := newServer(t, "")
	st := setup(t, srv.url)
	if err := (configsrc.Cache{Dir: st.Dir}).Put(srv.url, "billing", "dev", map[string]string{"API_URL": "cached"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.status.Store(http.StatusBadGateway)
	activeShell(t, st, true)
	out, errOut, err := execute("refresh", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_URL='cached'\n") || !strings.Contains(out, "export ENVMGR_PINNED='1'\n") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if !strings.Contains(errOut, "using the cached copy of billing/dev") {
		t.Fatalf("stderr %q", errOut)
	}
}

// Naming a profile this shell does not have only fetches it: the cache is
// updated and no code is printed.
func TestRefreshInactiveProfileOnlyFetches(t *testing.T) {
	srv := newServer(t, "API_URL=new\n")
	st := setup(t, srv.url)
	out, errOut, err := execute("refresh", "dev", "--shell", "powershell")
	if err != nil || out != "" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if !strings.Contains(errOut, `it is not active in this shell, so nothing was applied`) || !strings.Contains(errOut, "envmgr use dev --shell powershell | Invoke-Expression") {
		t.Fatalf("stderr %q", errOut)
	}
	if vars, _, ok := (configsrc.Cache{Dir: st.Dir}).Get(srv.url, "billing", "dev"); !ok || vars["API_URL"] != "new" {
		t.Fatalf("cache %v %v", vars, ok)
	}
}

// refusedServer is an address nothing listens on.
func refusedServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

func TestRefreshUnreachableWithoutCacheFails(t *testing.T) {
	st := setup(t, refusedServer(t))
	activeShell(t, st, false)
	out, _, err := execute("refresh", "--shell", "bash")
	if err == nil || out != "" || !strings.Contains(err.Error(), "no cached copy") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

// Code keeps the pin of the shell it reads.
func TestCodeKeepsThePin(t *testing.T) {
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}}
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{shell.EnvProfile: "dev"}, "unset ENVMGR_PINNED\n"},
		{map[string]string{shell.EnvProfile: "dev", shell.EnvPinned: "0"}, "unset ENVMGR_PINNED\n"},
		{map[string]string{shell.EnvProfile: "dev", shell.EnvPinned: "1"}, "export ENVMGR_PINNED='1'\n"},
	} {
		code, err := refresh.Code(shell.Bash, shell.MapLookup(c.env), p)
		if err != nil || !strings.Contains(code, c.want) || !strings.Contains(code, "export A='1'\n") {
			t.Errorf("%v: %q %v", c.env, code, err)
		}
	}
}
