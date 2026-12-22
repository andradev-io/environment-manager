package remote

// Admin panel phase G, section 4.7 and section 9 groups 3 and 4 (the child
// side): config.attach and config.detach on the child. The child re-checks
// the job, the local config allowance and the role, then reads and writes the
// profile under one store lock after the secret guard, with the pure mark
// helpers of internal/profile. The key state of an answer comes from the
// login record (a stand-in for configsrc's status readers here; the real
// files are wp-cfglocal's), never from the credential store, and nothing is
// fetched.

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

const (
	gServer  = "https://config.example.test/tenant-a"
	gServer2 = "https://other.example.test"
)

// fakeStatus stands in for configsrc's status readers (ReadStatus,
// ReadServerStatus, LoginRecorded) for one test. It counts the calls, so a
// test can show that a parent-set source never reads the server-wide entry.
type fakeStatus struct {
	mu          sync.Mutex
	logins      map[string]bool             // Account(server, app, env) with a login record
	app         map[string]configsrc.Status // app/env entries by account
	server      map[string]configsrc.Status // server-wide entries by server
	serverReads int
	appReads    int
}

func installFakeStatus(t *testing.T) *fakeStatus {
	t.Helper()
	f := &fakeStatus{logins: map[string]bool{}, app: map[string]configsrc.Status{}, server: map[string]configsrc.Status{}}
	oldRead, oldServer, oldLogin := readConfigStatus, readConfigServerStatus, configLoginRecorded
	readConfigStatus = func(dir, server, app, env string) (configsrc.Status, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.appReads++
		st, ok := f.app[configsrc.Account(server, app, env)]
		return st, ok
	}
	readConfigServerStatus = func(dir, server string) (configsrc.Status, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.serverReads++
		st, ok := f.server[server]
		return st, ok
	}
	configLoginRecorded = func(dir, server, app, env string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.logins[configsrc.Account(server, app, env)]
	}
	t.Cleanup(func() { readConfigStatus, readConfigServerStatus, configLoginRecorded = oldRead, oldServer, oldLogin })
	return f
}

func (f *fakeStatus) login(server, app, env string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins[configsrc.Account(server, app, env)] = true
}

func (f *fakeStatus) setApp(server, app, env string, st configsrc.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st.Account = configsrc.Account(server, app, env)
	f.app[st.Account] = st
}

func (f *fakeStatus) setServer(server string, st configsrc.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st.Account = server
	f.server[server] = st
}

func (f *fakeStatus) serverReadCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.serverReads
}

// configWorld is a profile store in a temp folder (also the envmgr home of
// the status readers) and a log buffer.
type configWorld struct {
	store *profile.Store
	log   *syncBuf
}

func newConfigWorld(t *testing.T) configWorld {
	t.Helper()
	t.Setenv("ENVMGR_CONFIG_API_KEY", "")
	return configWorld{store: &profile.Store{Dir: t.TempDir()}, log: &syncBuf{}}
}

func (w configWorld) target(role Role, allow func(string) (bool, error)) Target {
	return Target{Store: w.store, Role: role, Allowance: allow}
}

func (w configWorld) run(t *testing.T, tg Target, j Job) Result {
	t.Helper()
	ctx := withDotfilesLog(context.Background(), log.New(w.log, "", 0))
	return ExecuteJobContext(ctx, tg, j)
}

// rw is a read-write target that allows config.
func (w configWorld) rw() Target { return w.target(RoleReadWrite, onlyAllows(CapConfig)) }

func (w configWorld) save(t *testing.T, p profile.Profile) {
	t.Helper()
	if err := w.store.Save(p); err != nil {
		t.Fatal(err)
	}
}

