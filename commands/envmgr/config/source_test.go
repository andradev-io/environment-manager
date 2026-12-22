package config

import (
	"bytes"
	gocontext "context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

const typed = "cfs_typed_key_for_tests_42"

// rig is a temp envmgr home with the in-memory key store and test deps.
type rig struct {
	t            *testing.T
	store        *profile.Store
	d            deps
	saves        atomic.Int32
	asked        []string
	stderrAtRead string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	mockKeys(t)
	r := &rig{t: t, store: &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}}
	r.d = deps{
		store:   func() (*profile.Store, error) { return r.store, nil },
		readKey: func(*cobra.Command) (string, error) { return typed, nil },
		save: func(server, app, env, key string) error {
			r.saves.Add(1)
			return profileops.SaveAPIKey(server, app, env, key)
		},
		terminal: func() bool { return true },
		discard:  func(io.Writer) error { return nil },
		confirm: func(_ gocontext.Context, _ io.Writer, q string) (bool, error) {
			r.asked = append(r.asked, q)
			return true, nil
		},
		now: time.Now,
	}
	return r
}

func (r *rig) run(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true, SilenceUsage: true}
	createWith(&context.EnvContext{}, root, r.d)
	var out, errb bytes.Buffer
	root.SetIn(strings.NewReader(""))
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func (r *rig) parentSource(name, server, app, env string, accepted bool) {
	r.t.Helper()
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
	if err := r.store.WithLock(func(l profile.Locked) error {
		if err := l.SetVarFromRemote(name, "HTTPS_PROXY", "http://parent.invalid:3128"); err != nil {
			return err
		}
		p, err := l.Get(name)
		if err != nil {
			return err
		}
		p.AttachSource(src, true)
		p.RemoteWritten = !accepted
		return l.Save(p)
	}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) personSource(name, server, app, env string) {
	r.t.Helper()
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
	if _, err := profileops.SetSource(r.store, name, src, profileops.SourceOptions{Force: true}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) bytesOf(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.store.Dir, "profiles", name+".json"))
	return string(b)
}

type cfgServer struct {
	*httptest.Server
	hits atomic.Int32
}

func newCfgServer(t *testing.T) *cfgServer {
	t.Helper()
	s := &cfgServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		s.hits.Add(1)
		if req.Header.Get("X-Api-Key") != typed {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte("REMOTE_A=one\nREMOTE_B=two\n"))
	}))
	t.Cleanup(s.Close)
	return s
}

var quotedCmd = regexp.MustCompile("\"(envmgr [^\"]*)\"|`(envmgr [^`]*)`")

func noServerInCommands(t *testing.T, out, server string) {
	t.Helper()
	for _, m := range quotedCmd.FindAllStringSubmatch(out, -1) {
		if c := m[1] + m[2]; strings.Contains(c, server) || strings.Contains(c, "--server") {
			t.Fatalf("a printed command holds the server: %q in\n%s", c, out)
		}
	}
}

func TestLoginProfileStoresForExactlyItsAccount(t *testing.T) {
	r := newRig(t)
	srv := newCfgServer(t)
	r.parentSource("dev", srv.URL, "billing", "dev", false)
	r.d.readKey = func(cmd *cobra.Command) (string, error) {
		r.stderrAtRead = cmd.ErrOrStderr().(*bytes.Buffer).String()
		return typed, nil
	}
	_, errOut, err := r.run("config", "login", "--profile", "dev")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	for _, want := range []string{"storing a key for billing/dev on " + srv.URL + " (profile dev)", "the source of dev was set by your parent; make sure you trust that server"} {
		if !strings.Contains(r.stderrAtRead, want) {
			t.Fatalf("not shown before the key was read: %q\n%s", want, r.stderrAtRead)
		}
	}
	if !strings.Contains(errOut, "will use this key once you run `envmgr config accept dev`") {
		t.Fatalf("no notice:\n%s", errOut)
	}
	if k, _, err := configsrc.FindAppKeyContext(gocontext.Background(), srv.URL, "billing", "dev"); k != typed || err != nil {
		t.Fatalf("stored %q %v", k, err)
	}
	if !configsrc.LoginRecorded(r.store.Dir, srv.URL, "billing", "dev") {
		t.Fatal("the gate is closed after config login --profile")
	}
	noServerInCommands(t, errOut, srv.URL)
}

