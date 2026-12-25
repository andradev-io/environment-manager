package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Web tests of the remote dotfiles routes (admin panel phase E, sections 5,
// 9 and 11 of the design note). The child is a scripted fake: it answers
// every dotfiles job with a Result the test chooses (and runs every other
// job with remote.ExecuteJob against a temp store), so each answer goes
// through the real hub: its grant, role and busy checks, its validation of
// the answer, its fixed texts and its webhook events. Nothing here touches a
// real home folder, ENVMGR_HOME or dotfiles repository.

var (
	dfPlanA = strings.Repeat("a", 64)
	dfPlanB = strings.Repeat("b", 64)
)

// dfChildText is error text a child sends; it must never leave the hub.
const dfChildText = "CHILD-SECRET-TEXT /home/someone/.ssh/id_rsa"

const (
	dfHeadOld = "3f2a9c1d0e4b"
	dfHeadNew = "9b1c0d2e3f4a"
	dfBackup  = ".zshrc.envmgr-bak-20261209T101010"
)

// dfChild is the scripted fake child.
type dfChild struct {
	mu      sync.Mutex
	answer  func(remote.Job) remote.Result
	jobs    []remote.Job
	gate    chan struct{}
	arrived chan remote.Job
	store   *profile.Store
}

// setAnswer replaces how the child answers dotfiles jobs.
func (c *dfChild) setAnswer(f func(remote.Job) remote.Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = f
}

// hold makes the next dotfiles jobs wait until the returned release runs.
func (c *dfChild) hold() (release func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	gate := make(chan struct{})
	c.gate = gate
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

// received returns the jobs the child was handed, in order.
func (c *dfChild) received() []remote.Job {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]remote.Job(nil), c.jobs...)
}

// count returns how many jobs of op the child was handed.
func (c *dfChild) count(op string) int {
	n := 0
	for _, j := range c.received() {
		if j.Op == op {
			n++
		}
	}
	return n
}

// dfRepo is the repository state the default answers carry.
func dfRepo(head string) *remote.DotfilesRepo {
	return &remote.DotfilesRepo{Git: true, Branch: "main", Head: head, Upstream: "origin/main", Behind: 2}
}

