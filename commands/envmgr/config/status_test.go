package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
)

const (
	statusKey   = "cfs_status_test_key_0123456789"
	storedKey2  = "cfs_stored_key_9876543210abcdef"
	secretValue = "s3cret-value-never-printed"
)

// statusServer answers /config/billing/dev with status and body when the
// request carries wantKey, 401 otherwise, and counts requests.
type statusServer struct {
	url      string
	requests atomic.Int32
}

func newStatusServer(t *testing.T, wantKey string, status int, body string) *statusServer {
	t.Helper()
	s := &statusServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if r.Header.Get("X-Api-Key") != wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	norm, err := configsrc.NormalizeServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.url = norm
	return s
}

// statusHome is a temporary envmgr home with the in-memory key store and no
// key, server or trust list in the environment.
func statusHome(t *testing.T) *profile.Store {
	t.Helper()
	mockKeys(t)
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	t.Setenv(configsrc.EnvServer, "")
	t.Setenv(configsrc.EnvTrustedServers, "")
	t.Setenv(configsrc.EnvTimeout, "10s")
	return &profile.Store{Dir: home}
}

func addSourced(t *testing.T, st *profile.Store, name, server string) {
	t.Helper()
	p := profile.Profile{Name: name, Vars: map[string]string{"LOCAL": "local-value"}}
	if server != "" {
		p.Source = &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}
	}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
}

func trustEnvKey(t *testing.T, server string) {
	t.Helper()
	t.Setenv(configsrc.EnvAPIKey, statusKey)
	t.Setenv(configsrc.EnvServer, server)
}

func runStatus(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	out, errOut, err := execute(strings.NewReader(""), append([]string{"config", "status"}, args...)...)
	for _, secret := range []string{statusKey, storedKey2, secretValue, "local-value"} {
		if strings.Contains(out+errOut, secret) {
			t.Fatalf("%q reached the output:\n%s\n%s", secret, out, errOut)
		}
	}
	return out, errOut, err
}

func wantExit1(t *testing.T, err error) {
	t.Helper()
	var xe *exitcode.Error
	if !errors.As(err, &xe) || xe.Code != exitcode.Failed || xe.Err != nil {
		t.Fatalf("want a silent exit 1, got %v", err)
	}
}

func decode(t *testing.T, out string) statusReport {
	t.Helper()
	var r statusReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v in:\n%s", err, out)
	}
	return r
}

func TestStatusOK(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusOK, "API_URL="+secretValue+"\nB=2\n")
	addSourced(t, st, "dev", srv.url)
	trustEnvKey(t, srv.url)
	out, errOut, err := runStatus(t)
	if err != nil || errOut != "" {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	for _, want := range []string{
		"profile dev (billing/dev on " + srv.url + ")\n",
		"  key:        $ENVMGR_CONFIG_API_KEY (trusted server)\n",
		"  trusted:    yes",
		"  server:     reachable (HTTP 200)\n",
		"  accepted:   yes\n",
		"  variables:  2\n",
		"  cache:      none\n",
		"  status:     OK\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if srv.requests.Load() != 1 {
		t.Errorf("%d requests", srv.requests.Load())
	}
	// The offline cache is not written (decision G-M1: only the status file
	// the admin panel reads is).
	if _, err := (configsrc.Cache{Dir: st.Dir}).Load(srv.url, "billing", "dev"); !errors.Is(err, configsrc.ErrNoCache) {
		t.Errorf("cache written: %v", err)
	}
	if s, ok := configsrc.ReadStatus(st.Dir, srv.url, "billing", "dev"); !ok || s.KeyState != configsrc.KeyEnv || s.LastOkAt == nil {
		t.Errorf("status not recorded: %+v %v", s, ok)
	}
}

func TestStatusRejectedKey(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			st := statusHome(t)
			srv := newStatusServer(t, statusKey, status, "")
			addSourced(t, st, "dev", srv.url)
			trustEnvKey(t, srv.url)
			out, _, err := runStatus(t, "dev", "--json")
			wantExit1(t, err)
			r := decode(t, out)
			p := r.Profiles[0]
			if r.OK || p.OK || !p.Reachable || p.HTTPStatus != status || p.KeyAccepted == nil || *p.KeyAccepted || p.Variables != nil || len(p.Problems) != 1 {
				t.Fatalf("%+v", p)
			}
		})
	}
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusUnauthorized, "")
	addSourced(t, st, "dev", srv.url)
	trustEnvKey(t, srv.url)
	out, _, err := runStatus(t)
	wantExit1(t, err)
	for _, want := range []string{"  server:     reachable (HTTP 401)\n", "  accepted:   no\n", "  problem:    billing/dev: config server rejected the API key"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestStatusServerError(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusBadGateway, "")
	addSourced(t, st, "dev", srv.url)
	trustEnvKey(t, srv.url)
	out, _, err := runStatus(t, "--json")
	wantExit1(t, err)
	p := decode(t, out).Profiles[0]
	if !p.Reachable || p.HTTPStatus != http.StatusBadGateway || p.KeyAccepted != nil {
		t.Fatalf("%+v", p)
	}
}

