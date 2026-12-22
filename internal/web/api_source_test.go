package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase G, section 4.10 (test group 7): the config-server source routes over
// the whole web stack and a real hub, with a fake child "kid" that runs
// config jobs on its own profile store (the real config_exec) unless a test
// scripts its answer.

const srcCanary = "CHILD-CANARY-source-text"

// srcChild is the fake child: it records every job and answers config jobs
// with script when set, everything else with remote.ExecuteJob.
type srcChild struct {
	mu     sync.Mutex
	jobs   []remote.Job
	script func(remote.Job) remote.Result
	gate   chan struct{} // when set, a config job waits for it
}

func (c *srcChild) received() []remote.Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]remote.Job(nil), c.jobs...)
}

func (c *srcChild) setScript(f func(remote.Job) remote.Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.script = f
}

func srcRunChild(ctx context.Context, pub http.Handler, cred string, target remote.Target, c *srcChild) {
	cl := &http.Client{Transport: &localTransport{handler: pub}}
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://local/v1/agent/poll", nil)
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := cl.Do(req)
		if err != nil {
			return
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			agentIdle(ctx)
			continue
		}
		var job remote.Job
		err = json.NewDecoder(resp.Body).Decode(&job)
		resp.Body.Close()
		if err != nil {
			continue
		}
		c.mu.Lock()
		c.jobs = append(c.jobs, job)
		script, gate := c.script, c.gate
		c.mu.Unlock()
		var res remote.Result
		switch {
		case job.IsConfig() && gate != nil:
			select {
			case <-gate:
			case <-ctx.Done():
				return
			}
			res = remote.ExecuteJob(target, job)
		case job.IsConfig() && script != nil:
			res = script(job)
		default:
			res = remote.ExecuteJob(target, job)
		}
		body, _ := json.Marshal(res)
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/v1/agent/result/"+job.ID, bytes.NewReader(body))
		req2.Header.Set("Authorization", "Bearer "+cred)
		if resp2, err := cl.Do(req2); err == nil {
			resp2.Body.Close()
		}
	}
}

type srcEnv struct {
	*dfEnv
	store *profile.Store
	kid   *srcChild
}

type srcOpts struct {
	role         remote.Role
	noMirror     bool
	relayTimeout time.Duration
}

func newSrcEnv(t *testing.T, o srcOpts) *srcEnv {
	t.Helper()
	t.Setenv("ENVMGR_CONFIG_API_KEY", "")
	if o.role == "" {
		o.role = remote.RoleReadWrite
	}
	if o.relayTimeout == 0 {
		o.relayTimeout = 5 * time.Second
	}
	dir := t.TempDir()
	dfWriteCreds(t, dir)
	creds, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	notifier := &coreNotifier{}
	hubLog := &coreLogBuffer{}
	state := remote.NewHubState(dir)
	hub, err := remote.NewHub(remote.HubConfig{
		State: state, Logger: log.New(hubLog, "", 0),
		PollTimeout: 300 * time.Millisecond, RelayTimeout: o.relayTimeout, OfflineAfter: 2 * time.Second,
		Notifier: notifier,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	webLog := &coreLogBuffer{}
	stack := newWebStack(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }, dir, log.New(webLog, "", 0))
	e := &srcEnv{dfEnv: &dfEnv{stack: stack, hub: hub, state: state, dir: dir, sessMgr: sessMgr, sess: sess, secret: creds.TOTPSecret, notifier: notifier, webLog: webLog, hubLog: hubLog, clock: useTOTPTestClock(t)}}
	enroll := func(name string, role remote.Role, mirror bool) string {
		t.Helper()
		inv, _, err := state.CreateInvite(name, role, time.Hour, remote.CapInventory)
		if err != nil {
			t.Fatal(err)
		}
		rec, cred, err := state.Enroll(inv, "")
		if err != nil {
			t.Fatal(err)
		}
		if mirror {
			if err := state.SetLocalCap(rec, remote.CapConfig, true); err != nil {
				t.Fatal(err)
			}
		}
		return cred
	}
	cred := enroll("kid", o.role, !o.noMirror)
	enroll("sleepy", remote.RoleReadWrite, true) // never polls: offline
	e.store = &profile.Store{Dir: t.TempDir()}
	e.kid = &srcChild{}
	target := remote.Target{Store: e.store, Role: o.role, Caps: []string{remote.CapInventory},
		Allowance: func(c string) (bool, error) { return c == remote.CapConfig, nil }}
	startAgent(t, func(ctx context.Context) { srcRunChild(ctx, hub.PublicHandler(), cred, target, e.kid) })
	waitOnline(t, hub, "kid")
	return e
}

func srcPath(machine, prof string) string {
	return "/api/v1/machines/" + machine + "/profiles/" + prof + "/source"
}

func srcBody(server, app, env, code string) map[string]any {
	b := map[string]any{"server": server, "app": app, "env": env}
	if code != "" {
		b["totpCode"] = code
	}
	return b
}

const srcServer = "https://config.example.com"

// attach sends an attach in a new session.
func (e *srcEnv) attach(t *testing.T, machine, prof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPut, srcPath(machine, prof), e.newSession(t), "", body, nil)
}

