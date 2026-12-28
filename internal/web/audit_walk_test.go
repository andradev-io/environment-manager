package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// C10-03: every state-changing /api/v1 route, walked through the session
// path. A successful call writes exactly one audit line, with the route's op,
// result "ok" and the admin as its caller. A refused call writes at most
// one: none when it is refused before anything was attempted (invalid input,
// a missing or wrong TOTP code, a dry run that changes nothing), one with
// result "error" when the attempt itself failed (unknown machine, offline
// machine, missing object, a child refusal, a state file the route reads
// that cannot be read: 500 with the error "internal error"); each call below
// names which. Two routes differ by design: a dotfiles link and a
// config-server source attach audit every failed TOTP re-check too (a
// missing or wrong code: one "error" line).
//
// Never audited by design, and walked here so a change that starts auditing
// them (or stops refusing them before a handler runs) fails:
//   - the routes in walkNotAudited (login, logout, dotfiles status and
//     plan, packages options), with the reason;
//   - every GET read (reads change nothing);
//   - the bearer-limited paths: a token on a never-for-tokens route, or
//     without the route's scope, and a failed bearer authentication are
//     refused by withAuth before any handler runs, like a request with no
//     credentials or without the CSRF header. Every route is walked with
//     these refusals as well.

// walkNotAudited lists the state-changing routes that never write an audit
// line, and why.
var walkNotAudited = map[string]string{
	"POST /api/v1/login":                              "signing in changes no managed state; failed attempts go to the login limiter and the admin.login_failed webhook event",
	"POST /api/v1/logout":                             "signing out ends the caller's own session and changes nothing else",
	"POST /api/v1/machines/{machine}/dotfiles/status": "a dotfiles status only reads the machine's repository and links and changes nothing (decision 26: no audit line)",
	"POST /api/v1/machines/{machine}/dotfiles/plan":   "a dotfiles plan is a dry run of a link that writes nothing (decision 26: no audit line); the link that applies it is audited",
	// Phase F (design note section 6, Audit): options reads the machine's
	// package file groups and catalog names and is never audited; create,
	// send and cancel are walked (packages.request, packages.send,
	// packages.cancel).
	"POST /api/v1/machines/{machine}/packages/options": "reading a machine's package options changes nothing; never audited (phase F section 6)",
}

// walkEnv is a parent with three enrolled machines, all read-write and
// granted hosts and inventory: "kid" executes every relayed job against its
// own profile store and hosts file, and answers every dotfiles and packages
// job with a valid scripted answer (dfAnswer, pkgAnswer: no repository, home
// folder or package manager is touched), with the hub's mirrors of its
// dotfiles and packages allowances set; "kid2" answers the same way and has
// the packages mirror alone (a held draft is sent to it, while kid has an
// open request); "sleepy" never polls, so it stays offline, and has no
// dotfiles or packages allowance. The hub's notifier is a dispatcher
// stand-in that can resend (hdlFakeResender), so a resend can succeed.
type walkEnv struct {
	stack   *webStack
	state   *remote.HubState
	sessMgr *admin.SessionManager
	parent  string
	store   *profile.Store
	secret  string
	clock   *totpTestClock // moved one step ahead by every walkCode
	drafts  walkDrafts     // held package drafts made by seed
}

// walkDrafts are the held package drafts seed makes with a packages:request
// token: one on kid2 to send, one on kid to cancel.
type walkDrafts struct {
	send, cancel string
}