func (w configWorld) get(t *testing.T, name string) profile.Profile {
	t.Helper()
	p, err := w.store.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (w configWorld) raw(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.store.Dir, "profiles", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (w configWorld) exists(name string) bool {
	_, err := os.Stat(filepath.Join(w.store.Dir, "profiles", name+".json"))
	return err == nil
}

func attachJob(name, server, app, env string) Job {
	return Job{Op: OpConfigAttach, Args: JobArgs{Profile: name, Config: &ConfigTarget{Server: server, App: app, Env: env}}}
}

func detachJob(name string) Job { return Job{Op: OpConfigDetach, Args: JobArgs{Profile: name}} }

func srcOf(server, app, env string) profile.Source {
	return profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
}

// mustPassHubCheck runs the hub's answer check on res: every answer the child
// makes must pass it unchanged in kind (a valid answer, or a kept refusal).
func mustPassHubCheck(t *testing.T, j Job, res Result) Result {
	t.Helper()
	out, invalid := checkConfigAnswer(j, res)
	if invalid != nil {
		t.Fatalf("the hub would refuse the child's answer %+v (config %+v): %v", res, res.Config, invalid)
	}
	return out
}

func wantConfig(t *testing.T, res Result, want ConfigResult) {
	t.Helper()
	if !res.OK || res.Config == nil || *res.Config != want || res.Code != "" || res.Error != "" {
		t.Fatalf("answer %+v config %+v, want OK with %+v", res, res.Config, want)
	}
}

func wantRefusal(t *testing.T, res Result, code string) {
	t.Helper()
	if res.OK || res.Code != code || res.Error != ConfigErrorText(code) || res.Config != nil {
		t.Fatalf("answer %+v, want the %s refusal with its fixed text", res, code)
	}
}

// Attach creates a missing profile with no variables, the source marked as
// set by the parent and RemoteWritten; the answer says changed, parent,
// missing (no login record) and needsAccept.
func TestConfigAttachCreatesMissingProfile(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	j := attachJob("dev", gServer, "billing", "dev")
	res := w.run(t, w.rw(), j)
	wantConfig(t, res, ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
	mustPassHubCheck(t, j, res)
	p := w.get(t, "dev")
	if p.Source == nil || *p.Source != srcOf(gServer, "billing", "dev") || !p.SourceFromParent || !p.RemoteWritten || len(p.Vars) != 0 || len(p.Hosts) != 0 {
		t.Fatalf("stored profile %+v", p)
	}
	if strings.Contains(w.log.String(), gServer) {
		t.Fatalf("log %q", w.log.String())
	}
}

// The key state of an attach answer comes from the login record of exactly
// the attached account: stored with it; missing for another app, another
// env, another server, and with only a server-wide login (the server-wide
// entry is never read for a parent-set source).
func TestConfigAttachKeyStateFromLoginRecord(t *testing.T) {
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	st.login(gServer, "billing", "dev")
	st.login(gServer, "", "")
	st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeServer, KeyAt: time.Now()})
	for _, tc := range []struct {
		name, server, app, env, want string
	}{
		{"exact", gServer, "billing", "dev", configsrc.KeyStored},
		{"other-app", gServer, "Billing", "dev", configsrc.KeyMissing},
		{"other-env", gServer, "billing", "prod", configsrc.KeyMissing},
		{"other-server", gServer2, "billing", "dev", configsrc.KeyMissing},
		{"server-wide-only", gServer, "payroll", "dev", configsrc.KeyMissing},
	} {
		j := attachJob(tc.name, tc.server, tc.app, tc.env)
		res := w.run(t, w.rw(), j)
		wantConfig(t, res, ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: tc.want, NeedsAccept: true})
		mustPassHubCheck(t, j, res)
	}
	if n := st.serverReadCount(); n != 0 {
		t.Fatalf("the server-wide entry was read %d times for parent-set sources", n)
	}
}