func (e *srcEnv) detach(t *testing.T, machine, prof string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodDelete, srcPath(machine, prof), e.sess, "", body, nil)
}

func (e *srcEnv) auditCount(t *testing.T) int { return len(hdlAuditEntries(t, e.dir)) }

// codeStillUnused fails unless code is still accepted: a good attach with
// it succeeds (a claimed step would be refused 401).
func (e *srcEnv) codeStillUnused(t *testing.T, what, code string) {
	t.Helper()
	rec := e.attach(t, "kid", "unused-check", srcBody(srcServer, "probe", "dev", code))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: the TOTP step was spent (a later attach with it: %d %s)", what, rec.Code, rec.Body)
	}
}

func (e *srcEnv) saveInventory(t *testing.T, profiles ...remote.InventoryProfile) {
	t.Helper()
	if err := e.state.SaveInventory("kid", remote.InventoryResult{Profiles: profiles}); err != nil {
		t.Fatal(err)
	}
}

func wantCodeErr(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code, text string) {
	t.Helper()
	dfWantError(t, what, rec, status, code, text)
}

func TestAttachSourceThroughRealChild(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	rec := e.attach(t, "kid", "dev", srcBody(srcServer, "billing-service", "dev", e.code(t)))
	hdlWant(t, "attach", rec, http.StatusOK)
	got := dfDecode[attachResponse](t, rec)
	want := attachResponse{Changed: true, KeyState: "missing", NeedsAccept: true, Source: attachSourceView{Type: "config-server", Server: srcServer, App: "billing-service", Env: "dev", SetBy: "parent"}}
	if got != want {
		t.Fatalf("answer %+v, want %+v", got, want)
	}
	p, err := e.store.Get("dev")
	if err != nil || p.Source == nil || !p.SourceFromParent || !p.RemoteWritten || p.Source.Server != srcServer {
		t.Fatalf("child profile %+v %v", p, err)
	}
	last := hdlLastEntry(t, e.dir)
	if last.Op != "profiles.source-attach" || last.Who != "admin" || last.Machine != "kid" || last.Profile != "dev" ||
		last.Target != srcServer || last.App != "billing-service" || last.Env != "dev" || last.Result != "ok" {
		t.Fatalf("audit %+v", last)
	}
	ev := e.notifier.coreNamed("profile.changed")
	if len(ev) != 1 || ev[0].fields["op"] != "config.attach" || ev[0].fields["profile"] != "dev" || len(ev[0].fields) != 3 {
		t.Fatalf("events %+v", ev)
	}
	// Equal again: unchanged, no event.
	rec = e.attach(t, "kid", "dev", srcBody(srcServer, "billing-service", "dev", e.code(t)))
	hdlWant(t, "attach again", rec, http.StatusOK)
	if got := dfDecode[attachResponse](t, rec); got.Changed || got.Source.SetBy != "parent" {
		t.Fatalf("repeat %+v", got)
	}
	if n := len(e.notifier.coreNamed("profile.changed")); n != 1 {
		t.Fatalf("an unchanged attach fired profile.changed (%d)", n)
	}
	// Detach, then nothing to detach.
	rec = e.detach(t, "kid", "dev", nil)
	hdlWant(t, "detach", rec, http.StatusOK)
	if got := dfDecode[detachResponse](t, rec); !got.Changed {
		t.Fatal("detach answered unchanged")
	}
	last = hdlLastEntry(t, e.dir)
	if last.Op != "profiles.source-detach" || last.Target != "" || last.App != "" || last.Env != "" || last.Result != "ok" {
		t.Fatalf("detach audit %+v", last)
	}
	rec = e.detach(t, "kid", "dev", nil)
	hdlWant(t, "detach again", rec, http.StatusOK)
	if got := dfDecode[detachResponse](t, rec); got.Changed {
		t.Fatal("second detach answered changed")
	}
	wantCodeErr(t, "detach a missing profile", e.detach(t, "kid", "nope", nil), http.StatusNotFound, "not_found", "profile not found")
	// A person-set different source: the child refuses source_local.
	if err := e.store.Save(profile.Profile{Name: "mine", Vars: map[string]string{}, Source: &profile.Source{Type: profile.SourceConfigServer, Server: "https://other.example.com", App: "a", Env: "b"}}); err != nil {
		t.Fatal(err)
	}
	wantCodeErr(t, "over a person-set source", e.attach(t, "kid", "mine", srcBody(srcServer, "a", "b", e.code(t))), http.StatusConflict, remote.CodeSourceLocal, remote.ConfigErrorText(remote.CodeSourceLocal))
}

