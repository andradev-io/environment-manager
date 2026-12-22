package resolve

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/profile"
)

const gKey = "cfs_parent_test_key_0001"

// gServer is a config server on 127.0.0.1 that counts requests; status
// picks the answer (0: 200 with two variables).
type gServer struct {
	*httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	status int
	keys   []string
}

func newGServer(t *testing.T) *gServer {
	t.Helper()
	g := &gServer{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.hits.Add(1)
		g.mu.Lock()
		st := g.status
		g.keys = append(g.keys, r.Header.Get("X-Api-Key"))
		g.mu.Unlock()
		switch st {
		case 0:
			w.Write([]byte("REMOTE_A=one\nREMOTE_B=two\n"))
		case http.StatusFound:
			http.Redirect(w, r, "https://elsewhere.invalid/", st)
		case -1:
			w.Write([]byte(strings.Repeat("A=1\n", (1<<20)/4+10)))
		case -2:
			time.Sleep(500 * time.Millisecond)
		default:
			w.WriteHeader(st)
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *gServer) set(status int) { g.mu.Lock(); g.status = status; g.mu.Unlock() }

// hooks counts every key lookup; the parent-set path may only call
// AppKeyContext.
type hooks struct {
	app, scoped, ctxKey, plain atomic.Int32
	appKeys                    map[string]string // exact account -> key
	fold                       bool              // the case-folding fake (Windows Credential Manager)
	scopedAnswer               func() (string, string, string, error)
}

func (h *hooks) install(r *Resolver) {
	r.AppKeyContext = func(_ context.Context, server, app, env string) (string, string, error) {
		h.app.Add(1)
		acct := configsrc.Account(server, app, env)
		for k, v := range h.appKeys {
			if k == acct || (h.fold && strings.EqualFold(k, acct)) {
				return v, "the OS credential store", nil
			}
		}
		return "", "", configsrc.ErrNoKey
	}
	r.KeyScopedContext = func(context.Context, string, string, string) (string, string, string, error) {
		h.scoped.Add(1)
		if h.scopedAnswer != nil {
			return h.scopedAnswer()
		}
		return gKey, "$" + configsrc.EnvAPIKey, configsrc.ScopeEnv, nil
	}
	r.KeyContext = func(context.Context, string, string, string) (string, string, error) {
		h.ctxKey.Add(1)
		return gKey, "test", nil
	}
	r.Key = func(string, string, string) (string, string, error) {
		h.plain.Add(1)
		return gKey, "test", nil
	}
}

func (h *hooks) lookups() int32 {
	return h.app.Load() + h.scoped.Load() + h.ctxKey.Load() + h.plain.Load()
}

func gResolver(t *testing.T, dir string) (*Resolver, *hooks) {
	t.Helper()
	t.Setenv(configsrc.EnvAPIKey, "")
	r := &Resolver{Cache: configsrc.Cache{Dir: dir}, Now: func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }}
	h := &hooks{appKeys: map[string]string{}}
	h.install(r)
	return r, h
}

func parentProfile(name, server, app, env string, accepted bool) profile.Profile {
	return profile.Profile{Name: name, Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env},
		SourceFromParent: true, RemoteWritten: !accepted}
}

func personProfile(name, server, app, env string) profile.Profile {
	return profile.Profile{Name: name, Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}}
}

// snapshotStatus is every status file's name and bytes.
func snapshotStatus(t *testing.T, dir string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "cache", "config", "*.status.json"))
	sort.Strings(files)
	var b strings.Builder
	for _, f := range files {
		data, _ := os.ReadFile(f)
		b.WriteString(filepath.Base(f) + "\n" + string(data) + "\n")
	}
	return b.String()
}

func login(t *testing.T, dir, server, app, env string) {
	t.Helper()
	if err := configsrc.RecordLogin(dir, server, app, env, time.Now(), 2*time.Second); err != nil {
		t.Fatal(err)
	}
}

// commandRe finds envmgr commands inside double quotes or backquotes.
var commandRe = regexp.MustCompile("\"(envmgr [^\"]*)\"|`(envmgr [^`]*)`")