// dfAnswer is a valid answer per op, shaped as the hub's validation wants.
func dfAnswer(job remote.Job) remote.Result {
	mode := remote.DotfilesModeLink
	if job.Args.Copy {
		mode = remote.DotfilesModeCopy
	}
	switch job.Op {
	case remote.OpDotfilesStatus:
		return remote.Result{OK: true, Dotfiles: &remote.DotfilesResult{Registered: true, Repo: dfRepo(dfHeadOld), Entries: []remote.DotfilesEntry{
			{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", State: "ok"},
			// Failed has no meaning on a status entry: the route drops it.
			{Src: "git/.gitconfig", Dest: "~/.gitconfig", Target: "~/.gitconfig", State: "missing", Failed: true},
			{Src: "win/profile.ps1", Dest: "$PROFILE", Name: "profile.ps1", State: "skipped"},
		}}}
	case remote.OpDotfilesPlan:
		return remote.Result{OK: true, Dotfiles: &remote.DotfilesResult{Registered: true, Repo: dfRepo(dfHeadOld), Mode: mode, PlanID: dfPlanA, Entries: dfPlanEntries()}}
	case remote.OpDotfilesPull:
		return remote.Result{OK: true, Dotfiles: &remote.DotfilesResult{Registered: true, Repo: dfRepo(dfHeadNew), Pulled: &remote.DotfilesPulled{From: dfHeadOld, To: dfHeadNew}}}
	case remote.OpDotfilesLink:
		return remote.Result{OK: true, Dotfiles: &remote.DotfilesResult{Registered: true, Mode: mode, PlanID: job.Args.PlanID, Entries: []remote.DotfilesEntry{
			{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", Op: "ok"},
			{Src: "git/.gitconfig", Dest: "~/.gitconfig", Target: "~/.gitconfig", Op: "linked"},
			{Src: "zsh/.zshrc", Dest: "~/.zshrc", Target: "~/.zshrc", Op: "linked", Backup: dfBackup},
		}}}
	case remote.OpDotfilesUnlink:
		restore := "+restored"
		if job.Args.DryRun {
			restore = "+would-restore"
		}
		return remote.Result{OK: true, Dotfiles: &remote.DotfilesResult{Registered: true, Recorded: 3, Entries: []remote.DotfilesEntry{
			{Src: "bash/.bashrc", Target: "~/.bashrc", Op: "unlinked"},
			{Src: "zsh/.zshrc", Target: "~/.zshrc", Op: "unlinked" + restore, Backup: dfBackup, NewerBackups: 1},
			{Src: "git/.gitconfig", Target: "~/.gitconfig", Op: "kept", Reason: "copy_kept"},
		}}}
	}
	return remote.Result{Error: "unexpected job"}
}

// dfPlanEntries is a plan: one in place, two to change (one moves a file
// aside), one refused.
func dfPlanEntries() []remote.DotfilesEntry {
	return []remote.DotfilesEntry{
		{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", State: "ok", Op: "ok"},
		{Src: "git/.gitconfig", Dest: "~/.gitconfig", Target: "~/.gitconfig", State: "missing", Op: "would-linked"},
		{Src: "zsh/.zshrc", Dest: "~/.zshrc", Target: "~/.zshrc", State: "conflict", Op: "would-linked", Backup: dfBackup},
		{Src: "x/gone", Dest: "~/.gone", Target: "~/.gone", State: "src-missing", Op: "failed", Reason: "not_in_repository", Failed: true},
	}
}

// dfRunChild is the fake child's poll loop.
func dfRunChild(ctx context.Context, pub http.Handler, cred string, target remote.Target, c *dfChild) {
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
		answer, gate := c.answer, c.gate
		c.mu.Unlock()
		select {
		case c.arrived <- job:
		default:
		}
		var res remote.Result
		if job.IsDotfiles() {
			if gate != nil {
				select {
				case <-gate:
				case <-ctx.Done():
					return
				}
			}
			res = answer(job)
		} else {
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

// dfEnv is the whole web stack over a real hub in a temp folder, with admin
// credentials, a capturing notifier, logs, a session and the fake child
// "kid".
type dfEnv struct {
	stack    *webStack
	hub      *remote.Hub
	state    *remote.HubState
	dir      string
	sessMgr  *admin.SessionManager
	sess     *admin.Session
	secret   string
	notifier *coreNotifier
	webLog   *coreLogBuffer
	hubLog   *coreLogBuffer
	child    *dfChild
	clock    *totpTestClock
}

// dfCreds is one admin-creds.json for every dotfiles test: InitCreds hashes
// the password and ten recovery codes, the slow part of dfNewEnv, so it runs
// once and each env gets its own copy of the file (a test that changes it
// changes only its copy; sessions and the TOTP replay rule live in each
// env's own session manager).
var dfCreds struct {
	once sync.Once
	file []byte
	err  error
}

// dfWriteCreds writes a copy of dfCreds into dir.
func dfWriteCreds(t *testing.T, dir string) {
	t.Helper()
	dfCreds.once.Do(func() {
		src := t.TempDir()
		if _, _, err := admin.InitCreds(src, admin.DefaultUsername, testPassword); err != nil {
			dfCreds.err = err
			return
		}
		dfCreds.file, dfCreds.err = os.ReadFile(filepath.Join(src, "admin-creds.json"))
	})
	if dfCreds.err != nil {
		t.Fatalf("InitCreds: %v", dfCreds.err)
	}
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), dfCreds.file, 0o600); err != nil {
		t.Fatal(err)
	}
}

// dfNewEnv starts the stack and the child "kid" with role; allowed puts the
// hub's mirror of the child's dotfiles allowance on its record.
func dfNewEnv(t *testing.T, role remote.Role, allowed bool) *dfEnv {
	t.Helper()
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
		State:        state,
		Logger:       log.New(hubLog, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
		Notifier:     notifier,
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
	e := &dfEnv{stack: stack, hub: hub, state: state, dir: dir, sessMgr: sessMgr, sess: sess, secret: creds.TOTPSecret, notifier: notifier, webLog: webLog, hubLog: hubLog, clock: useTOTPTestClock(t)}
	cred := e.enroll(t, "kid", role, allowed)
	c := &dfChild{answer: dfAnswer, arrived: make(chan remote.Job, 64), store: &profile.Store{Dir: t.TempDir()}}
	target := remote.Target{Store: c.store, Role: role}
	startAgent(t, func(ctx context.Context) { dfRunChild(ctx, hub.PublicHandler(), cred, target, c) })
	waitOnline(t, hub, "kid")
	e.child = c
	return e
}

// enroll enrolls name and returns its credential; allowed adds the hub's
// dotfiles mirror (what `envmgr agent allow dotfiles` on the child does).
func (e *dfEnv) enroll(t *testing.T, name string, role remote.Role, allowed bool) string {
	t.Helper()
	invSecret, _, err := e.state.CreateInvite(name, role, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec, cred, err := e.state.Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		e.allow(t, rec)
	}
	return cred
}

func (e *dfEnv) allow(t *testing.T, rec remote.AgentRecord) {
	t.Helper()
	if err := e.state.SetLocalCap(rec, remote.CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
}

// events returns a copy of the events the notifier captured so far, read
// under its lock: the hub may emit while a test looks.
func (e *dfEnv) events() []coreEvent {
	e.notifier.mu.Lock()
	defer e.notifier.mu.Unlock()
	return append([]coreEvent(nil), e.notifier.events...)
}

// newSession returns a new admin session: the TOTP replay rule lets each
// session use the current step once.
func (e *dfEnv) newSession(t *testing.T) *admin.Session {
	t.Helper()
	s, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// code returns the code of a TOTP step not used yet: the admin account
// accepts each step once (C10 #12), and a test may make several checks in a
// row.
func (e *dfEnv) code(t *testing.T) string {
	t.Helper()
	return e.clock.code(t, e.secret)
}

// dfPath is the route of op on machine.
func dfPath(machine, op string) string {
	return "/api/v1/machines/" + machine + "/dotfiles/" + op
}

// dfBody marshals body: nil sends none, a string or []byte is sent as is.
func dfBody(t *testing.T, body any) []byte {
	t.Helper()
	switch b := body.(type) {
	case nil:
		return nil
	case string:
		return []byte(b)
	case []byte:
		return b
	}
	return coreJSON(t, body)
}

// dfRequest builds a request as sess (cookies and CSRF header) and/or with
// a bearer token, always from the same client IP.
func dfRequest(t *testing.T, method, path string, sess *admin.Session, tok string, body any, headers map[string]string) *http.Request {
	t.Helper()
	r := coreRequest(method, path, dfBody(t, body), headers)
	if sess != nil {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", sess.CSRFToken)
	}
	if tok != "" {
		coreWithToken(r, tok)
	}
	return coreFrom(r, "127.0.0.1")
}

func (e *dfEnv) serve(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.stack.root.ServeHTTP(rec, r)
	return rec
}

// do sends one request through the whole stack.
func (e *dfEnv) do(t *testing.T, method, path string, sess *admin.Session, tok string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return e.serve(dfRequest(t, method, path, sess, tok, body, headers))
}

// post sends op to kid as the env's session.
func (e *dfEnv) post(t *testing.T, op string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPost, dfPath("kid", op), e.sess, "", body, nil)
}

// link sends a link of planID to kid in a new session with the current code.
func (e *dfEnv) link(t *testing.T, planID, mode string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"planId": planID, "mode": mode, "totpCode": e.code(t)}
	return e.do(t, http.MethodPost, dfPath("kid", "link"), e.newSession(t), "", body, headers)
}

// dfDecode decodes a JSON response body into T.
func dfDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

// dfError is the body of a dotfiles refusal.
type dfError struct {
	Error  string                `json:"error"`
	Code   string                `json:"code"`
	Plan   *dotfilesPlanResponse `json:"plan"`
	Result json.RawMessage       `json:"result"`
}

// dfWantError fails unless rec is status with code and the hub's text for
// it.
func dfWantError(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code, text string) dfError {
	t.Helper()
	hdlWant(t, what, rec, status)
	body := dfDecode[dfError](t, rec)
	if body.Code != code || body.Error != text {
		t.Fatalf("%s: code %q error %q, want %q %q", what, body.Code, body.Error, code, text)
	}
	return body
}

// dfAudit returns the dotfiles.* audit entries, oldest first.
func dfAudit(t *testing.T, dir string) []auditEntry {
	t.Helper()
	var out []auditEntry
	for _, e := range hdlAuditEntries(t, dir) {
		if strings.HasPrefix(e.Op, "dotfiles.") {
			out = append(out, e)
		}
	}
	return out
}

// dfAllBodies are valid bodies of the five routes (link with code).
func dfAllBodies(code string) map[string]map[string]any {
	return map[string]map[string]any{
		"status": {},
		"plan":   {"mode": "link"},
		"pull":   {},
		"unlink": {"dryRun": true},
		"link":   {"planId": dfPlanA, "mode": "link", "totpCode": code},
	}
}

var dfOps = []string{"status", "plan", "pull", "link", "unlink"}

// Section 11 group 11: the five routes are registered through the recorder,
// with their scope and the cache policy; link is never for tokens.
func TestDotfilesRouteRules(t *testing.T) {
	e := coreNewEnv(t)
	want := map[string]routeRule{
		"POST /api/v1/machines/{machine}/dotfiles/status": {scope: "dotfiles:write", idem: idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/plan":   {scope: "dotfiles:write", idem: idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/pull":   {scope: "dotfiles:write", idem: idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/unlink": {scope: "dotfiles:write", idem: idemCache},
		"POST /api/v1/machines/{machine}/dotfiles/link":   {scope: scopeNever, idem: idemCache},
	}
	registered := map[string]bool{}
	for _, p := range e.stack.routes.patterns {
		registered[p] = true
	}
	for p, rule := range want {
		if !registered[p] {
			t.Errorf("%s is not registered through the recorder", p)
		}
		if got := apiRouteRules[p]; got != rule {
			t.Errorf("%s: rule %+v, want %+v", p, got, rule)
		}
	}
}

// Status and plan answer the documented shapes with the counts the hub
// computes; their jobs carry exactly the arguments asked for; neither is
// audited nor emits an event.
func TestDotfilesStatusAndPlan(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	rec := e.post(t, "status", map[string]any{})
	hdlWant(t, "status", rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "failed") {
		t.Fatalf("status entries carry a field the route does not: %s", rec.Body.String())
	}
	st := dfDecode[dotfilesStatusResponse](t, rec)
	if st.Machine != "kid" || !st.Registered || st.Repo == nil || st.Repo.Branch != "main" || st.Repo.Behind != 2 || st.Repo.Head != dfHeadOld {
		t.Fatalf("status: %+v", st)
	}
	if len(st.Entries) != 3 || st.Counts != (dotfilesStatusCounts{Total: 3, InPlace: 2, NotInPlace: 1}) {
		t.Fatalf("status entries %+v counts %+v", st.Entries, st.Counts)
	}
	if st.Entries[2].Name != "profile.ps1" || st.Entries[2].Target != "" || st.Entries[2].Dest != "$PROFILE" {
		t.Fatalf("status entry outside home: %+v", st.Entries[2])
	}

	rec = e.post(t, "plan", map[string]any{"mode": "copy"})
	hdlWant(t, "plan copy", rec, http.StatusOK)
	pl := dfDecode[dotfilesPlanResponse](t, rec)
	if pl.Machine != "kid" || pl.Mode != "copy" || pl.PlanID != dfPlanA || pl.Repo == nil {
		t.Fatalf("plan: %+v", pl)
	}
	if pl.Counts != (dotfilesPlanCounts{Change: 2, OK: 1, Skipped: 0, Refused: 1}) {
		t.Fatalf("plan counts %+v", pl.Counts)
	}
	if pl.Entries[2].Backup != dfBackup || pl.Entries[3].Reason != "not_in_repository" || !pl.Entries[3].Failed {
		t.Fatalf("plan entries %+v", pl.Entries)
	}
	rec = e.post(t, "plan", map[string]any{})
	hdlWant(t, "plan without a mode", rec, http.StatusOK)
	if pl := dfDecode[dotfilesPlanResponse](t, rec); pl.Mode != "link" {
		t.Fatalf("plan without a mode: mode %q, want link", pl.Mode)
	}

	jobs := e.child.received()
	if len(jobs) != 3 {
		t.Fatalf("the child got %d jobs, want 3", len(jobs))
	}
	wantArgs := []remote.JobArgs{{}, {Copy: true}, {}}
	for i, op := range []string{remote.OpDotfilesStatus, remote.OpDotfilesPlan, remote.OpDotfilesPlan} {
		if jobs[i].Op != op || !reflect.DeepEqual(jobs[i].Args, wantArgs[i]) {
			t.Fatalf("job %d: %s %+v, want %s %+v", i, jobs[i].Op, jobs[i].Args, op, wantArgs[i])
		}
	}
	if got := dfAudit(t, e.dir); len(got) != 0 {
		t.Fatalf("status and plan were audited: %+v", got)
	}
	if n := len(e.notifier.coreNamed("dotfiles.changed")) + len(e.notifier.coreNamed("operation.failed")); n != 0 {
		t.Fatalf("status and plan emitted %d events", n)
	}
}

// Group 1 (E5): no route accepts a body key that could name a path, a URL, a
// repository, a branch or an entry; nothing is relayed or audited, and the
// TOTP code of a refused link is not spent.
func TestDotfilesBodiesNamingAPathAreRefused(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	code := e.code(t)
	keys := map[string]any{
		"path": "/etc/passwd", "dir": "/tmp/x", "repo": "/srv/repo", "url": "https://example.invalid/r.git",
		"source": "~/.ssh", "branch": "main", "entries": []string{".bashrc"},
	}
	for op, base := range dfAllBodies(code) {
		for k, v := range keys {
			body := map[string]any{k: v}
			for bk, bv := range base {
				body[bk] = bv
			}
			rec := e.post(t, op, body)
			hdlWant(t, op+" with "+k, rec, http.StatusBadRequest)
		}
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("refused bodies relayed %d jobs", len(jobs))
	}
	if got := dfAudit(t, e.dir); len(got) != 0 {
		t.Fatalf("refused bodies were audited: %+v", got)
	}
	rec := e.post(t, "link", dfAllBodies(code)["link"])
	hdlWant(t, "link with the same code after the refusals", rec, http.StatusOK)
}

// Malformed requests are refused before anything is relayed, audited or
// checked against TOTP.
func TestDotfilesMalformedRequestsRefused(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	code := e.code(t)
	cases := []struct {
		name, path string
		body       any
		want       string
	}{
		{"invalid machine name", dfPath("bad%20name!", "status"), map[string]any{}, "invalid machine name"},
		{"invalid machine name on link", dfPath("bad%20name!", "link"), dfAllBodies(code)["link"], "invalid machine name"},
		{"no body", dfPath("kid", "status"), nil, "invalid request body"},
		{"array body", dfPath("kid", "pull"), "[]", "invalid request body"},
		{"trailing data", dfPath("kid", "pull"), "{} {}", "invalid request body"},
		{"plan mode", dfPath("kid", "plan"), map[string]any{"mode": "hardlink"}, "invalid mode (link or copy)"},
		{"link mode", dfPath("kid", "link"), map[string]any{"planId": dfPlanA, "mode": "symlink", "totpCode": code}, "invalid mode (link or copy)"},
		{"no plan id", dfPath("kid", "link"), map[string]any{"mode": "link", "totpCode": code}, "invalid plan id"},
		{"upper-case plan id", dfPath("kid", "link"), map[string]any{"planId": strings.ToUpper(dfPlanA), "totpCode": code}, "invalid plan id"},
		{"short plan id", dfPath("kid", "link"), map[string]any{"planId": dfPlanA[:63], "totpCode": code}, "invalid plan id"},
		{"plan id with a path", dfPath("kid", "link"), map[string]any{"planId": "../" + dfPlanA[:61], "totpCode": code}, "invalid plan id"},
		{"unlink without dryRun", dfPath("kid", "unlink"), map[string]any{}, "dryRun is required"},
		{"unlink dryRun as text", dfPath("kid", "unlink"), map[string]any{"dryRun": "yes"}, "invalid request body"},
	}
	for _, c := range cases {
		rec := e.do(t, http.MethodPost, c.path, e.sess, "", c.body, nil)
		hdlWant(t, c.name, rec, http.StatusBadRequest)
		if got := hdlErrorText(t, rec); got != c.want {
			t.Fatalf("%s: error %q, want %q", c.name, got, c.want)
		}
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("malformed requests relayed %d jobs", len(jobs))
	}
	if got := dfAudit(t, e.dir); len(got) != 0 {
		t.Fatalf("malformed requests were audited: %+v", got)
	}
	rec := e.post(t, "link", dfAllBodies(code)["link"])
	hdlWant(t, "link with the same code after the refusals", rec, http.StatusOK)
}

// A link carries exactly the plan id and mode, answers the link shape and
// is audited with a target of ids and counts; dotfiles.changed carries only
// the machine and the op; no TOTP code reaches a log.
func TestDotfilesLinkAppliesThePlanAndIsAudited(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	code := e.code(t)
	body := map[string]any{"planId": dfPlanA, "mode": "copy", "totpCode": code}
	rec := e.do(t, http.MethodPost, dfPath("kid", "link"), e.sess, "", body, nil)
	hdlWant(t, "link", rec, http.StatusOK)
	got := dfDecode[dotfilesLinkResponse](t, rec)
	if got.Machine != "kid" || got.Mode != "copy" || got.PlanID != dfPlanA || len(got.Entries) != 3 {
		t.Fatalf("link: %+v", got)
	}
	if got.Counts != (dotfilesLinkCounts{Changed: 2, OK: 1}) {
		t.Fatalf("link counts %+v", got.Counts)
	}
	jobs := e.child.received()
	if len(jobs) != 1 || jobs[0].Op != remote.OpDotfilesLink || !reflect.DeepEqual(jobs[0].Args, remote.JobArgs{PlanID: dfPlanA, Copy: true}) {
		t.Fatalf("link jobs: %+v", jobs)
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 1 {
		t.Fatalf("audit entries %+v, want 1", entries)
	}
	a := entries[0]
	wantTarget := "plan=" + dfPlanA + " mode=copy changed=2 backups=1 failed=0"
	if a.Op != remote.OpDotfilesLink || a.Result != "ok" || a.Who != "admin" || a.Machine != "kid" || a.Target != wantTarget || a.Error != "" {
		t.Fatalf("audit entry %+v, want target %q", a, wantTarget)
	}
	events := e.notifier.coreNamed("dotfiles.changed")
	if len(events) != 1 || !reflect.DeepEqual(events[0].fields, map[string]string{"machine": "kid", "op": remote.OpDotfilesLink}) {
		t.Fatalf("dotfiles.changed events %+v", events)
	}
	for name, s := range map[string]string{"web log": e.webLog.String(), "hub log": e.hubLog.String(), "audit": hdlAuditRaw(t, e.dir)} {
		if strings.Contains(s, code) || strings.Contains(s, "totpCode") {
			t.Fatalf("the TOTP code reached the %s", name)
		}
	}
}

// Group 11: the TOTP re-check of link. Missing 400, wrong 401 with the
// session kept, the same code twice in one step 401; every failed re-check
// is audited and none reaches the child.
func TestDotfilesLinkTOTPReCheck(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	body := func(code string) map[string]any {
		return map[string]any{"planId": dfPlanA, "totpCode": code}
	}
	rec := e.post(t, "link", body(""))
	hdlWant(t, "missing code", rec, http.StatusBadRequest)
	rec = e.post(t, "link", body(coreWrongTOTP(t, e.secret)))
	hdlWant(t, "wrong code", rec, http.StatusUnauthorized)
	if got := hdlErrorText(t, rec); got != revealFailureMessage {
		t.Fatalf("wrong code: error %q", got)
	}
	rec = e.do(t, http.MethodGet, "/api/v1/machines", e.sess, "", nil, nil)
	hdlWant(t, "the session after a wrong code", rec, http.StatusOK)
	code := e.code(t)
	rec = e.post(t, "link", body(code))
	hdlWant(t, "right code", rec, http.StatusOK)
	rec = e.post(t, "link", body(code))
	hdlWant(t, "the same code again", rec, http.StatusUnauthorized)
	if n := e.child.count(remote.OpDotfilesLink); n != 1 {
		t.Fatalf("the child ran %d links, want 1", n)
	}
	entries := dfAudit(t, e.dir)
	var results []string
	for _, a := range entries {
		results = append(results, a.Result+":"+a.Error)
		if !strings.HasPrefix(a.Target, "plan="+dfPlanA+" mode=link") || a.Op != remote.OpDotfilesLink {
			t.Fatalf("audit entry %+v", a)
		}
	}
	want := []string{"error:" + dotfilesTOTPFailed, "error:" + dotfilesTOTPFailed, "ok:", "error:" + dotfilesTOTPFailed}
	if !reflect.DeepEqual(results, want) {
		t.Fatalf("audit results %q, want %q", results, want)
	}
}

// Group 11: the TOTP limiter answers 429 on link, and nothing is relayed.
func TestDotfilesLinkTOTPLimiter(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	wrong := coreWrongTOTP(t, e.secret)
	for i := 1; i <= revealMaxFailures; i++ {
		rec := e.post(t, "link", map[string]any{"planId": dfPlanA, "totpCode": wrong})
		want := http.StatusUnauthorized
		if i == revealMaxFailures {
			want = http.StatusTooManyRequests
		}
		hdlWant(t, fmt.Sprintf("wrong code %d", i), rec, want)
		if got := hdlErrorText(t, rec); got != revealFailureMessage {
			t.Fatalf("attempt %d: error %q", i, got)
		}
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("failed TOTP attempts relayed %d jobs", len(jobs))
	}
	if n := len(dfAudit(t, e.dir)); n != revealMaxFailures {
		t.Fatalf("%d audit entries, want %d", n, revealMaxFailures)
	}
}

// Group 11: a dotfiles:write token runs status, plan, pull and unlink (dry
// and real) and never link; read and profiles:write tokens run nothing.
// Token writes are audited as the token.
func TestDotfilesTokens(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	tok := hdlNewToken(t, e.dir, "deploy", "dotfiles:write")
	for _, c := range []struct {
		op   string
		body any
	}{
		{"status", map[string]any{}},
		{"plan", map[string]any{"mode": "link"}},
		{"pull", map[string]any{}},
		{"unlink", map[string]any{"dryRun": true}},
		{"unlink", map[string]any{"dryRun": false}},
	} {
		rec := e.do(t, http.MethodPost, dfPath("kid", c.op), nil, tok, c.body, nil)
		hdlWant(t, "token "+c.op, rec, http.StatusOK)
	}
	rec := e.do(t, http.MethodPost, dfPath("kid", "link"), nil, tok, dfAllBodies(e.code(t))["link"], nil)
	hdlWant(t, "token link", rec, http.StatusForbidden)
	if got := hdlErrorText(t, rec); got != notForTokensMessage {
		t.Fatalf("token link: error %q", got)
	}
	var ops []string
	for _, j := range e.child.received() {
		ops = append(ops, j.Op)
	}
	wantOps := []string{remote.OpDotfilesStatus, remote.OpDotfilesPlan, remote.OpDotfilesPull, remote.OpDotfilesUnlink, remote.OpDotfilesUnlink}
	if !reflect.DeepEqual(ops, wantOps) {
		t.Fatalf("jobs %q, want %q", ops, wantOps)
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 2 || entries[0].Op != remote.OpDotfilesPull || entries[1].Op != remote.OpDotfilesUnlink {
		t.Fatalf("token audit entries %+v, want one pull and one real unlink", entries)
	}
	for _, a := range entries {
		if a.Who != "token:deploy" || a.Result != "ok" {
			t.Fatalf("token audit entry %+v", a)
		}
	}

	reader := hdlNewToken(t, e.dir, "reader", "read")
	writer := hdlNewToken(t, e.dir, "writer", "profiles:write", "hosts:write")
	for _, other := range []string{reader, writer} {
		for op, body := range dfAllBodies(e.code(t)) {
			rec := e.do(t, http.MethodPost, dfPath("kid", op), nil, other, body, nil)
			hdlWant(t, "token without dotfiles:write on "+op, rec, http.StatusForbidden)
		}
	}
	if n := len(e.child.received()); n != len(wantOps) {
		t.Fatalf("tokens without the scope relayed %d more jobs", n-len(wantOps))
	}
}

// Group 11: no session 401, no or a wrong CSRF token 403, an expired session
// 401, on each of the five routes; nothing is relayed.
func TestDotfilesSessionAndCSRF(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	expired := e.newSession(t)
	e.sessMgr.Destroy(expired.ID)
	for op, body := range dfAllBodies(e.code(t)) {
		path := dfPath("kid", op)
		raw := dfBody(t, body)
		rec := e.serve(coreFrom(coreRequest(http.MethodPost, path, raw, nil), "127.0.0.1"))
		hdlWant(t, op+" without a session", rec, http.StatusUnauthorized)

		r := coreFrom(coreRequest(http.MethodPost, path, raw, nil), "127.0.0.1")
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
		hdlWant(t, op+" without the CSRF header", e.serve(r), http.StatusForbidden)

		r = dfRequest(t, http.MethodPost, path, e.sess, "", body, nil)
		r.Header.Set("X-CSRF-Token", "wrong-token")
		hdlWant(t, op+" with a wrong CSRF token", e.serve(r), http.StatusForbidden)

		rec = e.do(t, http.MethodPost, path, expired, "", body, nil)
		hdlWant(t, op+" with an expired session", rec, http.StatusUnauthorized)
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("refused requests relayed %d jobs", len(jobs))
	}
}

// Group 11: unknown and revoked machines 404, an offline one 409, a body
// over 1 MiB 413; a refused real pull is still audited.
func TestDotfilesMachineErrors(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	rec := e.do(t, http.MethodPost, dfPath("ghost", "status"), e.sess, "", map[string]any{}, nil)
	dfWantError(t, "unknown machine", rec, http.StatusNotFound, "not_found", remote.DotfilesErrorText("not_found"))

	e.enroll(t, "gone", remote.RoleReadWrite, true)
	if err := e.state.Revoke("gone"); err != nil {
		t.Fatal(err)
	}
	rec = e.do(t, http.MethodPost, dfPath("gone", "pull"), e.sess, "", map[string]any{}, nil)
	dfWantError(t, "revoked machine", rec, http.StatusNotFound, "not_found", remote.DotfilesErrorText("not_found"))

	e.enroll(t, "sleepy", remote.RoleReadWrite, true)
	rec = e.do(t, http.MethodPost, dfPath("sleepy", "plan"), e.sess, "", map[string]any{}, nil)
	dfWantError(t, "offline machine", rec, http.StatusConflict, "offline", remote.DotfilesErrorText("offline"))

	big := `{"pad":"` + strings.Repeat("x", maxAPIBodyBytes) + `"}`
	for _, op := range dfOps {
		rec := e.do(t, http.MethodPost, dfPath("kid", op), e.sess, "", big, nil)
		hdlWant(t, op+" over 1 MiB", rec, http.StatusRequestEntityTooLarge)
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("refused requests relayed %d jobs", len(jobs))
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 1 || entries[0].Machine != "gone" || entries[0].Result != "error" || entries[0].Error != remote.DotfilesErrorText("not_found") {
		t.Fatalf("audit entries %+v, want the refused pull", entries)
	}
}

// A read-only machine runs status only: the hub refuses plan, pull, link
// and unlink with 403 read_only before anything is relayed.
func TestDotfilesReadOnlyMachine(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadOnly, true)
	hdlWant(t, "status", e.post(t, "status", map[string]any{}), http.StatusOK)
	text := remote.DotfilesErrorText(remote.CodeReadOnly)
	for op, body := range dfAllBodies(e.code(t)) {
		if op == "status" {
			continue
		}
		rec := e.post(t, op, body)
		dfWantError(t, op+" on a read-only machine", rec, http.StatusForbidden, remote.CodeReadOnly, text)
	}
	if jobs := e.child.received(); len(jobs) != 1 || jobs[0].Op != remote.OpDotfilesStatus {
		t.Fatalf("jobs %+v, want the status only", jobs)
	}
	var ops []string
	for _, a := range dfAudit(t, e.dir) {
		ops = append(ops, a.Op)
		if a.Result != "error" || a.Error != text {
			t.Fatalf("audit entry %+v", a)
		}
	}
	sort.Strings(ops)
	if want := []string{remote.OpDotfilesLink, remote.OpDotfilesPull}; !reflect.DeepEqual(ops, want) {
		t.Fatalf("audited %q, want %q (the unlink was a dry run)", ops, want)
	}
}

// Group 2 (E5): without the hub's mirror every route answers 403
// not_granted and the child gets no job; a child that answers not_granted
// (it never allowed it, whatever the hub's record says) is refused too and
// the hub drops its mirror.
func TestDotfilesNotGranted(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, false)
	text := remote.DotfilesErrorText(remote.CodeNotGranted)
	for op, body := range dfAllBodies(e.code(t)) {
		rec := e.post(t, op, body)
		dfWantError(t, op+" without the grant", rec, http.StatusForbidden, remote.CodeNotGranted, text)
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("the hub relayed %d jobs without the grant", len(jobs))
	}
	if n := len(dfAudit(t, e.dir)); n != 2 {
		t.Fatalf("%d audit entries, want the pull and the link (the unlink was a dry run)", n)
	}

	rec, err := e.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	e.allow(t, rec)
	e.child.setAnswer(func(remote.Job) remote.Result {
		return remote.Result{Code: remote.CodeNotGranted, Error: dfChildText}
	})
	dfWantError(t, "child refusal", e.post(t, "status", map[string]any{}), http.StatusForbidden, remote.CodeNotGranted, text)
	if rec, err := e.state.Agent("kid"); err != nil || remote.HasCap(rec.Caps, remote.CapDotfiles) {
		t.Fatalf("the hub kept its mirror after not_granted: %+v %v", rec.Caps, err)
	}
	dfWantError(t, "after the mirror drop", e.post(t, "status", map[string]any{}), http.StatusForbidden, remote.CodeNotGranted, text)
	if n := len(e.child.received()); n != 1 {
		t.Fatalf("the child got %d jobs, want 1", n)
	}
}

// Sections 9 and 10: every code a child answers maps to its status and the
// hub's fixed text; the child's own text reaches no response, audit line,
// log or webhook; an answer that fails the hub's checks is 502
// invalid_answer and its content goes nowhere either.
func TestDotfilesChildCodesAreAnsweredWithTheHubsText(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	refuse := func(code string) func(remote.Job) remote.Result {
		return func(remote.Job) remote.Result { return remote.Result{Code: code, Error: dfChildText} }
	}
	cases := []struct {
		name   string
		answer func(remote.Job) remote.Result
		status int
		code   string
		text   string
	}{}
	for code, status := range map[string]int{
		remote.CodeReadOnly: 403, remote.CodePrivileged: 409, remote.CodeNoRepository: 409,
		remote.CodeRepoRefused: 409, remote.CodeManifestInvalid: 409, remote.CodePlanTooLarge: 409,
		remote.CodeLocked: 409, remote.CodeRepoDirty: 409, remote.CodeNotGit: 409, remote.CodeNoUpstream: 409,
		remote.CodeGitMissing: 409, remote.CodeRemoteRefused: 409, remote.CodeHooksDirNotEmpty: 409,
		remote.CodeUnknownOperation: 409, remote.CodeGitFailed: 502, remote.CodeGitTimeout: 502, remote.CodeStopped: 504,
	} {
		cases = append(cases, struct {
			name   string
			answer func(remote.Job) remote.Result
			status int
			code   string
			text   string
		}{code, refuse(code), status, code, remote.DotfilesErrorText(code)})
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].name < cases[j].name })
	cases = append(cases,
		struct {
			name   string
			answer func(remote.Job) remote.Result
			status int
			code   string
			text   string
		}{"older child", func(j remote.Job) remote.Result {
			return remote.Result{Error: fmt.Sprintf("unknown operation %q", j.Op)}
		}, 409, remote.CodeUnknownOperation, remote.DotfilesErrorText(remote.CodeUnknownOperation)},
		struct {
			name   string
			answer func(remote.Job) remote.Result
			status int
			code   string
			text   string
		}{"no code", refuse(""), 502, dotfilesCodeFailed, remote.DotfilesErrorText("")},
		struct {
			name   string
			answer func(remote.Job) remote.Result
			status int
			code   string
			text   string
		}{"absolute path", func(remote.Job) remote.Result {
			r := dfAnswer(remote.Job{Op: remote.OpDotfilesPull})
			r.Dotfiles.Repo.Upstream = "/etc/passwd@host:x"
			return r
		}, 502, remote.CodeInvalidAnswer, remote.DotfilesErrorText(remote.CodeInvalidAnswer)},
		struct {
			name   string
			answer func(remote.Job) remote.Result
			status int
			code   string
			text   string
		}{"not granted", refuse(remote.CodeNotGranted), 403, remote.CodeNotGranted, remote.DotfilesErrorText(remote.CodeNotGranted)},
	)
	for _, c := range cases {
		e.child.setAnswer(c.answer)
		rec := e.post(t, "pull", map[string]any{})
		dfWantError(t, c.name, rec, c.status, c.code, c.text)
		if strings.Contains(rec.Body.String(), "CHILD-SECRET") || strings.Contains(rec.Body.String(), "/etc/passwd") {
			t.Fatalf("%s: the child's text reached the response: %s", c.name, rec.Body.String())
		}
		a := dfAudit(t, e.dir)
		if last := a[len(a)-1]; last.Op != remote.OpDotfilesPull || last.Result != "error" || last.Error != c.text || last.Target != "" {
			t.Fatalf("%s: audit entry %+v", c.name, last)
		}
		failed := e.notifier.coreNamed("operation.failed")
		if last := failed[len(failed)-1]; last.fields["error"] != c.text || last.fields["op"] != remote.OpDotfilesPull {
			t.Fatalf("%s: operation.failed %+v", c.name, last.fields)
		}
	}
	if n := len(dfAudit(t, e.dir)); n != len(cases) {
		t.Fatalf("%d audit entries for %d refused pulls", n, len(cases))
	}
	var payloads strings.Builder
	for _, ev := range e.events() {
		fmt.Fprintf(&payloads, "%v\n", ev.fields)
	}
	for name, s := range map[string]string{"audit log": hdlAuditRaw(t, e.dir), "web log": e.webLog.String(), "hub log": e.hubLog.String(), "webhooks": payloads.String()} {
		if strings.Contains(s, "CHILD-SECRET") || strings.Contains(s, "/etc/passwd") {
			t.Fatalf("the child's text reached the %s", name)
		}
	}
	if len(e.notifier.coreNamed("dotfiles.changed")) != 0 {
		t.Fatal("a refused pull emitted dotfiles.changed")
	}
}

// Section 4: a link whose plan changed answers 409 with the new plan in the
// plan shape; the 409 is not kept by the idempotency cache, is audited with
// the requested plan id, and changes nothing.
func TestDotfilesPlanChanged(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	e.child.setAnswer(func(j remote.Job) remote.Result {
		return remote.Result{Code: remote.CodePlanChanged, Error: dfChildText, Dotfiles: &remote.DotfilesResult{
			Registered: true, Mode: remote.DotfilesModeLink, PlanID: dfPlanB, Entries: dfPlanEntries(),
		}}
	})
	sess := e.newSession(t)
	body := map[string]any{"planId": dfPlanA, "mode": "link", "totpCode": e.code(t)}
	key := map[string]string{idempotencyKeyHeader: "link-1"}
	rec := e.do(t, http.MethodPost, dfPath("kid", "link"), sess, "", body, key)
	got := dfWantError(t, "stale plan", rec, http.StatusConflict, remote.CodePlanChanged, "the plan changed; review the new plan")
	if got.Plan == nil || got.Plan.PlanID != dfPlanB || got.Plan.Machine != "kid" || got.Plan.Mode != "link" || len(got.Plan.Entries) != 4 {
		t.Fatalf("plan_changed body %s", rec.Body.String())
	}
	if got.Plan.Counts != (dotfilesPlanCounts{Change: 2, OK: 1, Refused: 1}) {
		t.Fatalf("new plan counts %+v", got.Plan.Counts)
	}
	if strings.Contains(rec.Body.String(), "CHILD-SECRET") {
		t.Fatal("the child's text reached the plan_changed body")
	}
	if _, done := coreCacheCounts(e.stack.idem); done != 0 {
		t.Fatalf("the idempotency cache kept %d responses after a 409", done)
	}
	again := e.do(t, http.MethodPost, dfPath("kid", "link"), sess, "", body, key)
	if again.Header().Get(idempotencyReplayedHeader) != "" || again.Code == http.StatusConflict {
		t.Fatalf("the 409 was replayed: %d %s", again.Code, again.Body.String())
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 2 || entries[0].Error != "the plan changed; review the new plan" || entries[0].Target != "plan="+dfPlanA+" mode=link" || entries[1].Error != dotfilesTOTPFailed {
		t.Fatalf("audit entries %+v", entries)
	}
	if len(e.notifier.coreNamed("dotfiles.changed")) != 0 {
		t.Fatal("a refused link emitted dotfiles.changed")
	}
}

// A link the deadline stopped answers 504 stopped with what it did; it is
// audited as an error with its counts, and the hub reports the change.
func TestDotfilesStoppedLink(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	e.child.setAnswer(func(j remote.Job) remote.Result {
		return remote.Result{Code: remote.CodeStopped, Error: dfChildText, Dotfiles: &remote.DotfilesResult{
			Registered: true, Mode: remote.DotfilesModeLink, PlanID: j.Args.PlanID,
			Entries: []remote.DotfilesEntry{{Src: "git/.gitconfig", Dest: "~/.gitconfig", Target: "~/.gitconfig", Op: "linked"}},
		}}
	})
	rec := e.link(t, dfPlanA, "link", nil)
	got := dfWantError(t, "stopped link", rec, http.StatusGatewayTimeout, remote.CodeStopped, remote.DotfilesErrorText(remote.CodeStopped))
	var partial dotfilesLinkResponse
	if err := json.Unmarshal(got.Result, &partial); err != nil || partial.PlanID != dfPlanA || partial.Counts != (dotfilesLinkCounts{Changed: 1}) {
		t.Fatalf("stopped result %s: %v", got.Result, err)
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 1 || entries[0].Result != "error" || entries[0].Target != "plan="+dfPlanA+" mode=link changed=1 backups=0 failed=0" {
		t.Fatalf("audit entries %+v", entries)
	}
	if len(e.notifier.coreNamed("dotfiles.changed")) != 1 || len(e.notifier.coreNamed("operation.failed")) != 1 {
		t.Fatalf("events %+v", e.events())
	}
}

// A pull that ran but whose state after it could not be read answers 504
// stopped without a result (its outcome is not known, so no "changed": false
// is shown); it is audited as an error and the hub reports a possible change.
func TestDotfilesStoppedPullWithStateUnread(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	e.child.setAnswer(func(j remote.Job) remote.Result {
		return remote.Result{Code: remote.CodeStopped, Error: dfChildText, Dotfiles: &remote.DotfilesResult{Registered: true}}
	})
	rec := e.post(t, "pull", map[string]any{})
	got := dfWantError(t, "stopped pull", rec, http.StatusGatewayTimeout, remote.CodeStopped, remote.DotfilesErrorText(remote.CodeStopped))
	if len(got.Result) != 0 {
		t.Fatalf("a pull of unknown outcome carries a result: %s", got.Result)
	}
	entries := dfAudit(t, e.dir)
	if len(entries) != 1 || entries[0].Op != auditOpDotfilesPull || entries[0].Result != "error" || entries[0].Target != "" {
		t.Fatalf("audit entries %+v", entries)
	}
	if len(e.notifier.coreNamed("dotfiles.changed")) != 1 || len(e.notifier.coreNamed("operation.failed")) != 1 {
		t.Fatalf("events %+v", e.events())
	}
}

// Group 11: an Idempotency-Key replay of link answers the stored 200 without
// a second relay (and without a second audit entry); a replayed status
// answers the stored body.
func TestDotfilesIdempotentReplays(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	sess := e.newSession(t)
	body := map[string]any{"planId": dfPlanA, "totpCode": e.code(t)}
	key := map[string]string{idempotencyKeyHeader: "link-1"}
	first := e.do(t, http.MethodPost, dfPath("kid", "link"), sess, "", body, key)
	hdlWant(t, "link", first, http.StatusOK)
	second := e.do(t, http.MethodPost, dfPath("kid", "link"), sess, "", body, key)
	if second.Code != http.StatusOK || second.Header().Get(idempotencyReplayedHeader) != "true" || second.Body.String() != first.Body.String() {
		t.Fatalf("link replay: %d replayed=%q", second.Code, second.Header().Get(idempotencyReplayedHeader))
	}
	statusKey := map[string]string{idempotencyKeyHeader: "status-1"}
	s1 := e.do(t, http.MethodPost, dfPath("kid", "status"), sess, "", map[string]any{}, statusKey)
	hdlWant(t, "status", s1, http.StatusOK)
	s2 := e.do(t, http.MethodPost, dfPath("kid", "status"), sess, "", map[string]any{}, statusKey)
	if s2.Header().Get(idempotencyReplayedHeader) != "true" || s2.Body.String() != s1.Body.String() {
		t.Fatalf("status replay: %d replayed=%q", s2.Code, s2.Header().Get(idempotencyReplayedHeader))
	}
	if e.child.count(remote.OpDotfilesLink) != 1 || e.child.count(remote.OpDotfilesStatus) != 1 {
		t.Fatalf("jobs %+v, want one link and one status", e.child.received())
	}
	if n := len(dfAudit(t, e.dir)); n != 1 {
		t.Fatalf("%d audit entries, want the one link", n)
	}
}

// Group 7 (decision 18): while a dotfiles job is in hand, every other relay
// to the machine is refused at once with 409 busy: the dotfiles routes, a
// profile write, reveal; a fan-out lists the machine as failed with code
// busy (not skipped). Nothing else reaches the child.
func TestDotfilesBusyMachineRefusesEveryRelay(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	if err := e.state.SaveInventory("kid", remote.InventoryResult{Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"A"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SetTags("kid", []string{"fleet"}); err != nil {
		t.Fatal(err)
	}
	release := e.child.hold()
	defer release()
	firstReq := dfRequest(t, http.MethodPost, dfPath("kid", "status"), e.sess, "", map[string]any{}, nil)
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- e.serve(firstReq) }()
	select {
	case <-e.child.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the child never got the first job")
	}
	busy := remote.DotfilesErrorText(codeBusy)
	for op, body := range dfAllBodies(e.code(t)) {
		sess := e.sess
		if op == "link" {
			sess = e.newSession(t)
		}
		rec := e.do(t, http.MethodPost, dfPath("kid", op), sess, "", body, nil)
		dfWantError(t, op+" while busy", rec, http.StatusConflict, codeBusy, busy)
	}
	rec := e.do(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", e.sess, "", setVarRequest{Variable: "A", Value: "1"}, nil)
	hdlWant(t, "profile write while busy", rec, http.StatusConflict)
	if got := hdlErrorText(t, rec); got != busy {
		t.Fatalf("profile write while busy: error %q", got)
	}
	rec = e.do(t, http.MethodPost, "/api/v1/profiles/dev/reveal", e.newSession(t), "", revealRequest{Machine: "kid", Variable: "A", TOTPCode: e.code(t)}, nil)
	hdlWant(t, "reveal while busy", rec, http.StatusConflict)
	rec = e.do(t, http.MethodPost, "/api/v1/fanout/use", e.sess, "", fanoutRequest{Tags: []string{"fleet"}, Profile: "dev", Variable: "A", Value: "1"}, nil)
	hdlWant(t, "fan-out while busy", rec, http.StatusOK)
	fan := dfDecode[fanoutResponse](t, rec)
	if len(fan.Results) != 1 || fan.Results[0] != (fanoutResult{Machine: "kid", Code: codeBusy, Error: busy}) {
		t.Fatalf("fan-out results %+v", fan.Results)
	}
	release()
	select {
	case rec := <-first:
		hdlWant(t, "the first status", rec, http.StatusOK)
	case <-time.After(10 * time.Second):
		t.Fatal("the first status never answered")
	}
	if jobs := e.child.received(); len(jobs) != 1 {
		t.Fatalf("the child got %d jobs, want the first status only", len(jobs))
	}
	audit := map[string]string{}
	for _, a := range hdlAuditEntries(t, e.dir) {
		audit[a.Op] = a.Result + ":" + a.Error
	}
	want := map[string]string{
		remote.OpDotfilesPull: "error:" + busy, remote.OpDotfilesLink: "error:" + busy,
		"profiles.set": "error:busy", "profiles.reveal": "error:busy", "fanout.set": "error:busy",
	}
	for op, w := range want {
		if audit[op] != w {
			t.Fatalf("audit %s: %q, want %q (all: %v)", op, audit[op], w, audit)
		}
	}
}

// Group 12: a pull is audited with from and to, a real unlink with its
// counts, a dry run not at all; dotfiles.changed fires only when something
// changed and carries only machine and op; a link with a failed entry is
// 200 and audited as an error; every target is a short summary of ids and
// counts.
func TestDotfilesPullAndUnlinkAuditAndEvents(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	rec := e.post(t, "pull", map[string]any{})
	hdlWant(t, "pull", rec, http.StatusOK)
	pulled := dfDecode[dotfilesPullResponse](t, rec)
	if !pulled.Changed || pulled.Pulled != (dotfilesPulled{From: dfHeadOld, To: dfHeadNew}) || pulled.Repo == nil || pulled.Repo.Head != dfHeadNew {
		t.Fatalf("pull: %+v", pulled)
	}
	e.child.setAnswer(func(j remote.Job) remote.Result {
		r := dfAnswer(j)
		if j.Op == remote.OpDotfilesPull {
			r.Dotfiles.Pulled.From = dfHeadNew
		}
		if j.Op == remote.OpDotfilesLink {
			r.Dotfiles.Entries[0] = remote.DotfilesEntry{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", Op: "failed", Reason: "symlink_not_permitted", Failed: true}
		}
		if j.Op == remote.OpDotfilesUnlink && !j.Args.DryRun {
			r.Dotfiles.Entries[2].Failed = true
		}
		return r
	})
	rec = e.post(t, "pull", map[string]any{})
	hdlWant(t, "pull with nothing new", rec, http.StatusOK)
	if dfDecode[dotfilesPullResponse](t, rec).Changed {
		t.Fatal("a pull that moved nothing says changed")
	}
	rec = e.post(t, "unlink", map[string]any{"dryRun": true})
	hdlWant(t, "unlink dry run", rec, http.StatusOK)
	dry := dfDecode[dotfilesUnlinkResponse](t, rec)
	if !dry.DryRun || dry.Recorded != 3 || dry.Counts != (dotfilesUnlinkCounts{Unlinked: 2, Restored: 1, Kept: 1}) {
		t.Fatalf("dry-run unlink: %+v", dry)
	}
	if dry.Entries[1].NewerBackups != 1 || dry.Entries[2].Reason != "copy_kept" || dry.Entries[0].Dest != "" {
		t.Fatalf("dry-run unlink entries %+v", dry.Entries)
	}
	rec = e.post(t, "unlink", map[string]any{"dryRun": false})
	hdlWant(t, "unlink", rec, http.StatusOK)
	if real := dfDecode[dotfilesUnlinkResponse](t, rec); real.DryRun || real.Counts != (dotfilesUnlinkCounts{Unlinked: 2, Restored: 1, Kept: 1, Failed: 1}) {
		t.Fatalf("unlink: %+v", real)
	}
	rec = e.link(t, dfPlanA, "", nil)
	hdlWant(t, "link with a failed entry", rec, http.StatusOK)
	if got := dfDecode[dotfilesLinkResponse](t, rec); got.Counts != (dotfilesLinkCounts{Changed: 2, Failed: 1}) {
		t.Fatalf("link counts %+v", got.Counts)
	}

	var got []string
	summary := regexp.MustCompile(`^[a-z]+=[0-9a-z-]+( [a-z]+=[0-9a-z-]+)*$`)
	for _, a := range dfAudit(t, e.dir) {
		got = append(got, fmt.Sprintf("%s %s %s %s", a.Op, a.Result, a.Error, a.Target))
		if len(a.Target) > hdlAuditTextMax || !summary.MatchString(a.Target) {
			t.Fatalf("audit target %q is not a summary of ids and counts", a.Target)
		}
	}
	want := []string{
		"dotfiles.pull ok  from=" + dfHeadOld + " to=" + dfHeadNew,
		"dotfiles.pull ok  from=" + dfHeadNew + " to=" + dfHeadNew,
		"dotfiles.unlink error 1 entry failed unlinked=2 restored=1 kept=1 gone=0 failed=1",
		"dotfiles.link error 1 entry failed plan=" + dfPlanA + " mode=link changed=2 backups=1 failed=1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("audit:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var ops []string
	for _, ev := range e.notifier.coreNamed("dotfiles.changed") {
		ops = append(ops, ev.fields["op"])
		keys := make([]string, 0, len(ev.fields))
		for k := range ev.fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, []string{"machine", "op"}) || ev.fields["machine"] != "kid" {
			t.Fatalf("dotfiles.changed fields %v", ev.fields)
		}
	}
	if wantOps := []string{remote.OpDotfilesPull, remote.OpDotfilesUnlink, remote.OpDotfilesLink}; !reflect.DeepEqual(ops, wantOps) {
		t.Fatalf("dotfiles.changed for %q, want %q", ops, wantOps)
	}
}

// Section 9: the relay errors of the dotfiles routes, and the busy and grant
// mappings every other route shares, answer fixed texts and never an
// unexpected error's text.
func TestDotfilesRelayErrorMapping(t *testing.T) {
	logs := &coreLogBuffer{}
	h := &apiHandlers{log: log.New(logs, "", 0)}
	job := remote.Job{Op: remote.OpDotfilesPull}
	wrap := func(err error) error { return fmt.Errorf("relay to %q: %w", "kid", err) }

	out := h.hdlRelayErr("kid", job, wrap(remote.ErrDotfilesBusy))
	if out.Status != http.StatusConflict || out.Code != codeBusy || out.Offline || out.Message != remote.DotfilesErrorText(codeBusy) || out.Audit != "busy" {
		t.Fatalf("busy with a dotfiles job: %+v", out)
	}
	// A full queue is busy too, with a text that names no dotfiles change.
	out = h.hdlRelayErr("kid", job, wrap(remote.ErrAgentBusy))
	if out.Status != http.StatusConflict || out.Code != codeBusy || out.Offline || out.Message != hdlBusyText || out.Audit != "busy" {
		t.Fatalf("busy with a full queue: %+v", out)
	}
	if f := h.dotfilesRelayFailure("kid", job, wrap(remote.ErrAgentBusy)); f.status != http.StatusConflict || f.code != codeBusy || f.msg != hdlBusyText {
		t.Fatalf("a dotfiles route on a full queue: %+v", f)
	}
	out = h.hdlRelayErr("kid", job, wrap(remote.ErrAgentNoDotfiles))
	if out.Status != http.StatusForbidden || out.Code != remote.CodeNotGranted || out.Message != remote.DotfilesErrorText(remote.CodeNotGranted) || out.Audit != "dotfiles control was not granted" {
		t.Fatalf("no dotfiles grant: %+v", out)
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{remote.ErrNotDelivered, http.StatusGatewayTimeout, dotfilesCodeNotDelivered},
		{remote.ErrRelayTimeout, http.StatusGatewayTimeout, "timeout"},
		{remote.ErrAgentOffline, http.StatusConflict, "offline"},
		{remote.ErrAgentNotFound, http.StatusNotFound, "not_found"},
		{remote.ErrAgentReadOnly, http.StatusForbidden, remote.CodeReadOnly},
		{remote.ErrDotfilesBusy, http.StatusConflict, codeBusy},
		{remote.ErrAgentNoDotfiles, http.StatusForbidden, remote.CodeNotGranted},
	} {
		f := h.dotfilesRelayFailure("kid", job, wrap(c.err))
		if f.status != c.status || f.code != c.code || f.msg != remote.DotfilesErrorText(c.code) {
			t.Fatalf("%v: %+v, want %d %s", c.err, f, c.status, c.code)
		}
	}
	if f := h.dotfilesRelayFailure("kid", job, wrap(remote.ErrNotDelivered)); !strings.Contains(f.msg, "nothing was changed") {
		t.Fatalf("not delivered: %q", f.msg)
	}
	if f := h.dotfilesRelayFailure("kid", job, wrap(remote.ErrRelayTimeout)); !strings.Contains(f.msg, "may still have happened") {
		t.Fatalf("timeout: %q", f.msg)
	}
	f := h.dotfilesRelayFailure("kid", job, errors.New("boom at /secret/path"))
	if f.status != http.StatusInternalServerError || f.msg != "internal error" || strings.Contains(f.msg, "boom") {
		t.Fatalf("unexpected error: %+v", f)
	}
	if got := relayAuditMessage(wrap(remote.ErrNotDelivered)); got != "the machine did not take the job in time" {
		t.Fatalf("audit text of not delivered: %q", got)
	}
	o := hdlChildRefusal(remote.Result{Code: remote.CodeReadOnly, Error: dfChildText})
	if o.Status != http.StatusForbidden || o.Code != remote.CodeReadOnly || strings.Contains(o.Message+o.Audit, "CHILD-SECRET") {
		t.Fatalf("child read-only refusal: %+v", o)
	}
	if f := dotfilesChildFailure("permission_denied"); f.status != http.StatusBadGateway || f.code != dotfilesCodeFailed {
		t.Fatalf("a code outside the dotfiles table: %+v", f)
	}
}

// Group 5: the panel removes the dotfiles grant behind a TOTP re-check; the
// hub then refuses at once and relays nothing; the refusal text of an
// unremovable grant names hosts, inventory and dotfiles.
func TestDotfilesGrantRemoval(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	hdlWant(t, "status", e.post(t, "status", map[string]any{}), http.StatusOK)
	rec := e.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/dotfiles", e.newSession(t), "", map[string]any{"totpCode": e.code(t)}, nil)
	hdlWant(t, "remove the dotfiles grant", rec, http.StatusOK)
	if a, err := e.state.Agent("kid"); err != nil || remote.HasCap(a.Caps, remote.CapDotfiles) {
		t.Fatalf("caps after removal: %v %v", a.Caps, err)
	}
	dfWantError(t, "status after removal", e.post(t, "status", map[string]any{}), http.StatusForbidden, remote.CodeNotGranted, remote.DotfilesErrorText(remote.CodeNotGranted))
	if n := len(e.child.received()); n != 1 {
		t.Fatalf("the child got %d jobs, want 1", n)
	}
	last := hdlLastEntry(t, e.dir)
	if last.Op != "grants.remove" || last.Target != remote.CapDotfiles || last.Result != "ok" {
		t.Fatalf("audit entry %+v", last)
	}
	rec = e.do(t, http.MethodDelete, "/api/v1/machines/kid/grants/printers", e.sess, "", map[string]any{"totpCode": e.code(t)}, nil)
	hdlWant(t, "remove an unknown grant", rec, http.StatusBadRequest)
	if got := hdlErrorText(t, rec); got != "this grant cannot be removed from the panel (only hosts, inventory, dotfiles, packages and config)" {
		t.Fatalf("refusal text %q", got)
	}
}

// Group 11 (decision 19): the loopback admin relay takes no dotfiles op, so
// link has no way around the panel's TOTP re-check.
func TestDotfilesAdminRelayRefusesDotfiles(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	relay := e.hub.AdminHandler("admin-token")
	for _, op := range []string{remote.OpDotfilesStatus, remote.OpDotfilesLink} {
		job := remote.Job{Op: op}
		if op == remote.OpDotfilesLink {
			job.Args.PlanID = dfPlanA
		}
		r := httptest.NewRequest(http.MethodPost, "/admin/v1/relay", bytes.NewReader(coreJSON(t, map[string]any{"agent": "kid", "job": job})))
		r.Header.Set("Authorization", "Bearer admin-token")
		r.RemoteAddr = "127.0.0.1:9000"
		rec := httptest.NewRecorder()
		relay.ServeHTTP(rec, r)
		hdlWant(t, "admin relay of "+op, rec, http.StatusBadRequest)
	}
	if n := len(e.child.received()); n != 0 {
		t.Fatalf("the admin relay sent %d dotfiles jobs", n)
	}
	if strings.Contains(e.hubLog.String(), "admin-token") {
		t.Fatal("the admin token reached the hub log")
	}
}