func TestStatusUnreachable(t *testing.T) {
	st := statusHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := "http://" + ln.Addr().String()
	ln.Close()
	addSourced(t, st, "dev", server)
	trustEnvKey(t, server)
	at := time.Now().Add(-90 * time.Minute)
	if err := (configsrc.Cache{Dir: st.Dir}).Put(server, "billing", "dev", map[string]string{"API_URL": secretValue}, at); err != nil {
		t.Fatal(err)
	}
	out, _, err := runStatus(t)
	wantExit1(t, err)
	for _, want := range []string{"  server:     unreachable\n", "  cache:      present, fetched ", "(1h30m0s ago)", "refused the connection"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "accepted:") {
		t.Errorf("key judged without an answer:\n%s", out)
	}
}

// $ENVMGR_CONFIG_API_KEY is not sent to a server that is not trusted: with
// nothing stored no request is made; with a stored key, that key is sent.
func TestStatusUntrustedEnvKeyIsWithheld(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, storedKey2, http.StatusOK, "A=1\n")
	addSourced(t, st, "dev", srv.url)
	t.Setenv(configsrc.EnvAPIKey, statusKey)
	t.Setenv(configsrc.EnvServer, "https://other.example.com")

	out, _, err := runStatus(t, "--json")
	wantExit1(t, err)
	p := decode(t, out).Profiles[0]
	if p.KeySource != KeyEnvWithheld || !p.EnvKeyWithheld || p.ServerTrusted || p.Requested || p.Reachable || p.HTTPStatus != 0 || p.KeyAccepted != nil {
		t.Fatalf("%+v", p)
	}
	if srv.requests.Load() != 0 {
		t.Fatalf("a request was made: %d", srv.requests.Load())
	}
	if !strings.Contains(p.Problems[0], configsrc.EnvTrustedServers) {
		t.Fatalf("problem %q", p.Problems[0])
	}
	out, _, _ = runStatus(t)
	if !strings.Contains(out, "  server:     not contacted (no key to send)\n") || !strings.Contains(out, "withheld (server not trusted) and nothing stored") {
		t.Fatalf("text:\n%s", out)
	}

	if err := configsrc.SaveKey(srv.url, "billing", "dev", storedKey2); err != nil {
		t.Fatal(err)
	}
	out, _, err = runStatus(t, "--json")
	if err != nil {
		t.Fatalf("with a stored key: %v\n%s", err, out)
	}
	p = decode(t, out).Profiles[0]
	if p.KeySource != KeyStored || !p.EnvKeyWithheld || !p.OK || p.HTTPStatus != 200 {
		t.Fatalf("%+v", p)
	}
}

func TestStatusNoKey(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusOK, "")
	addSourced(t, st, "dev", srv.url)
	out, _, err := runStatus(t, "--json")
	wantExit1(t, err)
	p := decode(t, out).Profiles[0]
	if p.KeySource != KeyNone || p.Requested || srv.requests.Load() != 0 || !strings.Contains(p.Problems[0], `"envmgr config login --profile dev"`) || strings.Contains(p.Problems[0], "--server") {
		t.Fatalf("%+v", p)
	}
}

// Skipped names are reported by name only (quoted in the text report), and
// they do not make the profile fail.
func TestStatusSkippedNames(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusOK, "OK_VAR=1\nPATH="+secretValue+"\nLD_PRELOAD=x\nENVMGR_PROFILE=y\nbad-name=z\n")
	addSourced(t, st, "dev", srv.url)
	trustEnvKey(t, srv.url)
	out, _, err := runStatus(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	p := decode(t, out).Profiles[0]
	got := append([]string(nil), p.Skipped...)
	sort.Strings(got)
	if strings.Join(got, ",") != "ENVMGR_PROFILE,LD_PRELOAD,PATH,bad-name" || *p.Variables != 1 || !p.OK {
		t.Fatalf("%+v", p)
	}
	out, _, _ = runStatus(t)
	if !strings.Contains(out, `  skipped:    `) || !strings.Contains(out, `"PATH"`) || !strings.Contains(out, `"bad-name"`) {
		t.Fatalf("text:\n%s", out)
	}
}