func TestLoginProfileRefusals(t *testing.T) {
	r := newRig(t)
	if err := r.store.SetVar("plain", "A", "1"); err != nil {
		t.Fatal(err)
	}
	r.personSource("dev", "https://config.example.com", "billing", "dev")
	for args, want := range map[string]string{
		"--profile plain":                              "plain has no config-server source",
		"--profile nope":                               `profile "nope" not found`,
		"billing/dev --profile dev":                    "--profile takes the target from the profile; give no target, --server or --server-wide",
		"--profile dev --server https://x.example.com": "--profile takes the target from the profile; give no target, --server or --server-wide",
		"--profile dev --server-wide":                  "--profile takes the target from the profile; give no target, --server or --server-wide",
	} {
		_, _, err := r.run(append([]string{"config", "login"}, strings.Fields(args)...)...)
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v", args, err)
		}
	}
	if r.saves.Load() != 0 {
		t.Fatal("a key was saved")
	}
}

// Security review S3: a source swapped while the key is read is refused and
// nothing is stored; the store is not locked while the key is stored; a
// source swapped during the save gives the warning, and the key and its
// login record exist only for the account shown.
func TestLoginProfileRaces(t *testing.T) {
	for _, swap := range []string{"other server", "detach"} {
		t.Run(swap, func(t *testing.T) {
			r := newRig(t)
			r.personSource("dev", "https://a.example.com", "billing", "dev")
			r.d.readKey = func(*cobra.Command) (string, error) {
				if swap == "detach" {
					_, _ = profileops.ClearSource(r.store, "dev")
				} else {
					r.personSource("dev", "https://b.example.com", "billing", "dev")
				}
				return typed, nil
			}
			_, _, err := r.run("config", "login", "--profile", "dev")
			if err == nil || err.Error() != "the source of dev changed while you typed the key; nothing was stored; run the command again" || r.saves.Load() != 0 {
				t.Fatalf("err=%v saves=%d", err, r.saves.Load())
			}
		})
	}

	r := newRig(t)
	r.personSource("dev", "https://a.example.com", "billing", "dev")
	release := make(chan struct{})
	setDone := make(chan error, 1)
	r.d.save = func(server, app, env, key string) error {
		go func() { setDone <- r.store.SetVar("dev", "LOCAL", "x") }()
		select {
		case err := <-setDone:
			if err != nil {
				t.Errorf("set during the save: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the store stayed locked while the key was stored")
		}
		close(release)
		return profileops.SaveAPIKey(server, app, env, key)
	}
	if _, _, err := r.run("config", "login", "--profile", "dev"); err != nil {
		t.Fatal(err)
	}
	<-release

	r = newRig(t)
	r.personSource("dev", "https://a.example.com", "billing", "dev")
	r.d.save = func(server, app, env, key string) error {
		r.personSource("dev", "https://b.example.com", "billing", "dev")
		return profileops.SaveAPIKey(server, app, env, key)
	}
	_, _, err := r.run("config", "login", "--profile", "dev")
	if err == nil || !strings.HasPrefix(err.Error(), "the source of dev changed while the key was being stored;") {
		t.Fatalf("err=%v", err)
	}
	if !configsrc.LoginRecorded(r.store.Dir, "https://a.example.com", "billing", "dev") || configsrc.LoginRecorded(r.store.Dir, "https://b.example.com", "billing", "dev") {
		t.Fatal("the login record is not exactly the shown account's")
	}
	if _, _, err := configsrc.FindAppKeyContext(gocontext.Background(), "https://b.example.com", "billing", "dev"); !errors.Is(err, configsrc.ErrNoKey) {
		t.Fatalf("a key was stored for the new source: %v", err)
	}
}

func TestLoginNoticeAndLogout(t *testing.T) {
	r := newRig(t)
	srv := newCfgServer(t)
	r.parentSource("acc", srv.URL, "billing", "dev", true)
	r.parentSource("other", srv.URL, "billing", "prod", false)
	_, errOut, err := r.run("config", "login", "billing/dev", "--server", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "the source of profile acc was set by your parent and will now use this key; make sure you trust its server") || strings.Contains(errOut, "profile other") {
		t.Fatalf("notice:\n%s", errOut)
	}
	if !configsrc.LoginRecorded(r.store.Dir, srv.URL, "billing", "dev") {
		t.Fatal("no login record")
	}
	// A server-wide key: no notice, and no gate opens.
	_, errOut, _ = r.run("config", "login", "--server-wide", "--server", srv.URL)
	if strings.Contains(errOut, "note:") || configsrc.LoginRecorded(r.store.Dir, srv.URL, "billing", "prod") {
		t.Fatalf("server-wide:\n%s", errOut)
	}
	if _, _, err := r.run("config", "logout", "billing/dev", "--server", srv.URL); err != nil {
		t.Fatal(err)
	}
	if configsrc.LoginRecorded(r.store.Dir, srv.URL, "billing", "dev") {
		t.Fatal("logout left the gate open")
	}
}

// `config status` records the status the panel reads (decision G-M1),
// through the activation's key lookup; a busy entry is skipped.
func TestStatusRecordsAndDetach(t *testing.T) {
	r := newRig(t)
	srv := newCfgServer(t)
	r.personSource("dev", srv.URL, "billing", "dev")
	if err := r.store.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(configsrc.EnvAPIKey, typed)
	t.Setenv(configsrc.EnvServer, srv.URL)
	t.Setenv(configsrc.EnvTrustedServers, "")
	out, errOut, err := r.run("config", "status", "dev")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out, "  variables:  2\n") || strings.Contains(out, "set by:") {
		t.Fatalf("report:\n%s", out)
	}
	st, ok := configsrc.ReadStatus(r.store.Dir, srv.URL, "billing", "dev")
	if !ok || st.KeyState != configsrc.KeyEnv || st.LastOkAt == nil || st.LoginAt != nil {
		t.Fatalf("status %+v", st)
	}
	// The entry lock held past 200 ms: the record is skipped, the status
	// still succeeds.
	locks, _ := filepath.Glob(filepath.Join(r.store.Dir, "cache", "config", "*.status.lock"))
	unlock, err := filelock.TryLock(locks[0])
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(strings.TrimSuffix(locks[0], ".lock") + ".json")
	if _, _, err := r.run("config", "status", "dev"); err != nil {
		t.Fatalf("busy: %v", err)
	}
	after, _ := os.ReadFile(strings.TrimSuffix(locks[0], ".lock") + ".json")
	unlock()
	if !bytes.Equal(before, after) {
		t.Fatal("recorded through a held lock")
	}
	// A rejected key: exit 1, recorded as unauthorized.
	t.Setenv(configsrc.EnvAPIKey, "wrong-key-value-123")
	if _, _, err := r.run("config", "status", "dev"); err == nil {
		t.Fatal("a rejected key passed")
	}
	if st, _ := configsrc.ReadStatus(r.store.Dir, srv.URL, "billing", "dev"); st.LastError != "unauthorized" || st.LastOkAt == nil {
		t.Fatalf("status %+v", st)
	}
	// The env key withheld (untrusted server) and nothing stored: missing, no_key.
	t.Setenv(configsrc.EnvServer, "")
	if _, _, err := r.run("config", "status", "dev"); err == nil {
		t.Fatal("an untrusted env key passed")
	}
	if st, _ := configsrc.ReadStatus(r.store.Dir, srv.URL, "billing", "dev"); st.KeyState != configsrc.KeyMissing || st.LastError != "no_key" {
		t.Fatalf("status %+v", st)
	}
	_, errOut, err = r.run("config", "detach", "dev")
	if err != nil || errOut != "envmgr: removed the config-server source of dev; its local variables stay\n" {
		t.Fatalf("detach: %q %v", errOut, err)
	}
	if p, _ := r.store.Get("dev"); p.Source != nil || p.Vars["LOCAL"] != "l" {
		t.Fatalf("after detach %+v", p)
	}
	_, errOut, err = r.run("config", "detach", "dev")
	if err != nil || errOut != "envmgr: dev has no config-server source\n" {
		t.Fatalf("detach again: %q %v", errOut, err)
	}
	if _, _, err := r.run("config", "detach", "nope"); err == nil || err.Error() != `profile "nope" not found` {
		t.Fatalf("detach missing: %v", err)
	}
	if _, _, err := r.run("config", "check", "dev"); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("config check still exists: %v", err)
	}
}