func newWalkEnv(t *testing.T) *walkEnv {
	t.Helper()
	state := remote.NewHubState(t.TempDir())
	hub, err := remote.NewHub(remote.HubConfig{
		State:        state,
		Logger:       log.New(io.Discard, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
		Notifier:     &hdlFakeResender{},
	})
	if err != nil {
		t.Fatal(err)
	}
	hub.SetInviteTarget("hub.example:7777", strings.Repeat("ab", 32))
	caps := []string{remote.CapHosts, remote.CapInventory}
	enroll := func(name string) string {
		t.Helper()
		inv, _, err := state.CreateInvite(name, remote.RoleReadWrite, time.Hour, caps...)
		if err != nil {
			t.Fatal(err)
		}
		_, cred, err := state.Enroll(inv, "")
		if err != nil {
			t.Fatal(err)
		}
		return cred
	}
	cred := enroll("kid")
	cred2 := enroll("kid2")
	enroll("sleepy")
	kid, err := state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.SetLocalCap(kid, remote.CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
	if kid, err = state.Agent("kid"); err != nil {
		t.Fatal(err)
	}
	if err := state.SetLocalCap(kid, remote.CapConfig, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kid", "kid2"} {
		rec, err := state.Agent(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := state.SetLocalCap(rec, remote.CapPackages, true); err != nil {
			t.Fatal(err)
		}
	}
	childDir := t.TempDir()
	store := &profile.Store{Dir: childDir}
	hostsPath := filepath.Join(childDir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startAgent(t, func(ctx context.Context) {
		pkgRunChild(ctx, hub.PublicHandler(), cred, remote.Target{
			Store: store, Role: remote.RoleReadWrite, Caps: caps, HostsFile: hostsPath,
			// The person at kid allowed config-server sources (phase G).
			Allowance: func(c string) (bool, error) { return c == remote.CapConfig, nil },
		}, &pkgChild{answer: pkgAnswer})
	})
	startAgent(t, func(ctx context.Context) {
		pkgRunChild(ctx, hub.PublicHandler(), cred2, remote.Target{
			Store: &profile.Store{Dir: t.TempDir()}, Role: remote.RoleReadWrite, Caps: caps,
		}, &pkgChild{answer: pkgAnswer})
	})
	waitOnline(t, hub, "kid")
	waitOnline(t, hub, "kid2")
	if _, _, err := admin.InitCreds(state.Dir(), admin.DefaultUsername, testPassword); err != nil {
		t.Fatal(err)
	}
	creds, err := admin.LoadCreds(state.Dir())
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	stack := newWebStack(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(state.Dir()) }, state.Dir(), log.New(io.Discard, "", 0))
	return &walkEnv{stack: stack, state: state, sessMgr: sessMgr, parent: state.Dir(), store: store, secret: creds.TOTPSecret, clock: useTOTPTestClock(t)}
}

// walkAuth is how a walk request authenticates.
type walkAuth int

const (
	walkSession walkAuth = iota // a new admin session: cookies and the CSRF header
	walkNoAuth                  // no session and no token
	walkNoCSRF                  // a new admin session without the CSRF header
	walkBearer                  // "Authorization: Bearer <walkCall.token>"
)

// Body values replaced when a call is sent: the admin account accepts each
// TOTP step once, so every walkCode is the code of a new step (the walk's
// TOTP clock); every call runs as a new session.
const (
	walkCode      = "<totp>"       // the code of a new TOTP step
	walkWrongCode = "<wrong-totp>" // a code no accepted step matches
)

type walkBody = map[string]any

// walkCall is one request of the walk and the audit lines it must add.
type walkCall struct {
	what   string
	path   string
	body   walkBody // nil sends no body
	auth   walkAuth
	token  string
	status int
	lines  int    // audit lines the call adds: 0 or 1
	op     string // the added line's op ("" = the row's op)
	result string // the added line's result
	broken string // a file of the parent directory that holds invalid JSON during the call
}

// as returns c expecting op on its audit line.
func (c walkCall) as(op string) walkCall {
	c.op = op
	return c
}

// walkWrite is a call that succeeds: one "ok" line.
func walkWrite(what, path string, body walkBody, status int) walkCall {
	return walkCall{what: what, path: path, body: body, status: status, lines: 1, result: "ok"}
}

// walkFailed is a call whose attempt failed: one "error" line.
func walkFailed(what, path string, body walkBody, status int) walkCall {
	return walkCall{what: what, path: path, body: body, status: status, lines: 1, result: "error"}
}

// walkQuiet is a call refused before anything was attempted, or a dry run:
// no line.
func walkQuiet(what, path string, body walkBody, status int) walkCall {
	return walkCall{what: what, path: path, body: body, status: status}
}

// walkBroken is a call made while file (in the parent directory) cannot be
// read: 500 and one "error" line with the error "internal error".
func walkBroken(what, path string, body walkBody, file string) walkCall {
	c := walkFailed(what, path, body, http.StatusInternalServerError)
	c.broken = file
	return c
}

// breakFile replaces name in the parent directory with text that is not
// JSON until the returned function puts the old content back (or removes
// the file when there was none).
func (e *walkEnv) breakFile(t *testing.T, name string) func() {
	t.Helper()
	path := filepath.Join(e.parent, name)
	old, err := os.ReadFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		restore := func() error { return os.WriteFile(path, old, 0o600) }
		if missing {
			restore = func() error { return os.Remove(path) }
		}
		if err := restore(); err != nil {
			t.Fatalf("restore %s: %v", name, err)
		}
	}
}

// walkRow is one state-changing route of apiRouteRules, its audit op and its
// calls (at least one successful write).
type walkRow struct {
	pattern string
	op      string
	calls   []walkCall
}

// request builds the request of c: its body with the code marks replaced,
// its credentials, always from the same client IP.
func (e *walkEnv) request(t *testing.T, method string, c walkCall) *http.Request {
	t.Helper()
	var body io.Reader = http.NoBody
	if c.body != nil {
		m := make(walkBody, len(c.body))
		for k, v := range c.body {
			switch v {
			case walkCode:
				v = e.clock.code(t, e.secret)
			case walkWrongCode:
				v = coreWrongTOTP(t, e.secret)
			}
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("%s: marshal body: %v", c.what, err)
		}
		body = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, c.path, body)
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = "127.0.0.1:7777"
	switch c.auth {
	case walkSession, walkNoCSRF:
		sess, err := e.sessMgr.Create()
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
		if c.auth == walkSession {
			r.Header.Set("X-CSRF-Token", sess.CSRFToken)
		}
	case walkBearer:
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	return r
}

// send serves c on the route of pattern (failing when the API mux would
// serve it with another route) and returns the response and the audit lines
// the call added.
func (e *walkEnv) send(t *testing.T, pattern string, c walkCall) (*httptest.ResponseRecorder, []auditEntry) {
	t.Helper()
	method, _, _ := strings.Cut(pattern, " ")
	r := e.request(t, method, c)
	if _, served := e.stack.api.Handler(r); served != pattern {
		t.Fatalf("%s: %s %s is served by %q, not %q", c.what, method, c.path, served, pattern)
	}
	if c.broken != "" {
		defer e.breakFile(t, c.broken)()
	}
	before := len(hdlAuditEntries(t, e.parent))
	rec := httptest.NewRecorder()
	e.stack.root.ServeHTTP(rec, r)
	return rec, hdlAuditEntries(t, e.parent)[before:]
}

// walk sends c and checks its status and the audit lines it added.
func (e *walkEnv) walk(t *testing.T, row walkRow, c walkCall) {
	t.Helper()
	rec, added := e.send(t, row.pattern, c)
	if rec.Code != c.status {
		t.Fatalf("%s: %s answered %d, want %d: %s", c.what, c.path, rec.Code, c.status, rec.Body.String())
	}
	if len(added) > 1 {
		t.Fatalf("%s: one call wrote %d audit lines: %+v", c.what, len(added), added)
	}
	if len(added) != c.lines {
		t.Fatalf("%s: %d audit lines, want %d: %+v", c.what, len(added), c.lines, added)
	}
	if c.lines == 0 {
		return
	}
	op := c.op
	if op == "" {
		op = row.op
	}
	if got := added[0]; got.Op != op || got.Result != c.result || got.Who != "admin" {
		t.Fatalf("%s: audit line %+v, want op %s, result %s, who admin", c.what, got, op, c.result)
	}
	if got := added[0]; c.broken != "" && got.Error != "internal error" {
		t.Fatalf("%s: audit line %+v, want the error \"internal error\"", c.what, got)
	}
}

// walkGuardCalls repeats the request of ok as the middleware refusals that
// reach no handler: no credentials, no CSRF header, and a token (one holding
// every scope on a never-for-tokens route, one without the route's scope
// otherwise).
func walkGuardCalls(row walkRow, ok walkCall, allScopes, readOnly string) []walkCall {
	base := ok
	base.lines, base.op, base.result, base.broken = 0, "", "", ""
	none, noCSRF, bearer := base, base, base
	none.what, none.auth, none.status = "no session or token", walkNoAuth, http.StatusUnauthorized
	noCSRF.what, noCSRF.auth, noCSRF.status = "a session without the CSRF header", walkNoCSRF, http.StatusForbidden
	bearer.auth, bearer.status = walkBearer, http.StatusForbidden
	if apiRouteRules[row.pattern].scope == scopeNever {
		bearer.what, bearer.token = "a token holding every scope on a never-for-tokens route", allScopes
	} else {
		bearer.what, bearer.token = "a token without the route's scope", readOnly
	}
	return []walkCall{none, noCSRF, bearer}
}

// seed gives the walk something to change on kid and the hub, and returns
// the id of a webhook subscription to delete.
func (e *walkEnv) seed(t *testing.T) string {
	t.Helper()
	for _, p := range []string{"walk-reveal", "walk-unset", "walk-delete", "walk-fan-unset", "walk-fan-delete"} {
		if err := e.store.SetVar(p, "WALK_A", "walk-seed-value"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.SetHost("walk-hosts", "10.0.0.1", "walk-app.local"); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "walk-reveal", VarNames: []string{"WALK_A"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SetTags("kid", []string{"walk-fleet"}); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SetTags("sleepy", []string{"walk-dozing"}); err != nil {
		t.Fatal(err)
	}
	add := walkRow{pattern: "POST /api/v1/machines/{machine}/hosts", op: "hosts.add"}
	for _, entry := range [][2]string{{"walk-rm", "walk-remove.local"}, {"walk-toggle", "walk-toggle.local"}} {
		e.walk(t, add, walkWrite("seed group "+entry[0], "/api/v1/machines/kid/hosts",
			walkBody{"ip": "10.0.0.9", "hostnames": []string{entry[1]}, "group": entry[0]}, http.StatusOK))
	}
	value := "walk-template-value"
	for _, name := range []string{"walk-tpl-del", "walk-tpl-push"} {
		if err := templatesFor(e.parent).hdlPut(name, map[string]*string{"WALK_T": &value}, true); err != nil {
			t.Fatal(err)
		}
	}
	hdlNewToken(t, e.parent, "walk-revoke", "read")
	sub, _, err := webhooks.NewStore(e.parent).AddSubscription("walk-hook-del", "https://hooks.example.test/del", []string{"profile.changed"})
	if err != nil {
		t.Fatal(err)
	}
	// Held package drafts, made by a token (its drafts are audited as the
	// token, so before the walk counts lines).
	drafter := hdlNewToken(t, e.parent, "walk-drafter", "packages:request")
	draft := func(machine string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/machines/"+machine+"/packages/requests", strings.NewReader(`{"packageNames":["git"]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+drafter)
		r.RemoteAddr = "127.0.0.1:7777"
		rec := httptest.NewRecorder()
		e.stack.root.ServeHTTP(rec, r)
		var v struct {
			ID string `json:"id"`
		}
		if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &v) != nil || v.ID == "" {
			t.Fatalf("seed a package draft on %s: %d %s", machine, rec.Code, rec.Body.String())
		}
		return v.ID
	}
	e.drafts = walkDrafts{send: draft("kid2"), cancel: draft("kid")}
	return sub.ID
}

// walkRows lists the calls of every audited state-changing route.
func walkRows(subID string, drafts walkDrafts) []walkRow {
	const m = "/api/v1/machines/"
	reveal := func(machine, variable, code string) walkBody {
		b := walkBody{"machine": machine, "variable": variable}
		if code != "" {
			b["totpCode"] = code
		}
		return b
	}
	totp := walkBody{"totpCode": walkCode}
	hostsAdd := func(dry bool) walkBody {
		return walkBody{"ip": "10.0.0.7", "hostnames": []string{"walk-add.local"}, "group": "walk-add", "dryRun": dry}
	}
	fan := func(tags string, rest walkBody) walkBody {
		b := walkBody{"tags": []string{tags}}
		for k, v := range rest {
			b[k] = v
		}
		return b
	}
	use := walkBody{"profile": "walk-fan", "variable": "WALK_F", "value": "walk-fan-value"}
	unset := walkBody{"profile": "walk-fan-unset", "variable": "WALK_A"}
	del := walkBody{"profile": "walk-fan-delete"}
	push := walkBody{"template": "walk-tpl-push"}
	token := func(name, scope, code string) walkBody {
		return walkBody{"name": name, "scopes": []string{scope}, "expires": "1d", "totp": code}
	}
	invite := func(name, expires, code string) walkBody {
		return walkBody{"name": name, "role": "rw", "caps": []string{"inventory"}, "expires": expires, "totp": code}
	}
	hook := func(name, url string) walkBody {
		return walkBody{"name": name, "url": url, "events": []string{"profile.changed"}}
	}
	link := func(code string) walkBody {
		return walkBody{"planId": dfPlanA, "mode": "link", "totpCode": code}
	}
	src := func(server, code string) walkBody {
		b := walkBody{"server": server, "app": "walk-app", "env": "dev"}
		if code != "" {
			b["totpCode"] = code
		}
		return b
	}
	const cfg = "https://config.walk.test"
	return []walkRow{
		// Phase G: attach before detach, which removes what attach set.
		{pattern: "PUT /api/v1/machines/{machine}/profiles/{profile}/source", op: "profiles.source-attach", calls: []walkCall{
			walkWrite("attach", m+"kid/profiles/walk-src/source", src(cfg, walkCode), http.StatusOK),
			walkQuiet("a server that breaks the attach rule", m+"kid/profiles/walk-src/source", src("https://walk.test;id", walkCode), http.StatusBadRequest),
			walkQuiet("an unknown key", m+"kid/profiles/walk-src/source", walkBody{"server": cfg, "app": "a", "env": "b", "totpCode": walkCode, "key": "x"}, http.StatusBadRequest),
			walkFailed("no TOTP code", m+"kid/profiles/walk-src/source", src(cfg, ""), http.StatusBadRequest),
			walkFailed("wrong TOTP code", m+"kid/profiles/walk-src/source", src(cfg, walkWrongCode), http.StatusUnauthorized),
			walkFailed("unknown machine", m+"walk-ghost/profiles/walk-src/source", src(cfg, walkCode), http.StatusNotFound),
			walkFailed("no config allowance", m+"kid2/profiles/walk-src/source", src(cfg, walkCode), http.StatusForbidden),
			walkBroken("inventory unreadable", m+"kid/profiles/walk-src/source", src(cfg, walkCode), "inventory.json"),
		}},
		{pattern: "DELETE /api/v1/machines/{machine}/profiles/{profile}/source", op: "profiles.source-detach", calls: []walkCall{
			walkWrite("detach", m+"kid/profiles/walk-src/source", nil, http.StatusOK),
			walkWrite("detach again: nothing to remove", m+"kid/profiles/walk-src/source", walkBody{}, http.StatusOK),
			walkFailed("unknown profile", m+"kid/profiles/walk-nosrc/source", nil, http.StatusNotFound),
			walkQuiet("a body with a key", m+"kid/profiles/walk-src/source", walkBody{"x": 1}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/profiles/walk-src/source", nil, http.StatusNotFound),
			walkFailed("no config allowance", m+"kid2/profiles/walk-src/source", nil, http.StatusForbidden),
			walkBroken("inventory unreadable", m+"kid/profiles/walk-src/source", nil, "inventory.json"),
		}},
		{pattern: "POST /api/v1/profiles/{name}/reveal", op: "profiles.reveal", calls: []walkCall{
			walkWrite("reveal", "/api/v1/profiles/walk-reveal/reveal", reveal("kid", "WALK_A", walkCode), http.StatusOK),
			walkQuiet("no TOTP code", "/api/v1/profiles/walk-reveal/reveal", reveal("kid", "WALK_A", ""), http.StatusBadRequest),
			walkQuiet("wrong TOTP code", "/api/v1/profiles/walk-reveal/reveal", reveal("kid", "WALK_A", walkWrongCode), http.StatusUnauthorized),
			walkFailed("unknown machine", "/api/v1/profiles/walk-reveal/reveal", reveal("walk-ghost", "WALK_A", walkCode), http.StatusNotFound),
			walkFailed("unknown variable", "/api/v1/profiles/walk-reveal/reveal", reveal("kid", "WALK_NONE", walkCode), http.StatusNotFound),
		}},
		{pattern: "DELETE /api/v1/machines/{machine}/grants/{cap}", op: "grants.remove", calls: []walkCall{
			walkWrite("remove the inventory grant", m+"sleepy/grants/inventory", totp, http.StatusOK),
			walkQuiet("a grant the panel cannot remove", m+"sleepy/grants/walk", totp, http.StatusBadRequest),
			walkQuiet("wrong TOTP code", m+"sleepy/grants/hosts", walkBody{"totpCode": walkWrongCode}, http.StatusUnauthorized),
			walkFailed("unknown machine", m+"walk-ghost/grants/hosts", totp, http.StatusNotFound),
			walkFailed("a grant no longer held", m+"sleepy/grants/inventory", totp, http.StatusNotFound),
		}},
		{pattern: "POST /api/v1/machines/{machine}/profiles/{profile}/apply", op: "hosts.apply-profile", calls: []walkCall{
			walkQuiet("dry run", m+"kid/profiles/walk-hosts/apply", walkBody{"dryRun": true}, http.StatusOK),
			walkWrite("apply", m+"kid/profiles/walk-hosts/apply", totp, http.StatusOK),
			walkQuiet("no TOTP code", m+"kid/profiles/walk-hosts/apply", walkBody{}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/profiles/walk-hosts/apply", totp, http.StatusNotFound),
			walkFailed("unknown profile", m+"kid/profiles/walk-nosuch/apply", totp, http.StatusNotFound),
		}},
		{pattern: "POST /api/v1/machines/{machine}/hosts/apply", op: "hosts.unapply", calls: []walkCall{
			walkQuiet("dry run", m+"kid/hosts/apply", walkBody{"dryRun": true}, http.StatusOK),
			walkWrite("unapply", m+"kid/hosts/apply", totp, http.StatusOK),
			walkQuiet("no TOTP code", m+"kid/hosts/apply", walkBody{}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/hosts/apply", totp, http.StatusNotFound),
			walkFailed("offline machine", m+"sleepy/hosts/apply", totp, http.StatusConflict),
		}},
		{pattern: "POST /api/v1/tags", op: "tags.set", calls: []walkCall{
			walkWrite("set kid's tags", "/api/v1/tags", walkBody{"machine": "kid", "tags": []string{"walk-fleet"}}, http.StatusOK),
			walkQuiet("no machine", "/api/v1/tags", walkBody{"tags": []string{"walk-fleet"}}, http.StatusBadRequest),
			walkQuiet("invalid tag", "/api/v1/tags", walkBody{"machine": "kid", "tags": []string{"-bad"}}, http.StatusBadRequest),
			walkFailed("unknown machine", "/api/v1/tags", walkBody{"machine": "walk-ghost", "tags": []string{"walk-fleet"}}, http.StatusNotFound),
			walkBroken("tags.json cannot be read", "/api/v1/tags", walkBody{"machine": "kid", "tags": []string{"walk-fleet"}}, "tags.json"),
		}},
		{pattern: "PUT /api/v1/templates/{name}", op: "templates.put", calls: []walkCall{
			walkWrite("put", "/api/v1/templates/walk-tpl", walkBody{"vars": walkBody{"WALK_T": "v"}}, http.StatusOK),
			walkWrite("create", "/api/v1/templates/walk-tpl-new?create=1", walkBody{"vars": walkBody{"WALK_T": "v"}}, http.StatusOK).as("templates.create"),
			walkFailed("create an existing template", "/api/v1/templates/walk-tpl?create=1", walkBody{"vars": walkBody{"WALK_T": "v"}}, http.StatusConflict).as("templates.create"),
			walkFailed("keep a value no template holds", "/api/v1/templates/walk-tpl-ghost", walkBody{"vars": walkBody{"WALK_T": nil}}, http.StatusBadRequest),
			walkQuiet("invalid variable name", "/api/v1/templates/walk-tpl", walkBody{"vars": walkBody{"bad name": "v"}}, http.StatusBadRequest),
			walkBroken("templates.json cannot be read", "/api/v1/templates/walk-tpl", walkBody{"vars": walkBody{"WALK_T": "v"}}, "templates.json"),
		}},
		{pattern: "DELETE /api/v1/templates/{name}", op: "templates.delete", calls: []walkCall{
			walkWrite("delete", "/api/v1/templates/walk-tpl-del", nil, http.StatusOK),
			walkFailed("unknown template", "/api/v1/templates/walk-tpl-del", nil, http.StatusNotFound),
			walkQuiet("invalid template name", "/api/v1/templates/-bad", nil, http.StatusBadRequest),
			walkBroken("templates.json cannot be read", "/api/v1/templates/walk-tpl", nil, "templates.json"),
		}},
		{pattern: "PUT /api/v1/config-servers/{name}", op: "config-servers.put", calls: []walkCall{
			walkWrite("create", "/api/v1/config-servers/walk-srv?create=1", walkBody{"url": "https://walk.example"}, http.StatusOK).as("config-servers.create"),
			walkWrite("put", "/api/v1/config-servers/walk-srv", walkBody{"url": "https://walk.example", "default": true}, http.StatusOK),
			walkFailed("create an existing server", "/api/v1/config-servers/walk-srv?create=1", walkBody{"url": "https://walk.example"}, http.StatusConflict).as("config-servers.create"),
			walkQuiet("invalid url", "/api/v1/config-servers/walk-srv", walkBody{"url": "http://walk.example"}, http.StatusBadRequest),
			walkBroken("config-servers.json cannot be read", "/api/v1/config-servers/walk-srv", walkBody{"url": "https://walk.example"}, "config-servers.json"),
		}},
		{pattern: "DELETE /api/v1/config-servers/{name}", op: "config-servers.delete", calls: []walkCall{
			walkWrite("delete", "/api/v1/config-servers/walk-srv", nil, http.StatusOK),
			walkFailed("unknown server", "/api/v1/config-servers/walk-srv", nil, http.StatusNotFound),
			walkQuiet("invalid server name", "/api/v1/config-servers/-bad", nil, http.StatusBadRequest),
			walkBroken("config-servers.json cannot be read", "/api/v1/config-servers/walk-srv", nil, "config-servers.json"),
		}},
		{pattern: "POST /api/v1/invites", op: "invites.create", calls: []walkCall{
			walkWrite("create", "/api/v1/invites", invite("walk-inv", "15m", walkCode), http.StatusCreated),
			walkQuiet("invalid expiry", "/api/v1/invites", invite("walk-inv2", "2d", walkCode), http.StatusBadRequest),
			walkQuiet("no TOTP code", "/api/v1/invites", invite("walk-inv2", "15m", ""), http.StatusBadRequest),
			walkQuiet("wrong TOTP code", "/api/v1/invites", invite("walk-inv2", "15m", walkWrongCode), http.StatusUnauthorized),
			walkFailed("an unused invite has the name", "/api/v1/invites", invite("walk-inv", "15m", walkCode), http.StatusConflict),
			walkFailed("an enrolled machine has the name", "/api/v1/invites", invite("kid", "15m", walkCode), http.StatusConflict),
			walkBroken("invites.json cannot be read", "/api/v1/invites", invite("walk-inv2", "15m", walkCode), "invites.json"),
		}},
		{pattern: "DELETE /api/v1/invites/{name}", op: "invites.cancel", calls: []walkCall{
			walkWrite("cancel", "/api/v1/invites/walk-inv", nil, http.StatusOK),
			walkFailed("unknown invite", "/api/v1/invites/walk-inv", nil, http.StatusNotFound),
			walkQuiet("invalid name", "/api/v1/invites/-bad", nil, http.StatusBadRequest),
			walkBroken("invites.json cannot be read", "/api/v1/invites/walk-inv", nil, "invites.json"),
		}},
		{pattern: "POST /api/v1/tokens", op: "tokens.create", calls: []walkCall{
			walkWrite("create", "/api/v1/tokens", token("walk-new", "read", walkCode), http.StatusCreated),
			walkQuiet("invalid scope", "/api/v1/tokens", token("walk-x", "nope", walkCode), http.StatusBadRequest),
			walkQuiet("wrong TOTP code", "/api/v1/tokens", token("walk-y", "read", walkWrongCode), http.StatusUnauthorized),
			walkFailed("existing name", "/api/v1/tokens", token("walk-new", "read", walkCode), http.StatusConflict),
		}},
		{pattern: "DELETE /api/v1/tokens/{name}", op: "tokens.revoke", calls: []walkCall{
			walkWrite("revoke", "/api/v1/tokens/walk-revoke", nil, http.StatusOK),
			walkFailed("unknown token", "/api/v1/tokens/walk-revoke", nil, http.StatusNotFound),
			walkQuiet("invalid token name", "/api/v1/tokens/-bad", nil, http.StatusBadRequest),
		}},
		{pattern: "PUT /api/v1/machines/{machine}/profiles/{profile}", op: "profiles.put", calls: []walkCall{
			walkWrite("put", m+"kid/profiles/walk-put", walkBody{"vars": walkBody{"WALK_A": "v"}}, http.StatusOK),
			walkQuiet("invalid variable name", m+"kid/profiles/walk-put", walkBody{"vars": walkBody{"bad name": "v"}}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/profiles/walk-put", walkBody{"vars": walkBody{"WALK_A": "v"}}, http.StatusNotFound),
			walkFailed("offline machine", m+"sleepy/profiles/walk-put", walkBody{"vars": walkBody{"WALK_A": "v"}}, http.StatusConflict),
		}},
		{pattern: "POST /api/v1/machines/{machine}/profiles/{profile}/set", op: "profiles.set", calls: []walkCall{
			walkWrite("set", m+"kid/profiles/walk-set/set", walkBody{"variable": "WALK_A", "value": "v"}, http.StatusOK),
			walkQuiet("invalid variable name", m+"kid/profiles/walk-set/set", walkBody{"variable": "bad name", "value": "v"}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/profiles/walk-set/set", walkBody{"variable": "WALK_A", "value": "v"}, http.StatusNotFound),
		}},
		{pattern: "POST /api/v1/machines/{machine}/profiles/{profile}/unset", op: "profiles.unset", calls: []walkCall{
			walkWrite("unset", m+"kid/profiles/walk-unset/unset", walkBody{"variable": "WALK_A"}, http.StatusOK),
			walkQuiet("invalid variable name", m+"kid/profiles/walk-unset/unset", walkBody{"variable": "bad name"}, http.StatusBadRequest),
			walkFailed("unknown profile", m+"kid/profiles/walk-nosuch/unset", walkBody{"variable": "WALK_A"}, http.StatusNotFound),
		}},
		{pattern: "DELETE /api/v1/machines/{machine}/profiles/{profile}", op: "profiles.delete", calls: []walkCall{
			walkWrite("delete", m+"kid/profiles/walk-delete", nil, http.StatusOK),
			walkFailed("unknown profile", m+"kid/profiles/walk-delete", nil, http.StatusNotFound),
			walkQuiet("invalid profile name", m+"kid/profiles/-bad", nil, http.StatusBadRequest),
		}},
		// A fan-out writes one line per machine its tags match: one here, and
		// one without a machine when none matches or the tags cannot be read.
		// An offline machine is skipped with an "error" line; a child refusal
		// is answered 200 with the per-machine result.
		{pattern: "POST /api/v1/fanout/use", op: "fanout.set", calls: []walkCall{
			walkWrite("set on kid", "/api/v1/fanout/use", fan("walk-fleet", use), http.StatusOK),
			walkWrite("no machine matches", "/api/v1/fanout/use", fan("walk-nobody", use), http.StatusOK),
			walkFailed("offline machine", "/api/v1/fanout/use", fan("walk-dozing", use), http.StatusOK),
			walkQuiet("no tags", "/api/v1/fanout/use", use, http.StatusBadRequest),
			walkQuiet("invalid variable name", "/api/v1/fanout/use", fan("walk-fleet", walkBody{"profile": "walk-fan", "variable": "bad name"}), http.StatusBadRequest),
			walkBroken("tags.json cannot be read", "/api/v1/fanout/use", fan("walk-fleet", use), "tags.json"),
		}},
		{pattern: "POST /api/v1/fanout/unset", op: "fanout.unset", calls: []walkCall{
			walkWrite("unset on kid", "/api/v1/fanout/unset", fan("walk-fleet", unset), http.StatusOK),
			walkWrite("no machine matches", "/api/v1/fanout/unset", fan("walk-nobody", unset), http.StatusOK),
			walkFailed("offline machine", "/api/v1/fanout/unset", fan("walk-dozing", unset), http.StatusOK),
			walkFailed("unknown profile on kid", "/api/v1/fanout/unset", fan("walk-fleet", walkBody{"profile": "walk-nosuch", "variable": "WALK_A"}), http.StatusOK),
			walkQuiet("no variable", "/api/v1/fanout/unset", fan("walk-fleet", walkBody{"profile": "walk-fan-unset"}), http.StatusBadRequest),
			walkBroken("tags.json cannot be read", "/api/v1/fanout/unset", fan("walk-fleet", unset), "tags.json"),
		}},
		{pattern: "POST /api/v1/fanout/delete", op: "fanout.delete", calls: []walkCall{
			walkWrite("delete on kid", "/api/v1/fanout/delete", fan("walk-fleet", del), http.StatusOK),
			walkWrite("no machine matches", "/api/v1/fanout/delete", fan("walk-nobody", del), http.StatusOK),
			walkFailed("offline machine", "/api/v1/fanout/delete", fan("walk-dozing", del), http.StatusOK),
			walkFailed("a profile kid no longer has", "/api/v1/fanout/delete", fan("walk-fleet", del), http.StatusOK),
			walkQuiet("invalid profile name", "/api/v1/fanout/delete", fan("walk-fleet", walkBody{"profile": "-bad"}), http.StatusBadRequest),
			walkBroken("tags.json cannot be read", "/api/v1/fanout/delete", fan("walk-fleet", del), "tags.json"),
		}},
		{pattern: "POST /api/v1/fanout/push-template", op: "fanout.put", calls: []walkCall{
			walkWrite("push to kid", "/api/v1/fanout/push-template", fan("walk-fleet", push), http.StatusOK),
			walkWrite("no machine matches", "/api/v1/fanout/push-template", fan("walk-nobody", push), http.StatusOK),
			walkFailed("offline machine", "/api/v1/fanout/push-template", fan("walk-dozing", push), http.StatusOK),
			walkFailed("unknown template", "/api/v1/fanout/push-template", fan("walk-fleet", walkBody{"template": "walk-tpl-ghost"}), http.StatusNotFound),
			walkQuiet("no template", "/api/v1/fanout/push-template", fan("walk-fleet", walkBody{}), http.StatusBadRequest),
			walkQuiet("unknown template, no tags", "/api/v1/fanout/push-template", walkBody{"template": "walk-tpl-ghost"}, http.StatusBadRequest),
			walkQuiet("unknown template, invalid tag", "/api/v1/fanout/push-template", fan("-bad", walkBody{"template": "walk-tpl-ghost"}), http.StatusBadRequest),
			walkBroken("templates.json cannot be read", "/api/v1/fanout/push-template", fan("walk-fleet", push), "templates.json"),
			walkBroken("tags.json cannot be read", "/api/v1/fanout/push-template", fan("walk-fleet", push), "tags.json"),
		}},
		{pattern: "POST /api/v1/machines/{machine}/hosts", op: "hosts.add", calls: []walkCall{
			walkQuiet("dry run", m+"kid/hosts", hostsAdd(true), http.StatusOK),
			walkWrite("add", m+"kid/hosts", hostsAdd(false), http.StatusOK),
			walkQuiet("invalid address", m+"kid/hosts", walkBody{"ip": "not-an-ip", "hostnames": []string{"walk-add.local"}}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/hosts", hostsAdd(false), http.StatusNotFound),
			walkFailed("offline machine", m+"sleepy/hosts", hostsAdd(false), http.StatusConflict),
		}},
		{pattern: "DELETE /api/v1/machines/{machine}/hosts/{hostname}", op: "hosts.remove", calls: []walkCall{
			walkQuiet("dry run", m+"kid/hosts/walk-remove.local", walkBody{"group": "walk-rm", "dryRun": true}, http.StatusOK),
			walkWrite("remove", m+"kid/hosts/walk-remove.local", walkBody{"group": "walk-rm"}, http.StatusOK),
			walkFailed("a hostname no longer there", m+"kid/hosts/walk-remove.local", walkBody{"group": "walk-rm"}, http.StatusNotFound),
			walkQuiet("invalid hostname", m+"kid/hosts/-bad.local", walkBody{}, http.StatusBadRequest),
		}},
		{pattern: "POST /api/v1/machines/{machine}/hosts/{group}/enabled", op: "hosts.group.disable", calls: []walkCall{
			walkQuiet("dry run", m+"kid/hosts/walk-toggle/enabled", walkBody{"enable": false, "dryRun": true}, http.StatusOK),
			walkWrite("disable", m+"kid/hosts/walk-toggle/enabled", walkBody{"enable": false}, http.StatusOK),
			walkWrite("enable", m+"kid/hosts/walk-toggle/enabled", walkBody{"enable": true}, http.StatusOK).as("hosts.group.enable"),
			walkQuiet("no enable flag", m+"kid/hosts/walk-toggle/enabled", walkBody{}, http.StatusBadRequest),
			walkFailed("unknown group", m+"kid/hosts/walk-nogroup/enabled", walkBody{"enable": true}, http.StatusNotFound).as("hosts.group.enable"),
		}},
		{pattern: "POST /api/v1/webhooks/subscriptions", op: "webhooks.subscription.create", calls: []walkCall{
			walkWrite("create", "/api/v1/webhooks/subscriptions", hook("walk-hook", "https://hooks.example.test/walk"), http.StatusCreated),
			walkFailed("existing name", "/api/v1/webhooks/subscriptions", hook("walk-hook", "https://hooks.example.test/walk"), http.StatusConflict),
			walkQuiet("plain-HTTP address", "/api/v1/webhooks/subscriptions", hook("walk-hook-2", "http://hooks.example.test/walk"), http.StatusBadRequest),
		}},
		{pattern: "DELETE /api/v1/webhooks/subscriptions/{id}", op: "webhooks.subscription.delete", calls: []walkCall{
			walkWrite("delete", "/api/v1/webhooks/subscriptions/"+subID, nil, http.StatusOK),
			walkFailed("unknown subscription", "/api/v1/webhooks/subscriptions/"+subID, nil, http.StatusNotFound),
			walkQuiet("malformed id", "/api/v1/webhooks/subscriptions/bad!id", nil, http.StatusNotFound),
		}},
		{pattern: "POST /api/v1/webhooks/deliveries/{id}/resend", op: "webhooks.delivery.resend", calls: []walkCall{
			walkWrite("resend", "/api/v1/webhooks/deliveries/dl-aaaaaaaaaaaa/resend", nil, http.StatusAccepted),
			walkFailed("unknown delivery", "/api/v1/webhooks/deliveries/dl-cccccccccccc/resend", nil, http.StatusNotFound),
			walkFailed("queue full", "/api/v1/webhooks/deliveries/dl-full00000000/resend", nil, http.StatusServiceUnavailable),
			walkQuiet("malformed id", "/api/v1/webhooks/deliveries/bad!id/resend", nil, http.StatusNotFound),
		}},
		// Dotfiles (phase E): a pull, a link and a real unlink write one line,
		// a refusal by the hub (unknown machine, no dotfiles allowance) too;
		// a dry-run unlink and a malformed request write none. A link audits
		// a missing or wrong TOTP code as well (decision 26).
		{pattern: "POST /api/v1/machines/{machine}/dotfiles/pull", op: "dotfiles.pull", calls: []walkCall{
			walkWrite("pull", m+"kid/dotfiles/pull", walkBody{}, http.StatusOK),
			walkQuiet("invalid machine name", m+"-bad/dotfiles/pull", walkBody{}, http.StatusBadRequest),
			walkQuiet("a body naming a path", m+"kid/dotfiles/pull", walkBody{"path": "/etc"}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/dotfiles/pull", walkBody{}, http.StatusNotFound),
			walkFailed("no dotfiles allowance", m+"sleepy/dotfiles/pull", walkBody{}, http.StatusForbidden),
		}},
		{pattern: "POST /api/v1/machines/{machine}/dotfiles/link", op: "dotfiles.link", calls: []walkCall{
			walkWrite("link", m+"kid/dotfiles/link", link(walkCode), http.StatusOK),
			walkFailed("no TOTP code", m+"kid/dotfiles/link", link(""), http.StatusBadRequest),
			walkFailed("wrong TOTP code", m+"kid/dotfiles/link", link(walkWrongCode), http.StatusUnauthorized),
			walkQuiet("invalid plan id", m+"kid/dotfiles/link", walkBody{"planId": "walk", "totpCode": walkCode}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/dotfiles/link", link(walkCode), http.StatusNotFound),
			walkFailed("no dotfiles allowance", m+"sleepy/dotfiles/link", link(walkCode), http.StatusForbidden),
		}},
		{pattern: "POST /api/v1/machines/{machine}/dotfiles/unlink", op: "dotfiles.unlink", calls: []walkCall{
			walkQuiet("dry run", m+"kid/dotfiles/unlink", walkBody{"dryRun": true}, http.StatusOK),
			walkWrite("unlink", m+"kid/dotfiles/unlink", walkBody{"dryRun": false}, http.StatusOK),
			walkQuiet("no dryRun", m+"kid/dotfiles/unlink", walkBody{}, http.StatusBadRequest),
			walkFailed("unknown machine", m+"walk-ghost/dotfiles/unlink", walkBody{"dryRun": false}, http.StatusNotFound),
			walkFailed("no dotfiles allowance", m+"sleepy/dotfiles/unlink", walkBody{"dryRun": false}, http.StatusForbidden),
			walkQuiet("dry run without an allowance", m+"sleepy/dotfiles/unlink", walkBody{"dryRun": true}, http.StatusForbidden),
		}},
		// Package requests (phase F): a sent request, a sent draft and a
		// cancel write one line, and so does every refusal after the input
		// was read (a missing or wrong TOTP code, an unknown machine or
		// request, no packages allowance, an open request, a draft no longer
		// held); malformed input writes none. kid's request stays open after
		// "create", so the draft is sent to kid2.
		{pattern: "POST /api/v1/machines/{machine}/packages/requests", op: "packages.request", calls: []walkCall{
			walkFailed("no TOTP code", m+"kid/packages/requests", pkgs(""), http.StatusBadRequest),
			walkFailed("wrong TOTP code", m+"kid/packages/requests", pkgs(walkWrongCode), http.StatusUnauthorized),
			walkWrite("create", m+"kid/packages/requests", pkgs(walkCode), http.StatusAccepted),
			walkFailed("a request already open", m+"kid/packages/requests", pkgs(walkCode), http.StatusConflict),
			walkFailed("unknown machine", m+"walk-ghost/packages/requests", pkgs(walkCode), http.StatusNotFound),
			walkFailed("no packages allowance", m+"sleepy/packages/requests", pkgs(walkCode), http.StatusForbidden),
			walkQuiet("invalid package name", m+"kid/packages/requests", walkBody{"packageNames": []string{"Git"}, "totpCode": walkCode}, http.StatusBadRequest),
			walkQuiet("a body naming a manager", m+"kid/packages/requests", walkBody{"packageNames": []string{"git"}, "via": "winget", "totpCode": walkCode}, http.StatusBadRequest),
			walkQuiet("invalid machine name", m+"-bad/packages/requests", pkgs(walkCode), http.StatusBadRequest),
		}},
		{pattern: "POST /api/v1/machines/{machine}/packages/requests/{id}/send", op: "packages.send", calls: []walkCall{
			walkFailed("no TOTP code", m+"kid2/packages/requests/"+drafts.send+"/send", walkBody{}, http.StatusBadRequest),
			walkFailed("wrong TOTP code", m+"kid2/packages/requests/"+drafts.send+"/send", walkBody{"totpCode": walkWrongCode}, http.StatusUnauthorized),
			walkWrite("send", m+"kid2/packages/requests/"+drafts.send+"/send", totp, http.StatusAccepted),
			walkFailed("not held any more", m+"kid2/packages/requests/"+drafts.send+"/send", totp, http.StatusConflict),
			walkFailed("unknown request", m+"kid2/packages/requests/"+strings.Repeat("0", 32)+"/send", totp, http.StatusNotFound),
			walkFailed("unknown machine", m+"walk-ghost/packages/requests/"+drafts.send+"/send", totp, http.StatusNotFound),
			walkQuiet("invalid request id", m+"kid2/packages/requests/walk/send", totp, http.StatusBadRequest),
			walkQuiet("a body naming a command", m+"kid2/packages/requests/"+drafts.send+"/send", walkBody{"totpCode": walkCode, "command": "x"}, http.StatusBadRequest),
		}},
		{pattern: "POST /api/v1/machines/{machine}/packages/requests/{id}/cancel", op: "packages.cancel", calls: []walkCall{
			walkWrite("cancel a held draft", m+"kid/packages/requests/"+drafts.cancel+"/cancel", walkBody{}, http.StatusOK),
			walkFailed("cancel it again", m+"kid/packages/requests/"+drafts.cancel+"/cancel", walkBody{}, http.StatusConflict),
			walkFailed("unknown request", m+"kid/packages/requests/"+strings.Repeat("0", 32)+"/cancel", walkBody{}, http.StatusNotFound),
			walkFailed("unknown machine", m+"walk-ghost/packages/requests/"+drafts.cancel+"/cancel", walkBody{}, http.StatusNotFound),
			walkQuiet("invalid request id", m+"kid/packages/requests/walk/cancel", walkBody{}, http.StatusBadRequest),
			walkQuiet("a body naming a path", m+"kid/packages/requests/"+drafts.cancel+"/cancel", walkBody{"path": "/etc"}, http.StatusBadRequest),
		}},
	}
}

// pkgs is the body of a package request create with code ("" for none).
func pkgs(code string) walkBody {
	b := walkBody{"packageNames": []string{"git"}}
	if code != "" {
		b["totpCode"] = code
	}
	return b
}

// walkCoverage fails unless the rows and walkNotAudited together name every
// state-changing route, the rule table's and the registered ones alike, each
// once, and each row has a successful write.
func walkCoverage(t *testing.T, e *walkEnv, rows []walkRow) {
	t.Helper()
	walked := map[string]bool{}
	for _, row := range rows {
		method, _, _ := strings.Cut(row.pattern, " ")
		if _, ok := apiRouteRules[row.pattern]; !ok || method == http.MethodGet {
			t.Fatalf("walk row %q is not a state-changing route of apiRouteRules", row.pattern)
		}
		if walked[row.pattern] || walkNotAudited[row.pattern] != "" {
			t.Fatalf("route %q is walked twice", row.pattern)
		}
		walked[row.pattern] = true
		wrote := false
		for _, c := range row.calls {
			if c.lines == 1 && c.result == "ok" && c.status/100 == 2 && c.auth == walkSession {
				wrote = true
			}
		}
		if !wrote {
			t.Fatalf("route %q has no successful write", row.pattern)
		}
	}
	for pattern := range walkNotAudited {
		if _, ok := apiRouteRules[pattern]; !ok {
			t.Fatalf("walkNotAudited names %q, which apiRouteRules does not hold", pattern)
		}
	}
	all := map[string]bool{}
	for _, pattern := range e.stack.routes.patterns {
		all[pattern] = true
	}
	for pattern := range apiRouteRules {
		all[pattern] = true
	}
	for pattern := range all {
		method, _, _ := strings.Cut(pattern, " ")
		if method != http.MethodGet && !walked[pattern] && walkNotAudited[pattern] == "" {
			t.Errorf("state-changing route %q is neither walked nor listed in walkNotAudited", pattern)
		}
	}
}

func TestAuditWalkEveryStateChangingRoute(t *testing.T) {
	e := newWalkEnv(t)
	allScopes := hdlNewToken(t, e.parent, "walk-all", "read", "profiles:write", "hosts:write", "webhooks:admin", "dotfiles:write", "packages:request")
	readOnly := hdlNewToken(t, e.parent, "walk-read", "read")
	subID := e.seed(t)
	rows := walkRows(subID, e.drafts)
	walkCoverage(t, e, rows)
	if t.Failed() {
		t.FailNow()
	}
	for _, row := range rows {
		t.Run(row.pattern, func(t *testing.T) {
			var write walkCall
			for _, c := range row.calls {
				if write.what == "" && c.lines == 1 && c.result == "ok" {
					write = c
				}
			}
			for _, c := range row.calls {
				e.walk(t, row, c)
			}
			for _, c := range walkGuardCalls(row, write, allScopes, readOnly) {
				e.walk(t, row, c)
			}
		})
	}

	t.Run("never audited", func(t *testing.T) {
		login := walkRow{pattern: "POST /api/v1/login"}
		e.walk(t, login, walkCall{what: "failed login", path: "/api/v1/login", auth: walkNoAuth,
			body: walkBody{"username": "admin", "password": "walk-wrong-password", "totpCode": walkCode}, status: http.StatusUnauthorized})
		e.walk(t, login, walkCall{what: "login", path: "/api/v1/login", auth: walkNoAuth,
			body: walkBody{"username": "admin", "password": testPassword, "totpCode": walkCode}, status: http.StatusOK})
		e.walk(t, walkRow{pattern: "POST /api/v1/logout"}, walkCall{what: "logout", path: "/api/v1/logout", status: http.StatusNoContent})
		// A dotfiles status and plan run on the machine and write nothing,
		// with the session and with a dotfiles:write token alike.
		dotfilesWriter := hdlNewToken(t, e.parent, "walk-dotfiles", "dotfiles:write")
		for _, auth := range []walkAuth{walkSession, walkBearer} {
			e.walk(t, walkRow{pattern: "POST /api/v1/machines/{machine}/dotfiles/status"}, walkCall{
				what: "dotfiles status", path: "/api/v1/machines/kid/dotfiles/status", body: walkBody{},
				auth: auth, token: dotfilesWriter, status: http.StatusOK})
			e.walk(t, walkRow{pattern: "POST /api/v1/machines/{machine}/dotfiles/plan"}, walkCall{
				what: "dotfiles plan", path: "/api/v1/machines/kid/dotfiles/plan", body: walkBody{"mode": "copy"},
				auth: auth, token: dotfilesWriter, status: http.StatusOK})
		}
		// Package options run on the machine and write nothing, with the
		// session and with a packages:request token alike.
		packagesRequester := hdlNewToken(t, e.parent, "walk-packages", "packages:request")
		for _, auth := range []walkAuth{walkSession, walkBearer} {
			e.walk(t, walkRow{pattern: "POST /api/v1/machines/{machine}/packages/options"}, walkCall{
				what: "package options", path: "/api/v1/machines/kid/packages/options", body: walkBody{},
				auth: auth, token: packagesRequester, status: http.StatusOK})
		}
		e.walk(t, walkRow{pattern: "POST /api/v1/fanout/use"}, walkCall{
			what: "failed bearer authentication", path: "/api/v1/fanout/use", auth: walkBearer,
			token: "envmgr_" + strings.Repeat("0", 64), body: walkBody{"tags": []string{"walk-fleet"}, "profile": "walk-fan", "variable": "WALK_F", "value": "v"},
			status: http.StatusUnauthorized})

		// Reads: whatever a read answers (a sample name may not exist), it
		// reaches its handler and writes nothing.
		var reads []string
		for pattern := range apiRouteRules {
			if strings.HasPrefix(pattern, http.MethodGet+" ") {
				reads = append(reads, pattern)
			}
		}
		sort.Strings(reads)
		for _, pattern := range reads {
			_, path, _ := strings.Cut(pattern, " ")
			segs := strings.Split(path, "/")
			for i, s := range segs {
				if strings.HasPrefix(s, "{") {
					segs[i] = "kid"
				}
			}
			c := walkCall{what: "read", path: strings.Join(segs, "/")}
			rec, added := e.send(t, pattern, c)
			if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden || rec.Code >= 500 {
				t.Fatalf("%s: answered %d: %s", pattern, rec.Code, rec.Body.String())
			}
			if len(added) != 0 {
				t.Fatalf("%s: a read wrote audit lines: %+v", pattern, added)
			}
		}
	})
}