// assertNoServerInCommands: no quoted envmgr command of out holds server.
func assertNoServerInCommands(t *testing.T, out, server string) {
	t.Helper()
	for _, m := range commandRe.FindAllStringSubmatch(out, -1) {
		cmd := m[1] + m[2]
		if strings.Contains(cmd, server) || strings.Contains(cmd, "--server") {
			t.Fatalf("a printed command holds the server: %q in\n%s", cmd, out)
		}
	}
}

// A parent-set source with $ENVMGR_CONFIG_API_KEY set and no stored key:
// the 4.5 key error, no request, no lookup, no status file.
func TestParentSourceIgnoresTheEnvironmentKey(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	t.Setenv(configsrc.EnvAPIKey, gKey)
	p := parentProfile("dev", g.URL, "billing", "dev", true)
	_, err := r.Remote(context.Background(), p)
	want := `profile "dev": its config-server source was set by your parent; such a source uses only a key stored for exactly billing/dev on ` + g.URL +
		` (never a server-wide key or $ENVMGR_CONFIG_API_KEY); check that you trust that server, then run "envmgr config login --profile dev"`
	if err == nil || err.Error() != want || !errors.Is(err, configsrc.ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
	if g.hits.Load() != 0 || h.lookups() != 0 || snapshotStatus(t, dir) != "" {
		t.Fatalf("hits %d lookups %d status %q", g.hits.Load(), h.lookups(), snapshotStatus(t, dir))
	}
}

// Only a server-wide key (with or without its login record), or an app/env
// key saved before G (no login record): the gate is closed.
func TestParentSourceGateClosedWithoutExactLogin(t *testing.T) {
	g := newGServer(t)
	for _, c := range []struct {
		name  string
		setup func(dir string, h *hooks)
	}{
		{"server-wide key", func(dir string, h *hooks) { h.appKeys[g.URL] = gKey }},
		{"server-wide key and login", func(dir string, h *hooks) { h.appKeys[g.URL] = gKey; login(t, dir, g.URL, "", "") }},
		{"app key before G", func(dir string, h *hooks) { h.appKeys[configsrc.Account(g.URL, "billing", "dev")] = gKey }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			r, h := gResolver(t, dir)
			c.setup(dir, h)
			before := snapshotStatus(t, dir)
			_, err := r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true))
			var pk *parentKeyError
			if !errors.As(err, &pk) || g.hits.Load() != 0 || h.lookups() != 0 || snapshotStatus(t, dir) != before {
				t.Fatalf("err=%v hits=%d lookups=%d", err, g.hits.Load(), h.lookups())
			}
		})
	}
}

// G3-22: a parent-set source that is not accepted, or whose gate is closed,
// writes no status: the person's own entry of the same account stays
// byte-identical, and no entry appears for an account the person never used.
func TestParentSourceWritesNoStatusBeforeItsLookup(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.scopedAnswer = func() (string, string, string, error) {
		return gKey, "the OS credential store", configsrc.ScopeApp, nil
	}
	if _, err := r.Remote(context.Background(), personProfile("mine", g.URL, "billing", "dev")); err != nil {
		t.Fatal(err)
	}
	before := snapshotStatus(t, dir)
	if !strings.Contains(before, `"lastOkAt"`) {
		t.Fatalf("no success recorded: %s", before)
	}
	hits := g.hits.Load()
	for i := 0; i < 10; i++ {
		for _, p := range []profile.Profile{
			parentProfile("dev", g.URL, "billing", "dev", false),  // not accepted
			parentProfile("dev", g.URL, "billing", "dev", true),   // gate closed
			parentProfile("other", g.URL, "picked", "prod", true), // an account the person never used
		} {
			if _, err := r.Remote(context.Background(), p); err == nil {
				t.Fatal("fetched")
			}
		}
	}
	if after := snapshotStatus(t, dir); after != before {
		t.Fatalf("status changed:\n%s\n---\n%s", before, after)
	}
	if g.hits.Load() != hits || h.app.Load() != 0 {
		t.Fatalf("requests %d lookups %d", g.hits.Load()-hits, h.app.Load())
	}
}