// `config status` on a parent-set source applies 4.5 exactly as an
// activation: not accepted or a closed gate looks nothing up, sends nothing
// and writes no status file; $ENVMGR_CONFIG_API_KEY (even for a trusted
// server) and a server-wide key are never used; the exact account's key is.
func TestStatusParentSetSource(t *testing.T) {
	r := newRig(t)
	srv := newCfgServer(t)
	r.parentSource("dev", srv.URL, "billing", "dev", false)
	t.Setenv(configsrc.EnvAPIKey, typed)
	t.Setenv(configsrc.EnvServer, srv.URL) // trusted for the env key: still never used here
	statusFiles := func() int {
		m, _ := filepath.Glob(filepath.Join(r.store.Dir, "cache", "config", "*.status.json"))
		return len(m)
	}
	decodeOne := func(out string) profileStatus {
		t.Helper()
		var rep statusReport
		if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Profiles) != 1 {
			t.Fatalf("%v\n%s", err, out)
		}
		return rep.Profiles[0]
	}

	// Not accepted.
	out, _, err := r.run("config", "status", "dev")
	if err == nil {
		t.Fatal("not accepted passed")
	}
	for _, want := range []string{"  set by:     your parent (not accepted: run `envmgr config accept dev`)", "  key:        not looked up", "  trusted:    never", "envmgr config accept dev"} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
	noServerInCommands(t, out, srv.URL)
	out, _, _ = r.run("config", "status", "dev", "--json")
	p := decodeOne(out)
	if !p.SetByParent || p.ParentAccepted == nil || *p.ParentAccepted || p.KeySource != KeyNotLookedUp || p.Requested || p.ServerTrusted || !p.EnvKeyWithheld {
		t.Fatalf("%+v", p)
	}
	if srv.hits.Load() != 0 || statusFiles() != 0 {
		t.Fatalf("hits %d, status files %d", srv.hits.Load(), statusFiles())
	}

	// Accepted, but no login record (only a server-wide one): the gate is closed.
	if err := r.store.WithLock(func(l profile.Locked) error {
		p, err := l.Get("dev")
		if err != nil {
			return err
		}
		p.AcceptParentValues()
		return l.Save(p)
	}); err != nil {
		t.Fatal(err)
	}
	if err := profileops.SaveAPIKey(srv.URL, "", "", typed); err != nil {
		t.Fatal(err)
	}
	filesBefore := statusFiles() // the server-wide login record
	out, _, err = r.run("config", "status", "dev", "--json")
	p = decodeOne(out)
	if err == nil || p.KeySource != KeyNone || p.Requested || !strings.Contains(p.Problems[0], "uses only a key stored for exactly billing/dev") || !strings.Contains(p.Problems[0], `"envmgr config login --profile dev"`) {
		t.Fatalf("closed gate: %v %+v", err, p)
	}
	if srv.hits.Load() != 0 || statusFiles() != filesBefore {
		t.Fatalf("hits %d, status files %d (was %d)", srv.hits.Load(), statusFiles(), filesBefore)
	}
	if _, ok := configsrc.ReadStatus(r.store.Dir, srv.URL, "billing", "dev"); ok {
		t.Fatal("the closed gate wrote the app/env entry")
	}

	// The key for exactly the account: fetched and recorded.
	if _, _, err := r.run("config", "login", "--profile", "dev"); err != nil {
		t.Fatal(err)
	}
	out, _, err = r.run("config", "status", "dev")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"  set by:     your parent (accepted)", "  key:        OS credential store (the key stored for exactly billing/dev)", "  variables:  2", "  status:     OK"} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
	st, ok := configsrc.ReadStatus(r.store.Dir, srv.URL, "billing", "dev")
	if !ok || st.KeyState != configsrc.KeyStored || st.KeyScope != configsrc.ScopeApp || st.LastOkAt == nil || st.LoginAt == nil {
		t.Fatalf("status %+v", st)
	}
	if srv.hits.Load() != 1 {
		t.Fatalf("hits %d", srv.hits.Load())
	}
}