// attachGrammarRows are the group 4 rows: refused and accepted servers.
var attachRefusedServers = []string{
	"https://a.test$(touch$IFS'x')", "https://a.test;id", "https://a.test&calc", "https://a.test|x",
	"https://a.test/x$(id)", "https://a.test/`id`", "https://a.test/'x'", `https://a.test/"x"`, `https://a.test/a\b`,
	"https://a.test/<x>", "https://a.test/(x)", "https://a.test/%0a", "https://a.test/%41", "https://a.test/~x",
	"https://a.test/a+b", "https://a.test/a=b", "https://a.test/a,b", "https://u@a.test", "https://a.test?x=1",
	"https://a.test#x", "https://A.test", "HTTPS://a.test", "http://LOCALHOST", "http://localhost:8080",
	"http://cfg.localhost", "http://10.0.0.5", "https://123", "https://" + strings.Repeat("a", 64) + ".test",
	"https://" + strings.Repeat("a.", 126) + "ab", "https://-a.test", "https://a-.test", "http://127.01.0.1",
	"http://127.1", "http://[::ffff:127.0.0.1]:9000", "http://[0:0:0:0:0:0:0:1]:9000", "http://127.1:9000",
	"http://localhost:9000", "https://a.test:0", "https://a.test:65536", "https://a.test:080", "https://a.test/a//b",
	"https://a.test/.", "https://a.test/..", "https://a.test/", "https://config.example.com/",
	" https://a.test", "https://a.test ", "https://a .test", "https://a.test/\x01", "https://bücher.example",
	"https://a.test/" + strings.Repeat("p", 242),
}

var attachAcceptedServers = []string{
	"https://config.example.com", "https://xn--bcher-kva.example:8443/tenant-a/v1", "https://10.0.0.5",
	"https://[::1]", "http://127.0.0.1:8080", "http://127.0.0.2:9000", "http://[::1]:9000",
}

// stepsAF is the verdict of the body checks before Job.Validate.
func stepsAF(req attachRequest) string {
	text := attachBodyError("dev", req)
	if text == attachTextRules {
		return ""
	}
	return text
}

func TestAttachBodyRules(t *testing.T) {
	for _, s := range attachRefusedServers {
		if text := attachBodyError("dev", attachRequest{Server: s, App: "a", Env: "b"}); text == "" {
			t.Errorf("server %q passed the body rules", s)
		}
	}
	for _, s := range attachAcceptedServers {
		if text := attachBodyError("dev", attachRequest{Server: s, App: "a", Env: "b"}); text != "" {
			t.Errorf("server %q refused: %s", s, text)
		}
	}
	// The texts and their order.
	for _, c := range []struct {
		req  attachRequest
		want string
	}{
		{attachRequest{App: "a", Env: "b"}, attachTextRequired},
		{attachRequest{Server: srcServer, Env: "b"}, attachTextRequired},
		{attachRequest{Server: srcServer, App: "a"}, attachTextRequired},
		{attachRequest{Server: "https://a.test/" + strings.Repeat("p", 242), App: "", Env: "b"}, attachTextRequired},
		{attachRequest{Server: "https://a.test/" + strings.Repeat("é", 200), App: "a", Env: "b"}, attachTextLength},
		{attachRequest{Server: "https://bücher.example", App: "a", Env: "b"}, attachTextASCII},
		{attachRequest{Server: "https://a.test ", App: "a", Env: "b"}, attachTextASCII},
		{attachRequest{Server: "ftp://a.test", App: "a", Env: "b"}, attachTextURL},
		{attachRequest{Server: "https://u@a.test", App: "a", Env: "b"}, attachTextURL},
		{attachRequest{Server: "http://10.0.0.5", App: "a", Env: "b"}, attachTextURL},
		{attachRequest{Server: "https://a.test/", App: "a", Env: "b"}, attachTextGrammar},
		{attachRequest{Server: "HTTPS://a.test", App: "a", Env: "b"}, attachTextGrammar},
		{attachRequest{Server: "http://localhost:9000", App: "a", Env: "b"}, attachTextGrammar},
		{attachRequest{Server: srcServer, App: ".a", Env: "b"}, attachTextSegment},
		{attachRequest{Server: srcServer, App: "a/b", Env: "b"}, attachTextSegment},
		{attachRequest{Server: srcServer, App: "a", Env: strings.Repeat("e", 129)}, attachTextSegment},
	} {
		if got := attachBodyError("dev", c.req); got != c.want {
			t.Errorf("%+v: %q, want %q", c.req, got, c.want)
		}
	}
	// No input passes (a)-(f) and fails (g).
	apps := []string{"a", "billing-service", ".x", "x/y", strings.Repeat("e", 128), strings.Repeat("e", 129), ""}
	for _, s := range append(append([]string{}, attachRefusedServers...), attachAcceptedServers...) {
		for _, app := range apps {
			req := attachRequest{Server: s, App: app, Env: "dev"}
			if stepsAF(req) == "" && attachJob("dev", req).Validate() != nil {
				t.Errorf("%+v passes (a)-(f) and fails Job.Validate", req)
			}
		}
	}
}