// After the login record and the acceptance the source fetches with the key
// of exactly its account; the cache and the status are written, the login
// record kept.
func TestParentSourceFetchesWithLoginAndAcceptance(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.appKeys[configsrc.Account(g.URL, "billing", "dev")] = gKey
	login(t, dir, g.URL, "billing", "dev")
	vars, err := r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true))
	if err != nil || vars["REMOTE_A"] != "one" || g.hits.Load() != 1 || h.app.Load() != 1 || h.scoped.Load()+h.ctxKey.Load()+h.plain.Load() != 0 {
		t.Fatalf("vars=%v err=%v hits=%d", vars, err, g.hits.Load())
	}
	if _, _, ok := r.Cache.Get(g.URL, "billing", "dev"); !ok {
		t.Fatal("no cache")
	}
	st, ok := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
	if !ok || st.KeyState != configsrc.KeyStored || st.KeyScope != configsrc.ScopeApp || st.LastOkAt == nil || st.LoginAt == nil {
		t.Fatalf("status %+v", st)
	}
	if !configsrc.LoginRecorded(dir, g.URL, "billing", "dev") {
		t.Fatal("gate closed after a fetch")
	}
	// Not accepted: nothing, even with the gate open.
	before := snapshotStatus(t, dir)
	_, err = r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", false))
	want := `profile "dev": its config-server source and its values were set by your parent; review them with "envmgr profile show dev --reveal", then run "envmgr config accept dev" to let it fetch (asked again after every change your parent makes to it)`
	if !errors.Is(err, ErrNotAccepted) || err.Error() != want || g.hits.Load() != 1 || h.app.Load() != 1 || snapshotStatus(t, dir) != before {
		t.Fatalf("not accepted: %v", err)
	}
	// An empty Cache.Dir keeps the gate closed.
	r.Cache.Dir = ""
	if _, err := r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true)); err == nil || g.hits.Load() != 1 {
		t.Fatalf("fetched without a home: %v", err)
	}
}

// The exact-account gate against case folding: with a store that folds case
// (as the Windows Credential Manager does), a login for billing/dev opens no
// gate of Billing/dev, billing/DEV or another path.
func TestParentGateAgainstCaseFolding(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.fold = true
	h.appKeys[configsrc.Account(g.URL, "billing", "dev")] = gKey
	login(t, dir, g.URL, "billing", "dev")
	for _, p := range []profile.Profile{
		parentProfile("dev", g.URL, "Billing", "dev", true),
		parentProfile("dev", g.URL, "billing", "DEV", true),
		parentProfile("dev", g.URL+"/X", "billing", "dev", true),
	} {
		if _, err := r.Remote(context.Background(), p); err == nil {
			t.Fatalf("%+v fetched", p.Source)
		}
	}
	if h.app.Load() != 0 || g.hits.Load() != 0 {
		t.Fatalf("lookups %d hits %d", h.app.Load(), g.hits.Load())
	}
	// Both spellings logged in: both gates closed (G3-22).
	login(t, dir, g.URL, "Billing", "dev")
	for _, app := range []string{"billing", "Billing"} {
		if _, err := r.Remote(context.Background(), parentProfile("dev", g.URL, app, "dev", true)); err == nil {
			t.Fatalf("%s fetched with two case variants recorded", app)
		}
	}
	if h.app.Load() != 0 || g.hits.Load() != 0 {
		t.Fatalf("lookups %d hits %d", h.app.Load(), g.hits.Load())
	}
	// After the logout of one spelling the other's gate opens and the lookup
	// decides.
	if err := configsrc.ClearLogin(dir, g.URL, "Billing", "dev", time.Now(), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true)); err != nil || h.app.Load() != 1 || g.hits.Load() != 1 {
		t.Fatalf("err=%v lookups=%d hits=%d", err, h.app.Load(), g.hits.Load())
	}
}