// Attach over a profile without a source keeps its variables and hosts and
// marks it; over a parent-set source it replaces it (changed); an equal
// parent-set source writes nothing (an accepted profile stays accepted, a
// marked one still needs acceptance).
func TestConfigAttachOverNoSourceAndParentSource(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Hosts: []profile.HostEntry{{IP: "10.0.0.1", Names: []string{"api.test"}}}})
	j := attachJob("dev", gServer, "billing", "dev")
	wantConfig(t, w.run(t, w.rw(), j), ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
	p := w.get(t, "dev")
	if p.Vars["A"] != "1" || len(p.Hosts) != 1 || !p.SourceFromParent || !p.RemoteWritten {
		t.Fatalf("over no source: %+v", p)
	}

	// Replace the parent-set source.
	j2 := attachJob("dev", gServer2, "billing", "prod")
	res := w.run(t, w.rw(), j2)
	wantConfig(t, res, ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
	mustPassHubCheck(t, j2, res)
	if p := w.get(t, "dev"); *p.Source != srcOf(gServer2, "billing", "prod") || !p.SourceFromParent || p.Vars["A"] != "1" {
		t.Fatalf("replaced: %+v", p)
	}

	// Equal and still marked: unchanged, still needs acceptance.
	before := w.raw(t, "dev")
	res = w.run(t, w.rw(), j2)
	wantConfig(t, res, ConfigResult{Changed: false, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
	mustPassHubCheck(t, j2, res)
	if !bytes.Equal(before, w.raw(t, "dev")) {
		t.Fatal("an equal parent-set source was written again")
	}

	// The person accepted it: an equal attach leaves it accepted and
	// byte-identical.
	p = w.get(t, "dev")
	p.AcceptParentValues()
	w.save(t, p)
	before = w.raw(t, "dev")
	res = w.run(t, w.rw(), j2)
	wantConfig(t, res, ConfigResult{Changed: false, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: false})
	mustPassHubCheck(t, j2, res)
	if !bytes.Equal(before, w.raw(t, "dev")) || w.get(t, "dev").RemoteWritten {
		t.Fatal("an equal attach on an accepted profile changed it")
	}
	// A changing attach marks it again.
	wantConfig(t, w.run(t, w.rw(), j), ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
	if !w.get(t, "dev").RemoteWritten {
		t.Fatal("a changing attach did not mark the profile")
	}
}

// A source the person set: a different one is refused source_local and the
// profile is byte-identical; an equal one answers OK unchanged with setBy
// local, needsAccept false, and the person-set key state mapped onto
// stored/missing.
func TestConfigAttachOverLocalSource(t *testing.T) {
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Source: &src, RemoteWritten: true})
	before := w.raw(t, "dev")

	for _, j := range []Job{attachJob("dev", gServer2, "billing", "dev"), attachJob("dev", gServer, "billing", "prod"), attachJob("dev", gServer, "Billing", "dev")} {
		res := w.run(t, w.rw(), j)
		wantRefusal(t, res, CodeSourceLocal)
		mustPassHubCheck(t, j, res)
		if !bytes.Equal(before, w.raw(t, "dev")) {
			t.Fatalf("source_local wrote the profile (%+v)", j.Args.Config)
		}
	}

	j := attachJob("dev", gServer, "billing", "dev")
	for _, tc := range []struct {
		name  string
		set   func()
		state string
	}{
		{"unknown", func() {}, configsrc.KeyMissing},
		{"env", func() {
			st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyEnv, KeyAt: time.Now()})
		}, configsrc.KeyMissing},
		{"stored app", func() {
			st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeApp, KeyAt: time.Now()})
		}, configsrc.KeyStored},
		{"stored server-wide, newer", func() {
			st.setApp(gServer, "billing", "dev", configsrc.Status{Version: 1, KeyState: configsrc.KeyMissing, KeyAt: time.Now().Add(-time.Hour)})
			st.setServer(gServer, configsrc.Status{Version: 1, KeyState: configsrc.KeyStored, KeyScope: configsrc.ScopeServer, KeyAt: time.Now()})
		}, configsrc.KeyStored},
	} {
		tc.set()
		res := w.run(t, w.rw(), j)
		wantConfig(t, res, ConfigResult{Changed: false, SetBy: ConfigSetByLocal, KeyState: tc.state})
		out := mustPassHubCheck(t, j, res)
		if out.Config.SetBy != ConfigSetByLocal {
			t.Fatalf("%s: hub answer %+v", tc.name, out.Config)
		}
		if !bytes.Equal(before, w.raw(t, "dev")) {
			t.Fatalf("%s: the person's source was written", tc.name)
		}
	}
	if p := w.get(t, "dev"); p.SourceFromParent || !p.RemoteWritten {
		t.Fatalf("the mark changed: %+v", p)
	}
}