// Over HTTP: a refused body answers 400 with its text, writes no audit line,
// relays nothing and leaves the TOTP step unused.
func TestAttachBodyRefusedBeforeTOTP(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	code := e.code(t)
	before := e.auditCount(t)
	for _, s := range []string{"http://[::ffff:127.0.0.1]:9000", "http://[0:0:0:0:0:0:0:1]:9000", "https://a.test;id", "HTTPS://a.test", "https://a.test/"} {
		rec := e.attach(t, "kid", "dev", srcBody(s, "a", "b", code))
		hdlWant(t, s, rec, http.StatusBadRequest)
	}
	hdlWant(t, "unknown key", e.attach(t, "kid", "dev", map[string]any{"server": srcServer, "app": "a", "env": "b", "totpCode": code, "apiKey": "x"}), http.StatusBadRequest)
	hdlWant(t, "invalid profile name", e.attach(t, "kid", "-bad", srcBody(srcServer, "a", "b", code)), http.StatusBadRequest)
	hdlWant(t, "invalid machine name", e.attach(t, "-bad", "dev", srcBody(srcServer, "a", "b", code)), http.StatusBadRequest)
	if e.auditCount(t) != before || len(e.kid.received()) != 0 {
		t.Fatal("a refused body was audited or relayed")
	}
	e.codeStillUnused(t, "body refusals", code)
}

// Steps 3 and 4: the hub's refusals come before the TOTP step, are audited
// and relay nothing.
func TestAttachHubRefusalsBeforeTOTP(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	code := e.code(t)
	cases := []struct {
		what    string
		machine string
		prof    string
		body    map[string]any
		status  int
		code    string
		text    string
		prepare func()
	}{
		{"unknown machine", "ghost", "dev", srcBody(srcServer, "a", "b", code), http.StatusNotFound, "not_found", "machine not found", nil},
		{"offline machine", "sleepy", "dev", srcBody(srcServer, "a", "b", code), http.StatusConflict, "offline", "agent is offline", nil},
		{"references", "kid", "locked", srcBody(srcServer, "a", "b", code), http.StatusConflict, remote.CodeSecretProfile, remote.ConfigErrorText(remote.CodeSecretProfile), func() {
			e.saveInventory(t, remote.InventoryProfile{Name: "locked", HasReferences: true})
		}},
		{"a different person-set source", "kid", "mine", srcBody(srcServer, "a", "b", code), http.StatusConflict, remote.CodeSourceLocal, remote.ConfigErrorText(remote.CodeSourceLocal), func() {
			e.saveInventory(t, remote.InventoryProfile{Name: "mine", Config: &remote.InventoryConfig{Type: "config-server", Server: "https://other.example.com", App: "a", Env: "b", SetBy: "local", KeyState: "unknown", RemoteNames: []string{}}})
		}},
		{"a hidden person-set source with another app", "kid", "hid", srcBody(srcServer, "x", "b", code), http.StatusConflict, remote.CodeSourceLocal, remote.ConfigErrorText(remote.CodeSourceLocal), func() {
			e.saveInventory(t, remote.InventoryProfile{Name: "hid", Config: &remote.InventoryConfig{Type: "config-server", ServerHidden: true, App: "a", Env: "b", SetBy: "local", KeyState: "unknown", RemoteNames: []string{}}})
		}},
	}
	for _, c := range cases {
		if c.prepare != nil {
			c.prepare()
		}
		before := e.auditCount(t)
		rec := e.attach(t, c.machine, c.prof, c.body)
		wantCodeErr(t, c.what, rec, c.status, c.code, c.text)
		entries := hdlAuditEntries(t, e.dir)
		if len(entries) != before+1 || entries[len(entries)-1].Result != "error" || entries[len(entries)-1].Op != "profiles.source-attach" {
			t.Fatalf("%s: not audited as one error line", c.what)
		}
	}
	// The inventory unreadable: 500, audited, no code spent.
	if err := os.WriteFile(filepath.Join(e.dir, "inventory.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", code))
	hdlWant(t, "inventory unreadable", rec, http.StatusInternalServerError)
	if last := hdlLastEntry(t, e.dir); last.Result != "error" || last.Error != "internal error" {
		t.Fatalf("inventory failure audit %+v", last)
	}
	if err := os.Remove(filepath.Join(e.dir, "inventory.json")); err != nil {
		t.Fatal(err)
	}
	if n := len(e.kid.received()); n != 0 {
		t.Fatalf("refused attaches relayed %d jobs", n)
	}
	e.codeStillUnused(t, "hub refusals", code)
}