// A key removed by hand closes the gate; a person-set ErrNoKey never touches
// the login fields.
func TestClearLoginPaths(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	login(t, dir, g.URL, "billing", "dev")
	_, err := r.Remote(context.Background(), parentProfile("dev", g.URL, "billing", "dev", true))
	if !errors.Is(err, configsrc.ErrNoKey) || h.app.Load() != 1 || g.hits.Load() != 0 {
		t.Fatalf("err=%v", err)
	}
	if configsrc.LoginRecorded(dir, g.URL, "billing", "dev") {
		t.Fatal("the gate stayed open after the key was found missing")
	}
	st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
	if st.LastError != "no_key" || st.KeyState != configsrc.KeyMissing {
		t.Fatalf("status %+v", st)
	}

	dir2 := t.TempDir()
	r2, h2 := gResolver(t, dir2)
	h2.scopedAnswer = func() (string, string, string, error) { return "", "", "", configsrc.ErrNoKey }
	login(t, dir2, g.URL, "billing", "dev")
	_, err = r2.Remote(context.Background(), personProfile("mine", g.URL, "billing", "dev"))
	if err == nil || !configsrc.LoginRecorded(dir2, g.URL, "billing", "dev") {
		t.Fatalf("person-set no-key touched the login: %v", err)
	}
	st, _ = configsrc.ReadStatus(dir2, g.URL, "billing", "dev")
	if st.KeyState != configsrc.KeyMissing || st.LastError != "no_key" {
		t.Fatalf("status %+v", st)
	}
}

// The login record stays apart from the observed state: activations of the
// person's own source answered by $ENVMGR_CONFIG_API_KEY or by the
// server-wide key leave the gate open and never write the server-wide entry.
func TestLoginRecordApartFromObservedState(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	login(t, dir, g.URL, "billing", "dev")
	for _, c := range []struct{ scope, state string }{{configsrc.ScopeEnv, configsrc.KeyEnv}, {configsrc.ScopeServer, configsrc.KeyStored}} {
		scope := c.scope
		h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", scope, nil }
		if _, err := r.Remote(context.Background(), personProfile("mine", g.URL, "billing", "dev")); err != nil {
			t.Fatal(err)
		}
		if !configsrc.LoginRecorded(dir, g.URL, "billing", "dev") {
			t.Fatalf("%s closed the gate", c.scope)
		}
		st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
		wantScope := ""
		if c.scope == configsrc.ScopeServer {
			wantScope = configsrc.ScopeServer
		}
		if st.KeyState != c.state || st.KeyScope != wantScope {
			t.Fatalf("%s: observed %+v", c.scope, st)
		}
		if _, ok := configsrc.ReadServerStatus(dir, g.URL); ok {
			t.Fatal("the server-wide entry was written")
		}
	}
}

// A person-set source with only Key or KeyContext (no scope) records the
// fetch fields only; with no hook the default lookup records the scope.
func TestPersonSourceRecordsScopeOnlyWhenKnown(t *testing.T) {
	g := newGServer(t)
	for _, which := range []string{"Key", "KeyContext"} {
		dir := t.TempDir()
		r, _ := gResolver(t, dir)
		r.KeyScopedContext = nil
		if which == "Key" {
			r.KeyContext = nil
		}
		if _, err := r.Remote(context.Background(), personProfile("mine", g.URL, "billing", "dev")); err != nil {
			t.Fatal(err)
		}
		st, ok := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
		if !ok || st.KeyState != "" || !st.KeyAt.IsZero() || st.LastOkAt == nil {
			t.Fatalf("%s: %+v", which, st)
		}
	}
}