// A profile with secret references, or one that exists but cannot be read,
// refuses attach and detach (secret_profile); nothing is written.
func TestConfigSecretProfile(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	w.save(t, profile.Profile{Name: "sec", Secrets: map[string]profile.SecretRef{"TOKEN": {Provider: "gopass", Path: "a/b"}}})
	before := w.raw(t, "sec")
	for _, j := range []Job{attachJob("sec", gServer, "billing", "dev"), detachJob("sec")} {
		res := w.run(t, w.rw(), j)
		if res.OK || res.Code != CodeSecretProfile {
			t.Fatalf("%s: %+v", j.Op, res)
		}
		mustPassHubCheck(t, j, res)
	}
	if !bytes.Equal(before, w.raw(t, "sec")) {
		t.Fatal("the reference profile was written")
	}
	// Unreadable: refused the same way.
	if err := os.WriteFile(filepath.Join(w.store.Dir, "profiles", "bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, j := range []Job{attachJob("bad", gServer, "billing", "dev"), detachJob("bad")} {
		if res := w.run(t, w.rw(), j); res.Code != CodeSecretProfile {
			t.Fatalf("unreadable %s: %+v", j.Op, res)
		}
	}
}

// The role, the allowance and its independence from the other local grants:
// a read-only binding answers read_only; no allowance, or one for dotfiles or
// packages only, answers not_granted; the config allowance does not open
// dotfiles or packages jobs. Nothing is written by a refusal.
func TestConfigRoleAndAllowance(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	j := attachJob("dev", gServer, "billing", "dev")
	for _, tc := range []struct {
		name string
		tg   Target
		code string
	}{
		{"read-only", w.target(RoleReadOnly, onlyAllows(CapConfig)), CodeReadOnly},
		{"no allowance func", w.target(RoleReadWrite, nil), CodeNotGranted},
		{"dotfiles only", w.target(RoleReadWrite, onlyAllows(CapDotfiles)), CodeNotGranted},
		{"packages only", w.target(RoleReadWrite, onlyAllows(CapPackages)), CodeNotGranted},
	} {
		for _, job := range []Job{j, detachJob("dev")} {
			res := w.run(t, tc.tg, job)
			wantRefusal(t, res, tc.code)
			mustPassHubCheck(t, job, res)
		}
		if w.exists("dev") {
			t.Fatalf("%s: a refused attach wrote the profile", tc.name)
		}
	}
	// The config allowance alone opens neither dotfiles nor packages jobs.
	tg := w.rw()
	if res := w.run(t, tg, Job{Op: OpDotfilesStatus}); res.Code != CodeNotGranted {
		t.Fatalf("dotfiles with the config allowance: %+v", res)
	}
	// (A target without a packages state answers packages_unavailable
	// before the allowance; with one it answers not_granted.)
	if res := w.run(t, tg, Job{Op: OpPackagesOptions}); res.OK || (res.Code != CodeNotGranted && res.Code != CodePackagesUnavailable) {
		t.Fatalf("packages with the config allowance: %+v", res)
	}
	// A binding that cannot be read: config_failed (the person took nothing
	// back, so not not_granted, which would drop the hub's mirror), and the
	// cause only in the log.
	broken := w.target(RoleReadWrite, func(string) (bool, error) {
		return false, errors.New("parent.json: sharing violation C:\\secret\\path")
	})
	res := w.run(t, broken, j)
	wantRefusal(t, res, CodeConfigFailed)
	if !strings.Contains(w.log.String(), "the allowance could not be read") || strings.Contains(res.Error, "secret") {
		t.Fatalf("log %q answer %q", w.log.String(), res.Error)
	}
}

// The allowance comes from parent.json: an allowance of exactly this
// credential counts; a binding of another credential (a hostile hub cannot
// pick it) is refused.
func TestConfigAllowanceFromTheBinding(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	h := newFakeHub(t)
	b := h.binding(CapInventory)
	dir := bound(t, b)
	j := attachJob("dev", gServer, "billing", "dev")
	tg := w.target(RoleReadWrite, func(c string) (bool, error) { return allowanceSettled(dir, b.Credential, c) })
	wantRefusal(t, w.run(t, tg, j), CodeNotGranted)
	writeAllowance(t, dir, CapConfig, time.Now())
	if res := w.run(t, tg, j); !res.OK {
		t.Fatalf("allowed: %+v", res)
	}
	other := w.target(RoleReadWrite, func(c string) (bool, error) { return allowanceSettled(dir, randomID(SecretBytes), c) })
	wantRefusal(t, w.run(t, other, detachJob("dev")), CodeNotGranted)
	if !w.get(t, "dev").SourceFromParent {
		t.Fatal("a refused detach changed the profile")
	}
}

// A raw job built past the hub, with each bad field, is refused by the child
// with invalid_request before anything else (even without an allowance) and
// writes nothing.
func TestConfigChildRefusesInvalidJobs(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	bad := map[string]Job{
		"shell in host":      attachJob("dev", "https://a.test$(touch$IFS'x')", "a", "b"),
		"semicolon":          attachJob("dev", "https://a.test;id", "a", "b"),
		"pipe":               attachJob("dev", "https://a.test|x", "a", "b"),
		"backquote in path":  attachJob("dev", "https://a.test/`id`", "a", "b"),
		"percent":            attachJob("dev", "https://a.test/%0a", "a", "b"),
		"user info":          attachJob("dev", "https://u@a.test", "a", "b"),
		"query":              attachJob("dev", "https://a.test?x=1", "a", "b"),
		"upper host":         attachJob("dev", "https://A.test", "a", "b"),
		"http name":          attachJob("dev", "http://localhost:8080", "a", "b"),
		"http lan":           attachJob("dev", "http://10.0.0.5", "a", "b"),
		"mapped loopback":    attachJob("dev", "http://[::ffff:127.0.0.1]:9000", "a", "b"),
		"short loopback":     attachJob("dev", "http://127.1:9000", "a", "b"),
		"trailing slash":     attachJob("dev", "https://a.test/", "a", "b"),
		"empty app":          attachJob("dev", gServer, "", "b"),
		"leading dot env":    attachJob("dev", gServer, "a", ".b"),
		"slash in app":       attachJob("dev", gServer, "a/b", "b"),
		"long env":           attachJob("dev", gServer, "a", strings.Repeat("e", 129)),
		"bad profile":        attachJob("../dev", gServer, "a", "b"),
		"missing config":     {Op: OpConfigAttach, Args: JobArgs{Profile: "dev"}},
		"attach with vars":   {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: gServer, App: "a", Env: "b"}, Vars: map[string]string{"X": "1"}}},
		"detach with config": {Op: OpConfigDetach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: gServer, App: "a", Env: "b"}}},
		"detach bad profile": detachJob("a b"),
	}
	for name, j := range bad {
		for _, tg := range []Target{w.rw(), w.target(RoleReadOnly, nil)} {
			res := w.run(t, tg, j)
			wantRefusal(t, res, CodeInvalidRequest)
			mustPassHubCheck(t, j, res)
		}
		if w.exists("dev") {
			t.Fatalf("%s: written", name)
		}
	}
	// executeConfig re-checks too when called on its own.
	if res := executeConfig(context.Background(), w.rw(), bad["semicolon"]); res.Code != CodeInvalidRequest {
		t.Fatalf("executeConfig alone: %+v", res)
	}
}