// Acceptance (G3-15): the review, the question, the acceptance only while
// the profile is what was shown; the next activation then fetches.
func TestAccept(t *testing.T) {
	r := newRig(t)
	srv := newCfgServer(t)
	r.parentSource("dev", srv.URL, "billing", "dev", false)
	if _, _, err := r.run("config", "login", "--profile", "dev"); err != nil {
		t.Fatal(err)
	}
	activate := func() error {
		p, _ := r.store.Get("dev")
		_, err := resolve.ForStore(r.store, io.Discard).Remote(gocontext.Background(), p)
		return err
	}
	if err := activate(); !errors.Is(err, resolve.ErrNotAccepted) || srv.hits.Load() != 0 {
		t.Fatalf("marked: %v hits %d", err, srv.hits.Load())
	}
	// No terminal.
	r.d.terminal = func() bool { return false }
	if _, _, err := r.run("config", "accept", "dev"); err == nil || err.Error() != "config accept needs a terminal" {
		t.Fatalf("no terminal: %v", err)
	}
	r.d.terminal = func() bool { return true }
	// Answer no.
	r.d.confirm = func(gocontext.Context, io.Writer, string) (bool, error) { return false, nil }
	before := r.bytesOf("dev")
	if _, errOut, err := r.run("config", "accept", "dev"); err != nil || !strings.Contains(errOut, "not accepted; nothing was changed") || r.bytesOf("dev") != before {
		t.Fatalf("no: %v %s", err, errOut)
	}
	// Changed between the review and the answer.
	r.d.confirm = func(gocontext.Context, io.Writer, string) (bool, error) {
		_ = r.store.WithLock(func(l profile.Locked) error { return l.SetVarFromRemote("dev", "NODE_OPTIONS", "--require x") })
		return true, nil
	}
	if _, _, err := r.run("config", "accept", "dev"); err == nil || err.Error() != "dev changed while you reviewed it; run the command again" {
		t.Fatalf("changed: %v", err)
	}
	if p, _ := r.store.Get("dev"); !p.RemoteWritten {
		t.Fatal("accepted a changed profile")
	}
	// Yes.
	var asked string
	r.d.confirm = func(_ gocontext.Context, _ io.Writer, q string) (bool, error) { asked = q; return true, nil }
	_, errOut, err := r.run("config", "accept", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if asked != "Let dev fetch from "+srv.URL+" with your key for billing/dev?" {
		t.Fatalf("question %q", asked)
	}
	for _, want := range []string{"HTTPS_PROXY=********", "NODE_OPTIONS=********", "SSL_CERT_FILE", "accepting lets its config-server source (set by your parent) fetch billing/dev",
		"review the values with `envmgr profile show dev --reveal` first", "accepted; dev fetches on its next activation"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "parent.invalid") {
		t.Fatal("a value was printed")
	}
	if err := activate(); err != nil || srv.hits.Load() != 1 {
		t.Fatalf("after accept: %v hits %d", err, srv.hits.Load())
	}
	if _, errOut, err := r.run("config", "accept", "dev"); err != nil || errOut != "envmgr: dev is already accepted\n" {
		t.Fatalf("again: %q %v", errOut, err)
	}
	// A parent write marks it again: fetching stops.
	_ = r.store.WithLock(func(l profile.Locked) error { return l.SetVarFromRemote("dev", "X", "y") })
	if err := activate(); !errors.Is(err, resolve.ErrNotAccepted) || srv.hits.Load() != 1 {
		t.Fatalf("after a parent write: %v", err)
	}
	// No parent-set source.
	r.personSource("mine", srv.URL, "billing", "dev")
	if _, _, err := r.run("config", "accept", "mine"); err == nil || err.Error() != "mine has no config-server source set by your parent; nothing to accept" {
		t.Fatalf("person-set: %v", err)
	}
	if _, _, err := r.run("config", "accept", "nope"); err == nil {
		t.Fatal("missing profile accepted")
	}
}