// The --json document: the same keys for every profile, always present, in a
// stable shape.
func TestStatusJSONShape(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusOK, "A=1\n")
	addSourced(t, st, "dev", srv.url)
	addSourced(t, st, "plain", "") // no source: left out without an argument
	// Another env: not cached, and the server answers it 200 too.
	if err := st.Save(profile.Profile{Name: "zz", Source: &profile.Source{Type: profile.SourceConfigServer, Server: srv.url, App: "billing", Env: "prod"}}); err != nil {
		t.Fatal(err)
	}
	trustEnvKey(t, srv.url)
	fetched := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := (configsrc.Cache{Dir: st.Dir}).Put(srv.url, "billing", "dev", map[string]string{"A": secretValue}, fetched); err != nil {
		t.Fatal(err)
	}
	defer func(old func() time.Time) { now = old }(now)
	now = func() time.Time { return fetched.Add(2 * time.Hour) }

	out, _, err := runStatus(t, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	if keys := sortedKeys(raw); keys != "ok,profiles" || raw["ok"] != true {
		t.Fatalf("top level %s: %v", keys, raw)
	}
	profiles := raw["profiles"].([]any)
	if len(profiles) != 2 {
		t.Fatalf("%d profiles", len(profiles))
	}
	const want = "app,cache,env,envKeyWithheld,httpStatus,keyAccepted,keySource,ok,problems,profile,reachable,requested,server,serverTrusted,skipped,variables"
	for _, p := range profiles {
		m := p.(map[string]any)
		if keys := sortedKeys(m); keys != want {
			t.Fatalf("profile keys %s", keys)
		}
		if keys := sortedKeys(m["cache"].(map[string]any)); keys != "ageSeconds,fetchedAt,state" {
			t.Fatalf("cache keys %s", keys)
		}
		if _, ok := m["skipped"].([]any); !ok {
			t.Fatalf("skipped is not an array: %v", m["skipped"])
		}
		if _, ok := m["problems"].([]any); !ok {
			t.Fatalf("problems is not an array: %v", m["problems"])
		}
	}
	dev := profiles[0].(map[string]any)
	cache := dev["cache"].(map[string]any)
	if dev["profile"] != "dev" || dev["keySource"] != "env" || dev["httpStatus"] != 200.0 || dev["variables"] != 1.0 || dev["keyAccepted"] != true ||
		cache["state"] != "present" || cache["fetchedAt"] != "2026-12-20T10:00:00Z" || cache["ageSeconds"] != 7200.0 {
		t.Fatalf("dev %v", dev)
	}
	zz := profiles[1].(map[string]any)["cache"].(map[string]any)
	if zz["state"] != "absent" || zz["fetchedAt"] != nil || zz["ageSeconds"] != nil {
		t.Fatalf("zz cache %v", zz)
	}
}

// The cache seam: a stat that cannot tell reports "unknown".
func TestStatusCacheUnknown(t *testing.T) {
	st := statusHome(t)
	srv := newStatusServer(t, statusKey, http.StatusOK, "A=1\n")
	addSourced(t, st, "dev", srv.url)
	trustEnvKey(t, srv.url)
	defer func(old func(configsrc.Cache, string, string, string) CacheState) { statCache = old }(statCache)
	statCache = func(configsrc.Cache, string, string, string) CacheState { return CacheState{State: CacheUnknown} }
	out, _, err := runStatus(t)
	if err != nil || !strings.Contains(out, "  cache:      unknown\n") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestStatusNamedProfileProblems(t *testing.T) {
	st := statusHome(t)
	addSourced(t, st, "plain", "")
	out, _, err := runStatus(t, "plain")
	wantExit1(t, err)
	if !strings.Contains(out, `problem:    profile "plain" has no config-server source`) {
		t.Fatalf("%s", out)
	}
	out, _, err = runStatus(t, "nope", "--json")
	wantExit1(t, err)
	if p := decode(t, out).Profiles[0]; p.Profile != "nope" || !strings.Contains(p.Problems[0], "not found") {
		t.Fatalf("%+v", p)
	}
}

func TestStatusNoSourcedProfiles(t *testing.T) {
	st := statusHome(t)
	addSourced(t, st, "plain", "")
	out, errOut, err := runStatus(t)
	if err != nil || out != "" || errOut != "envmgr: no profile has a config-server source\n" {
		t.Fatalf("err=%v out=%q stderr=%q", err, out, errOut)
	}
	out, _, err = runStatus(t, "--json")
	if err != nil || strings.TrimSpace(out) != "{\n  \"ok\": true,\n  \"profiles\": []\n}" {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

func sortedKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}