// Detach keeps the variables and hosts, clears the source and its mark, marks
// the profile RemoteWritten and answers changed with no setBy, key state or
// needsAccept; a profile without a source answers unchanged; a missing one
// answers not found.
func TestConfigDetach(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Hosts: []profile.HostEntry{{IP: "10.0.0.1", Names: []string{"api.test"}}}, Source: &src, SourceFromParent: true})
	j := detachJob("dev")
	res := w.run(t, w.rw(), j)
	wantConfig(t, res, ConfigResult{Changed: true})
	mustPassHubCheck(t, j, res)
	p := w.get(t, "dev")
	if p.Source != nil || p.SourceFromParent || !p.RemoteWritten || p.Vars["A"] != "1" || len(p.Hosts) != 1 {
		t.Fatalf("detached: %+v", p)
	}
	before := w.raw(t, "dev")
	res = w.run(t, w.rw(), j)
	wantConfig(t, res, ConfigResult{Changed: false})
	mustPassHubCheck(t, j, res)
	if !bytes.Equal(before, w.raw(t, "dev")) {
		t.Fatal("a detach without source wrote the profile")
	}
	res = w.run(t, w.rw(), detachJob("gone"))
	if res.OK || !res.NotFound || res.Code != "" || res.Error != "profile not found" {
		t.Fatalf("missing: %+v", res)
	}
	out := mustPassHubCheck(t, detachJob("gone"), res)
	if out.Error != "profile not found" {
		t.Fatalf("hub text %q", out.Error)
	}
	// A person-set source is detached too (the grant covers it).
	w.save(t, profile.Profile{Name: "mine", Vars: map[string]string{"B": "2"}, Source: &src})
	wantConfig(t, w.run(t, w.rw(), detachJob("mine")), ConfigResult{Changed: true})
	if p := w.get(t, "mine"); p.Source != nil || !p.RemoteWritten || p.Vars["B"] != "2" {
		t.Fatalf("person-set detached: %+v", p)
	}
}