func TestAttachRefusedWithoutMirrorOrReadOnly(t *testing.T) {
	for _, o := range []struct {
		opts   srcOpts
		status int
		code   string
		text   string
	}{
		{srcOpts{noMirror: true}, http.StatusForbidden, remote.CodeNotGranted, remote.ErrAgentNoConfig.Error()},
		{srcOpts{role: remote.RoleReadOnly}, http.StatusForbidden, "read_only", remote.ErrAgentReadOnly.Error()},
	} {
		e := newSrcEnv(t, o.opts)
		code := e.code(t)
		wantCodeErr(t, "attach", e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", code)), o.status, o.code, o.text)
		wantCodeErr(t, "detach", e.detach(t, "kid", "dev", nil), o.status, o.code, o.text)
		if len(e.kid.received()) != 0 {
			t.Fatal("a refused job was relayed")
		}
		last := hdlLastEntry(t, e.dir)
		if last.Result != "error" {
			t.Fatalf("not audited: %+v", last)
		}
		if o.code == remote.CodeNotGranted && last.Error != "config-server sources were not granted" {
			t.Fatalf("audit reason %q", last.Error)
		}
	}
}

// With a hidden person-set server and the same app and env the hub cannot
// tell, so it relays (the child decides); a configInvalid profile gets no
// pre-check either.
func TestAttachHiddenAndInvalidReachTheChild(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	e.saveInventory(t,
		remote.InventoryProfile{Name: "hid", Config: &remote.InventoryConfig{Type: "config-server", ServerHidden: true, App: "a", Env: "b", SetBy: "local", KeyState: "unknown", RemoteNames: []string{}}},
		remote.InventoryProfile{Name: "bad", ConfigInvalid: true},
	)
	e.kid.setScript(func(remote.Job) remote.Result {
		return remote.Result{OK: true, Config: &remote.ConfigResult{SetBy: "local", KeyState: "missing"}}
	})
	rec := e.attach(t, "kid", "hid", srcBody(srcServer, "a", "b", e.code(t)))
	hdlWant(t, "hidden", rec, http.StatusOK)
	if got := dfDecode[attachResponse](t, rec); got.Changed || got.NeedsAccept || got.Source.SetBy != "local" {
		t.Fatalf("hidden answer %+v", got)
	}
	hdlWant(t, "configInvalid", e.attach(t, "kid", "bad", srcBody(srcServer, "a", "b", e.code(t))), http.StatusOK)
	if n := len(e.kid.received()); n != 2 {
		t.Fatalf("jobs %d, want 2", n)
	}
}

// The TOTP step: missing 400, wrong 401 (the session kept), replayed 401,
// each audited as a failed re-check; a token 403; no CSRF header 403.
func TestAttachTOTPAndCallers(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	before := e.auditCount(t)
	rec := e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", ""))
	hdlWant(t, "no code", rec, http.StatusBadRequest)
	if hdlErrorText(t, rec) != "totpCode is required" {
		t.Fatalf("no code text %q", hdlErrorText(t, rec))
	}
	sess := e.newSession(t)
	rec = e.do(t, http.MethodPut, srcPath("kid", "dev"), sess, "", srcBody(srcServer, "a", "b", coreWrongTOTP(t, e.secret)), nil)
	hdlWant(t, "wrong code", rec, http.StatusUnauthorized)
	if _, err := e.sessMgr.Validate(sess.ID); err != nil {
		t.Fatal("a wrong code ended the session")
	}
	code := e.code(t)
	hdlWant(t, "good", e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", code)), http.StatusOK)
	hdlWant(t, "replayed", e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", code)), http.StatusUnauthorized)
	entries := hdlAuditEntries(t, e.dir)[before:]
	var results []string
	for _, a := range entries {
		results = append(results, a.Result+":"+a.Error)
	}
	want := []string{"error:" + attachTextTOTPFailed, "error:" + attachTextTOTPFailed, "ok:", "error:" + attachTextTOTPFailed}
	if strings.Join(results, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v, want %v", results, want)
	}
	if n := len(e.kid.received()); n != 1 {
		t.Fatalf("jobs %d, want 1", n)
	}
	tok := hdlNewToken(t, e.dir, "all", "read", "profiles:write", "hosts:write", "webhooks:admin", "dotfiles:write", "packages:request")
	rec = e.do(t, http.MethodPut, srcPath("kid", "dev"), nil, tok, srcBody(srcServer, "a", "b", e.code(t)), nil)
	hdlWant(t, "token", rec, http.StatusForbidden)
	if hdlErrorText(t, rec) != "not available to API tokens" {
		t.Fatalf("token text %q", hdlErrorText(t, rec))
	}
	r := dfRequest(t, http.MethodPut, srcPath("kid", "dev"), e.newSession(t), "", srcBody(srcServer, "a", "b", e.code(t)), nil)
	r.Header.Del("X-CSRF-Token")
	hdlWant(t, "no CSRF", e.serve(r), http.StatusForbidden)
}

func TestAttachTOTPLockout(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	sess := e.newSession(t)
	var rec *httptest.ResponseRecorder
	for i := 0; i < 20; i++ {
		rec = e.do(t, http.MethodPut, srcPath("kid", "dev"), sess, "", srcBody(srcServer, "a", "b", coreWrongTOTP(t, e.secret)), nil)
		if rec.Code == http.StatusTooManyRequests {
			break
		}
	}
	hdlWant(t, "lockout", rec, http.StatusTooManyRequests)
}

// Detach: tokens with profiles:write may, others not; the body forms.
func TestDetachCallersAndBody(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	writer := hdlNewToken(t, e.dir, "writer", "profiles:write")
	rec := e.do(t, http.MethodDelete, srcPath("kid", "nope-or-not"), nil, writer, nil, nil)
	wantCodeErr(t, "profiles:write token", rec, http.StatusNotFound, "not_found", "profile not found")
	if last := hdlLastEntry(t, e.dir); last.Who != "token:writer" || last.Op != "profiles.source-detach" {
		t.Fatalf("token audit %+v", last)
	}
	if err := e.store.Save(profile.Profile{Name: "dev", Vars: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	hdlWant(t, "profiles:write token on a profile", e.do(t, http.MethodDelete, srcPath("kid", "dev"), nil, writer, nil, nil), http.StatusOK)
	for _, scope := range []string{"read", "hosts:write", "dotfiles:write", "packages:request", "webhooks:admin"} {
		tok := hdlNewToken(t, e.dir, "t-"+strings.ReplaceAll(scope, ":", "-"), scope)
		hdlWant(t, scope, e.do(t, http.MethodDelete, srcPath("kid", "dev"), nil, tok, nil, nil), http.StatusForbidden)
	}
	for _, body := range []any{nil, "", "  \n\t", "{}", " {} "} {
		hdlWant(t, "body "+jsonish(body), e.detach(t, "kid", "dev", body), http.StatusOK)
	}
	before := len(e.kid.received())
	for _, body := range []string{`{"x":1}`, `[]`, `{} {}`, `null`, `"x"`, `{`} {
		rec := e.detach(t, "kid", "dev", body)
		hdlWant(t, "body "+body, rec, http.StatusBadRequest)
		if hdlErrorText(t, rec) != "invalid request body" {
			t.Fatalf("body %s text %q", body, hdlErrorText(t, rec))
		}
	}
	big := "{" + strings.Repeat(" ", 1<<20+10) + "}"
	hdlWant(t, "body over 1 MiB", e.detach(t, "kid", "dev", big), http.StatusRequestEntityTooLarge)
	if len(e.kid.received()) != before {
		t.Fatal("a refused detach was relayed")
	}
	// References in the stored inventory: 409 before the relay.
	e.saveInventory(t, remote.InventoryProfile{Name: "locked", HasReferences: true})
	wantCodeErr(t, "references", e.detach(t, "kid", "locked", nil), http.StatusConflict, remote.CodeSecretProfile, remote.ConfigErrorText(remote.CodeSecretProfile))
	wantCodeErr(t, "offline", e.detach(t, "sleepy", "dev", nil), http.StatusConflict, "offline", "agent is offline")
	wantCodeErr(t, "unknown machine", e.detach(t, "ghost", "dev", nil), http.StatusNotFound, "not_found", "machine not found")
}

func jsonish(v any) string {
	if v == nil {
		return "none"
	}
	return strings.TrimSpace(v.(string))
}

// configChildRefusal over HTTP: every child code maps to its status, code
// and fixed text, audited with the same text; the child's own words reach
// no answer, audit line, event or log.
func TestSourceChildRefusals(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	cases := []struct {
		answer remote.Result
		status int
		code   string
		detach bool
	}{
		{remote.Result{Code: remote.CodeReadOnly, Error: srcCanary}, http.StatusForbidden, "read_only", false},
		{remote.Result{Code: remote.CodeSecretProfile, Error: srcCanary}, http.StatusConflict, remote.CodeSecretProfile, false},
		{remote.Result{Code: remote.CodeSourceLocal, Error: srcCanary}, http.StatusConflict, remote.CodeSourceLocal, false},
		{remote.Result{Error: `unknown operation "config.attach"`}, http.StatusConflict, remote.CodeUnknownOperation, false},
		{remote.Result{Code: remote.CodeInvalidRequest, Error: srcCanary}, http.StatusConflict, remote.CodeInvalidRequest, false},
		{remote.Result{Code: remote.CodeConfigFailed, Error: srcCanary}, http.StatusBadGateway, remote.CodeConfigFailed, false},
		{remote.Result{Error: srcCanary}, http.StatusBadGateway, remote.CodeInvalidAnswer, false},
		{remote.Result{OK: true, Config: &remote.ConfigResult{Changed: true, KeyState: "env", SetBy: "parent"}}, http.StatusBadGateway, remote.CodeInvalidAnswer, false},
		{remote.Result{OK: true}, http.StatusBadGateway, remote.CodeInvalidAnswer, true},
		{remote.Result{Code: remote.CodeConfigFailed, Error: srcCanary}, http.StatusBadGateway, remote.CodeConfigFailed, true},
		{remote.Result{NotFound: true, Error: srcCanary}, http.StatusNotFound, "not_found", true},
		{remote.Result{Code: remote.CodeNotGranted, Error: srcCanary}, http.StatusForbidden, remote.CodeNotGranted, false},
	}
	for _, c := range cases {
		answer := c.answer
		e.kid.setScript(func(remote.Job) remote.Result { return answer })
		var rec *httptest.ResponseRecorder
		if c.detach {
			rec = e.detach(t, "kid", "dev", nil)
		} else {
			rec = e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", e.code(t)))
		}
		text := remote.ConfigErrorText(c.code)
		wantCodeErr(t, c.code, rec, c.status, c.code, text)
		if last := hdlLastEntry(t, e.dir); last.Result != "error" || last.Error != text {
			t.Fatalf("%s: audit %+v", c.code, last)
		}
	}
	// The not_granted answer dropped the mirror: the next attach is refused
	// at the hub.
	n := len(e.kid.received())
	wantCodeErr(t, "after the drop", e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", e.code(t))), http.StatusForbidden, remote.CodeNotGranted, remote.ErrAgentNoConfig.Error())
	if len(e.kid.received()) != n {
		t.Fatal("relayed after the mirror drop")
	}
	if strings.Contains(hdlAuditRaw(t, e.dir), srcCanary) || strings.Contains(e.webLog.String(), srcCanary) || strings.Contains(e.hubLog.String(), srcCanary) {
		t.Fatal("the child's text reached the audit log or a log")
	}
	for _, ev := range e.events() {
		for _, v := range ev.fields {
			if strings.Contains(v, srcCanary) {
				t.Fatalf("event %s carries the child's text", ev.name)
			}
		}
	}
	failed := e.notifier.coreNamed("operation.failed")
	if len(failed) == 0 || failed[len(failed)-2].fields["error"] != "profile not found" {
		t.Fatalf("operation.failed for a detach not found: %+v", failed)
	}
}

// An older child behind a mirror that says config: 409 unknown_operation.
// A child that takes the job and never answers: 504 with the
// may-have-been-applied text, audited so.
func TestSourceOlderChildAndTimeout(t *testing.T) {
	e := newSrcEnv(t, srcOpts{relayTimeout: 700 * time.Millisecond})
	e.kid.setScript(func(j remote.Job) remote.Result {
		return remote.Result{Error: "unknown operation " + j.Op}
	})
	wantCodeErr(t, "older child", e.detach(t, "kid", "dev", nil), http.StatusConflict, remote.CodeUnknownOperation, remote.ConfigErrorText(remote.CodeUnknownOperation))
	gate := make(chan struct{})
	e.kid.mu.Lock()
	e.kid.gate = gate
	e.kid.mu.Unlock()
	defer close(gate)
	rec := e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", e.code(t)))
	wantCodeErr(t, "timeout", rec, http.StatusGatewayTimeout, "timeout", "agent did not answer in time; the change may have been applied")
	if last := hdlLastEntry(t, e.dir); last.Error != "no answer; the change may have been applied" {
		t.Fatalf("timeout audit %+v", last)
	}
}

// Idempotency-Key: a replayed attach returns the stored answer with no
// second relay and no second TOTP check.
func TestAttachIdempotencyReplay(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	sess := e.newSession(t)
	body := srcBody(srcServer, "a", "b", e.code(t))
	h := map[string]string{"Idempotency-Key": "attach-once-1"}
	first := e.do(t, http.MethodPut, srcPath("kid", "dev"), sess, "", body, h)
	hdlWant(t, "first", first, http.StatusOK)
	second := e.do(t, http.MethodPut, srcPath("kid", "dev"), sess, "", body, h)
	hdlWant(t, "replay", second, http.StatusOK)
	if first.Body.String() != second.Body.String() {
		t.Fatalf("replay %q, first %q", second.Body, first.Body)
	}
	if n := len(e.kid.received()); n != 1 {
		t.Fatalf("relayed %d times", n)
	}
	if n := len(hdlAuditEntries(t, e.dir)); n != 1 {
		t.Fatalf("audit lines %d, want 1", n)
	}
}

// The audit entry of an attach with a 256-byte server and 128-byte app and
// env holds them whole.
func TestAttachAuditHoldsWholeTarget(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	server := "https://a.test/" + strings.Repeat("p", 241)
	if len(server) != 256 || configsrc.ValidAttachServer(server) != nil {
		t.Fatalf("test server %d bytes", len(server))
	}
	app, env := "a"+strings.Repeat("b", 127), "e"+strings.Repeat("f", 127)
	hdlWant(t, "attach", e.attach(t, "kid", "dev", srcBody(server, app, env, e.code(t))), http.StatusOK)
	last := hdlLastEntry(t, e.dir)
	if last.Target != server || last.App != app || last.Env != env {
		t.Fatalf("audit cut the target: %d %d %d", len(last.Target), len(last.App), len(last.Env))
	}
}

// Config grant removal: TOTP, and the hub refuses at once afterwards.
func TestRemoveConfigGrant(t *testing.T) {
	e := newSrcEnv(t, srcOpts{})
	rec := e.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/config", e.newSession(t), "", map[string]any{"totpCode": e.code(t)}, nil)
	hdlWant(t, "remove config", rec, http.StatusOK)
	if a, _ := e.state.Agent("kid"); remote.HasCap(a.Caps, remote.CapConfig) {
		t.Fatal("config mirror kept")
	}
	wantCodeErr(t, "detach after removal", e.detach(t, "kid", "dev", nil), http.StatusForbidden, remote.CodeNotGranted, remote.ErrAgentNoConfig.Error())
}

// A full job queue answers both routes 409 busy with the neutral text,
// audited with relayAuditMessage's line.
func TestSourceBusyQueue(t *testing.T) {
	e := newSrcEnv(t, srcOpts{relayTimeout: 20 * time.Second})
	gate := make(chan struct{})
	e.kid.mu.Lock()
	e.kid.gate = gate
	e.kid.mu.Unlock()
	results := make(chan *httptest.ResponseRecorder, 16)
	detach := func() { results <- e.detach(t, "kid", "dev", nil) }
	go detach()
	deadline := time.Now().Add(10 * time.Second)
	for len(e.kid.received()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the child never got the first job")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for range 9 {
		go detach()
	}
	var refused *httptest.ResponseRecorder
	select {
	case refused = <-results:
	case <-time.After(10 * time.Second):
		t.Fatal("no detach was refused")
	}
	wantCodeErr(t, "detach to a full queue", refused, http.StatusConflict, "busy", hdlBusyText)
	wantCodeErr(t, "attach to a full queue", e.attach(t, "kid", "dev", srcBody(srcServer, "a", "b", e.code(t))), http.StatusConflict, "busy", hdlBusyText)
	busy := 0
	for _, a := range hdlAuditEntries(t, e.dir) {
		if a.Result == "error" && a.Error == "busy" && (a.Op == "profiles.source-detach" || a.Op == "profiles.source-attach") {
			busy++
		}
	}
	if busy != 2 {
		t.Fatalf("busy audit lines %d, want 2", busy)
	}
	close(gate)
	for range 9 {
		select {
		case rec := <-results:
			if rec.Code != http.StatusOK && rec.Code != http.StatusNotFound {
				t.Fatalf("a queued detach answered %d %s", rec.Code, rec.Body)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("a queued detach never answered")
		}
	}
}