// Every code reaches the status through Remote; a cache fallback keeps
// lastOkAt and records server_error.
func TestRemoteRecordsEveryCode(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	p := personProfile("mine", g.URL, "billing", "dev")
	code := func() string {
		st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
		return st.LastError
	}
	for status, want := range map[int]string{401: "unauthorized", 403: "unauthorized", 404: "not_found", 400: "bad_request", 302: "redirect_refused", -1: "invalid_response"} {
		g.set(status)
		if _, err := r.Remote(context.Background(), p); err == nil || code() != want {
			t.Errorf("%d: %v code %q", status, err, code())
		}
	}
	g.set(500)
	if _, err := r.Remote(context.Background(), p); err == nil || code() != "server_error" {
		t.Errorf("500 without cache: %v %q", err, code())
	}
	g.set(0)
	if _, err := r.Remote(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	ok1, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
	r.Now = func() time.Time { return time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC) }
	g.set(500)
	if vars, err := r.Remote(context.Background(), p); err != nil || vars["REMOTE_A"] != "one" {
		t.Fatalf("cache fallback: %v %v", vars, err)
	}
	st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
	if st.LastError != "server_error" || st.LastOkAt == nil || !st.LastOkAt.Equal(*ok1.LastOkAt) {
		t.Fatalf("fallback status %+v", st)
	}
	t.Setenv(configsrc.EnvTimeout, "100ms")
	g.set(-2)
	if _, err := r.Remote(context.Background(), p); code() != "timeout" {
		t.Errorf("deadline: %v %q", err, code())
	}
	t.Setenv(configsrc.EnvTimeout, "")
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if _, err := r.Remote(context.Background(), personProfile("gone", "http://"+addr, "billing", "dev")); err == nil {
		t.Fatal("refused connection fetched")
	}
	if st, _ := configsrc.ReadStatus(dir, "http://"+addr, "billing", "dev"); st.LastError != "unreachable" {
		t.Errorf("refused: %+v", st)
	}
	h.scopedAnswer = func() (string, string, string, error) { return "", "", "", configsrc.ErrNoKey }
	if _, err := r.Remote(context.Background(), p); code() != "no_key" {
		t.Errorf("no key: %v %q", err, code())
	}
	h.scopedAnswer = func() (string, string, string, error) { return "", "", "", errors.New("dbus: locked") }
	if _, err := r.Remote(context.Background(), p); code() != "key_store_error" {
		t.Errorf("key store: %v %q", err, code())
	}
}