// The accident guard is not a boundary: detach-then-attach and
// delete-then-attach over a person-set source both succeed and leave a
// parent-set source (marked, needing acceptance, its key state from its own
// login record only).
func TestConfigDetachOrDeleteThenAttach(t *testing.T) {
	st := installFakeStatus(t)
	w := newConfigWorld(t)
	st.login(gServer, "", "")
	st.login(gServer, "billing", "dev") // the person's own account
	src := srcOf(gServer, "billing", "dev")
	for _, first := range []Job{detachJob("dev"), {Op: OpDelete, Args: JobArgs{Profile: "dev"}}} {
		w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Source: &src})
		wantRefusal(t, w.run(t, w.rw(), attachJob("dev", gServer2, "billing", "dev")), CodeSourceLocal)
		if res := w.run(t, w.rw(), first); !res.OK {
			t.Fatalf("%s: %+v", first.Op, res)
		}
		res := w.run(t, w.rw(), attachJob("dev", gServer2, "billing", "dev"))
		wantConfig(t, res, ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyMissing, NeedsAccept: true})
		p := w.get(t, "dev")
		if *p.Source != srcOf(gServer2, "billing", "dev") || !p.SourceFromParent || !p.RemoteWritten {
			t.Fatalf("after %s then attach: %+v", first.Op, p)
		}
		if err := w.store.Delete("dev"); err != nil {
			t.Fatal(err)
		}
	}
}