// An interrupted command records nothing: a cancellation during the lookup
// and during the fetch leave the fetch record as it was. The clock moves and
// an earlier error is on record, so a wrong write (a success, or a new
// error) would show.
func TestCancellationRecordsNothing(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return clock }
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	p := personProfile("mine", g.URL, "billing", "dev")
	if _, err := r.Remote(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	okAt := clock
	clock = clock.Add(time.Hour)
	g.set(500)
	_, _ = r.Remote(context.Background(), p)
	errAt := clock
	wantFetch := func(where string) {
		t.Helper()
		st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev")
		if st.LastOkAt == nil || !st.LastOkAt.Equal(okAt) || st.LastError != "server_error" || st.LastErrorAt == nil || !st.LastErrorAt.Equal(errAt) {
			t.Fatalf("%s: the fetch record changed: %+v", where, st)
		}
	}
	wantFetch("setup")
	before := snapshotStatus(t, dir)

	// During the lookup. The abandoned lookup is released and waited for
	// before the hook is changed again (no race on scopedAnswer).
	clock = clock.Add(time.Hour)
	release, returned := make(chan struct{}), make(chan struct{})
	h.scopedAnswer = func() (string, string, string, error) {
		defer close(returned)
		<-release
		return "", "", "", errors.New("late")
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := r.Remote(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("lookup cancel: %v", err)
	}
	close(release)
	<-returned
	if snapshotStatus(t, dir) != before {
		t.Fatal("a cancelled lookup was recorded")
	}

	// During the fetch (the lookup itself is recorded: it ran).
	clock = clock.Add(time.Hour)
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	g.set(-2)
	t.Setenv(configsrc.EnvTimeout, "60s")
	ctx, cancel = context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, _ = r.Remote(ctx, p)
	wantFetch("fetch cancel")
}

// Regression (fix round 1, F1): a fetch cancelled while the server is slow
// is not recorded as a success over an earlier error.
func TestCancelledFetchIsNotRecordedAsSuccess(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	r.Now = func() time.Time { return clock }
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	p := personProfile("mine", g.URL, "billing", "dev")
	g.set(500)
	_, _ = r.Remote(context.Background(), p)
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.LastError != "server_error" || st.LastOkAt != nil {
		t.Fatalf("setup: %+v", st)
	}
	clock = clock.Add(time.Hour)
	g.set(-2)
	t.Setenv(configsrc.EnvTimeout, "60s")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, _ = r.Remote(ctx, p)
	if st, _ := configsrc.ReadStatus(dir, g.URL, "billing", "dev"); st.LastOkAt != nil || st.LastError != "server_error" {
		t.Fatalf("a cancelled fetch changed the fetch record: %+v", st)
	}
}

// Fetch's 401/403 gives the profile's login command, never the server.
func TestAuthErrorNamesTheProfileCommand(t *testing.T) {
	g := newGServer(t)
	g.set(401)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	h.appKeys[configsrc.Account(g.URL, "billing", "dev")] = gKey
	login(t, dir, g.URL, "billing", "dev")
	for _, p := range []profile.Profile{personProfile("mine", g.URL, "billing", "dev"), parentProfile("dev", g.URL, "billing", "dev", true)} {
		_, err := r.Remote(context.Background(), p)
		if !errors.Is(err, configsrc.ErrAuth) || !strings.HasSuffix(err.Error(), `; run "envmgr config login --profile `+p.Name+`" to store another key`) {
			t.Fatalf("%s: %v", p.Name, err)
		}
		assertNoServerInCommands(t, err.Error(), g.URL)
	}
}

// G3-17: with servers holding $(, ; and &, no printed command holds the
// server; a parent-set source with such a server fails the server rule
// before anything else and writes no status.
func TestKeyErrorsHoldNoServerInACommand(t *testing.T) {
	const hostile = "https://a.test/$(touch x);id&calc"
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.scopedAnswer = func() (string, string, string, error) { return "", "", "", configsrc.ErrNoKey }
	_, err := r.Remote(context.Background(), personProfile("mine", hostile, "billing", "dev"))
	if err == nil || !strings.Contains(err.Error(), `run "envmgr config login --profile mine"`) {
		t.Fatalf("person-set: %v", err)
	}
	assertNoServerInCommands(t, err.Error(), hostile)

	before := snapshotStatus(t, dir)
	login(t, dir, hostile, "billing", "dev") // even a login record does not help
	before = snapshotStatus(t, dir)
	_, err = r.Remote(context.Background(), parentProfile("dev", hostile, "billing", "dev", true))
	want := `profile "dev": its config-server source was set by your parent with a server URL envmgr does not accept; remove it with "envmgr config detach dev"`
	if err == nil || err.Error() != want || h.app.Load() != 0 || snapshotStatus(t, dir) != before {
		t.Fatalf("parent-set: %v", err)
	}
	// The parent-set key error of a valid server names the server in prose
	// only.
	_, err = r.Remote(context.Background(), parentProfile("dev", "https://config.example.com/t", "billing", "dev", true))
	if err == nil || !strings.Contains(err.Error(), "on https://config.example.com/t (never") {
		t.Fatalf("key error: %v", err)
	}
	assertNoServerInCommands(t, err.Error(), "https://config.example.com/t")
}

// An activation that cannot take the status entry lock in 200 ms skips its
// record and still succeeds.
func TestBusyStatusNeverFailsTheActivation(t *testing.T) {
	g := newGServer(t)
	dir := t.TempDir()
	r, h := gResolver(t, dir)
	h.scopedAnswer = func() (string, string, string, error) { return gKey, "x", configsrc.ScopeApp, nil }
	if err := configsrc.RecordKey(dir, g.URL, "billing", "dev", configsrc.KeyMissing, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	locks, _ := filepath.Glob(filepath.Join(dir, "cache", "config", "*.status.lock"))
	if len(locks) != 1 {
		t.Fatalf("locks %v", locks)
	}
	unlock, err := filelock.TryLock(locks[0])
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	before := snapshotStatus(t, dir)
	if vars, err := r.Remote(context.Background(), personProfile("mine", g.URL, "billing", "dev")); err != nil || len(vars) != 2 {
		t.Fatalf("%v %v", vars, err)
	}
	if snapshotStatus(t, dir) != before {
		t.Fatal("recorded through a held lock")
	}
}