// A store write that fails answers config_failed with the fixed text; the
// cause (with its path) is only in the agent log.
func TestConfigStoreWriteFailure(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	// A folder where Save writes its temporary file: the write fails.
	if err := os.MkdirAll(filepath.Join(w.store.Dir, "profiles", "dev.json.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	res := w.run(t, w.rw(), attachJob("dev", gServer, "billing", "dev"))
	wantRefusal(t, res, CodeConfigFailed)
	if strings.Contains(res.Error, w.store.Dir) || !strings.Contains(w.log.String(), "the profile could not be written") {
		t.Fatalf("answer %q log %q", res.Error, w.log.String())
	}
	if w.exists("dev") {
		t.Fatal("written")
	}
	// detach of a profile with a source, same failure.
	src := srcOf(gServer, "billing", "dev")
	w.save(t, profile.Profile{Name: "ok", Source: &src})
	if err := os.MkdirAll(filepath.Join(w.store.Dir, "profiles", "ok.json.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, w.run(t, w.rw(), detachJob("ok")), CodeConfigFailed)
}

// A store whose lock cannot be taken (its folder is a file): attach and
// detach answer config_failed with the fixed text, never the raw error (the
// hub would otherwise call it an invalid answer); the cause is in the log.
func TestConfigStoreLockFailure(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	file := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.store = &profile.Store{Dir: file}
	for _, j := range []Job{attachJob("dev", gServer, "billing", "dev"), detachJob("dev")} {
		res := w.run(t, w.rw(), j)
		wantRefusal(t, res, CodeConfigFailed)
		out := mustPassHubCheck(t, j, res)
		if out.Code != CodeConfigFailed || strings.Contains(out.Error, file) {
			t.Fatalf("%s: hub answer %+v", j.Op, out)
		}
	}
	if !strings.Contains(w.log.String(), "the profile store could not be used") {
		t.Fatalf("log %q", w.log.String())
	}
	// No store at all.
	res := w.run(t, Target{Role: RoleReadWrite, Allowance: onlyAllows(CapConfig)}, detachJob("dev"))
	wantRefusal(t, res, CodeConfigFailed)
}

// The guard and the write run under one store lock: while another holder has
// the lock, attach writes nothing; once it lets go, attach goes on.
func TestConfigUnderOneStoreLock(t *testing.T) {
	installFakeStatus(t)
	w := newConfigWorld(t)
	held, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = w.store.WithLock(func(l profile.Locked) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	done := make(chan Result, 1)
	go func() { done <- w.run(t, w.rw(), attachJob("dev", gServer, "billing", "dev")) }()
	select {
	case res := <-done:
		t.Fatalf("attach went on while the lock was held: %+v", res)
	case <-time.After(300 * time.Millisecond):
	}
	if w.exists("dev") {
		t.Fatal("written while the lock was held")
	}
	close(release)
	select {
	case res := <-done:
		if !res.OK || !w.exists("dev") {
			t.Fatalf("after the release: %+v", res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("attach never finished")
	}
}

// No fetch and no credential-store read during attach, detach and
// inventory: the profile points at a fake config server, which counts zero
// requests.
func TestConfigNoFetchOnAttachDetachInventory(t *testing.T) {
	isolateHome(t)
	st := installFakeStatus(t)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	server := "http://" + srv.Listener.Addr().String()
	w := newConfigWorld(t)
	st.login(server, "billing", "dev")
	j := attachJob("dev", server, "billing", "dev")
	wantConfig(t, w.run(t, w.rw(), j), ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: configsrc.KeyStored, NeedsAccept: true})
	tg := w.rw()
	tg.Caps = []string{CapInventory}
	if res := w.run(t, tg, Job{Op: OpInventory}); !res.OK || res.Inventory == nil {
		t.Fatalf("inventory: %+v", res)
	}
	wantConfig(t, w.run(t, w.rw(), detachJob("dev")), ConfigResult{Changed: true})
	if n := hits.Load(); n != 0 {
		t.Fatalf("the config server got %d requests", n)
	}
}

// Source scan (section 9 group 5): the remote package's non-test files name
// no key lookup, no credential store, no fetch, no config-server client and
// not profileops.
func TestRemoteSourceNamesNoKeyLookupOrFetch(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{"FindKey", "FindAppKey", "keyring", ".Fetch(", "configsrc.Client", "profileops"}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range banned {
			if bytes.Contains(b, []byte(word)) {
				t.Errorf("%s names %q", f, word)
			}
		}
	}
}

// The agent's log line of a config job names the op, the profile, ok,
// changed and the code; never the server, the app or the env.
func TestConfigJobLine(t *testing.T) {
	j := attachJob("dev", gServer, "billing-app", "staging-env")
	line := configJobLine(j, Result{OK: true, Config: &ConfigResult{Changed: true}})
	if line != `parent op=config.attach profile="dev" ok=true changed=true code=` {
		t.Fatalf("line %q", line)
	}
	line = configJobLine(j, Result{Code: CodeSourceLocal})
	if line != `parent op=config.attach profile="dev" ok=false changed=false code=source_local` {
		t.Fatalf("line %q", line)
	}
	for _, s := range []string{gServer, "billing-app", "staging-env"} {
		if strings.Contains(line, s) {
			t.Fatalf("line %q holds %q", line, s)
		}
	}
}
