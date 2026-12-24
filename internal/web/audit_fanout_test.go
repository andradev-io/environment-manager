package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// phase-C test environment: the same real-hub + executing-fake-agent pattern
// as writes_test.go, but the /api/v1 mux is built by registerPhaseCRest (the
// orchestrator wires it into NewHandler at integration).
type phaseCEnv struct {
	handler http.Handler
	hub     *remote.Hub
	state   *remote.HubState
	sess    *admin.Session
	parent  string
	stores  map[string]*profile.Store
}

// newPhaseCEnv starts an online executing agent per name. Names with the
// "offline:" prefix are enrolled but never connect; a "ro:" prefix is a
// read-only executing agent.
func newPhaseCEnv(t *testing.T, names ...string) *phaseCEnv {
	t.Helper()
	parent := t.TempDir()
	if _, _, err := admin.InitCreds(parent, admin.DefaultUsername, testPassword); err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	state := remote.NewHubState(parent)
	hub, err := remote.NewHub(remote.HubConfig{
		State:        state,
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &phaseCEnv{hub: hub, state: state, parent: parent, stores: map[string]*profile.Store{}}
	for _, spec := range names {
		name, role, offline := spec, remote.RoleReadWrite, false
		if strings.HasPrefix(spec, "offline:") {
			name, offline = strings.TrimPrefix(spec, "offline:"), true
		}
		if strings.HasPrefix(spec, "ro:") {
			name, role = strings.TrimPrefix(spec, "ro:"), remote.RoleReadOnly
		}
		invSecret, _, err := state.CreateInvite(name, role, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		_, cred, err := state.Enroll(invSecret, "")
		if err != nil {
			t.Fatal(err)
		}
		store := &profile.Store{Dir: t.TempDir()}
		e.stores[name] = store
		if !offline {
			// Registered after the store's TempDir, so the agent is stopped
			// before its store folder is removed.
			startAgent(t, func(ctx context.Context) {
				runExecutingAgent(ctx, hub.PublicHandler(), cred, remote.Target{Store: store, Role: role})
			})
			if role == remote.RoleReadWrite {
				waitOnline(t, hub, name)
			}
		}
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	e.sess = sess
	api := http.NewServeMux()
	h := &apiHandlers{hub: hub, sessMgr: sessMgr, credsLoader: func() (*admin.AdminCreds, error) { return admin.LoadCreds(parent) }, parentDir: parent, limiter: admin.NewLoginLimiter(), revealLimiter: newRevealLimiter(), log: log.New(io.Discard, "", 0)}
	api.HandleFunc("PUT /api/v1/machines/{machine}/profiles/{profile}", h.putProfile)
	api.HandleFunc("POST /api/v1/machines/{machine}/profiles/{profile}/set", h.setProfileVariable)
	api.HandleFunc("POST /api/v1/machines/{machine}/profiles/{profile}/unset", h.unsetProfileVariable)
	api.HandleFunc("DELETE /api/v1/machines/{machine}/profiles/{profile}", h.deleteProfile)
	api.HandleFunc("POST /api/v1/profiles/{name}/reveal", h.revealProfile)
	registerPhaseCRest(api, h)
	e.handler = withSessionAndCSRF(api, sessMgr)
	return e
}

// req performs a request in the given auth mode (authMode semantics from
// writes_test.go).
func (e *phaseCEnv) req(t *testing.T, method, path string, mode authMode, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader = bytes.NewReader(nil)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, reader)
	r.Header.Set("Content-Type", "application/json")
	switch mode {
	case authFull:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", e.sess.CSRFToken)
	case authNoCSRF:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
	case authBadCSRF:
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
		r.Header.Set("X-CSRF-Token", "wrong")
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

// auditFile returns the raw contents of the audit JSONL ("" when absent).
func (e *phaseCEnv) auditFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.parent, "audit.jsonl"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// secret returns the admin TOTP secret.
func (e *phaseCEnv) secret(t *testing.T) string {
	t.Helper()
	creds, err := admin.LoadCreds(e.parent)
	if err != nil {
		t.Fatal(err)
	}
	return creds.TOTPSecret
}

// 1: audit entries exist for put/set/unset/delete with names only; the test
// value never appears in the audit file, and a failed write is audited too.
func TestAuditEntriesForWrites(t *testing.T) {
	e := newPhaseCEnv(t, "kid")
	if rec := e.req(t, http.MethodPut, "/api/v1/machines/kid/profiles/dev", authFull,
		putProfileRequest{Vars: map[string]string{"API_URL": writeTestValue}}); rec.Code != http.StatusOK {
		t.Fatalf("put: %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull,
		setVarRequest{Variable: "API_KEY", Value: writeTestValue}); rec.Code != http.StatusOK {
		t.Fatalf("set: %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/unset", authFull,
		unsetVarRequest{Variable: "API_KEY"}); rec.Code != http.StatusOK {
		t.Fatalf("unset: %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.req(t, http.MethodDelete, "/api/v1/machines/kid/profiles/dev", authFull, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d: %s", rec.Code, rec.Body.String())
	}
	// A failed write (unknown machine) is audited with an error result.
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/ghost/profiles/dev/set", authFull,
		setVarRequest{Variable: "A", Value: "1"}); rec.Code != http.StatusNotFound {
		t.Fatalf("ghost set: %d", rec.Code)
	}
	raw := e.auditFile(t)
	if strings.Contains(raw, writeTestValue) {
		t.Fatal("audit file contains the test value")
	}
	var entries []auditEntry
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		var en auditEntry
		if err := json.Unmarshal([]byte(line), &en); err != nil {
			t.Fatalf("bad audit line %q: %v", line, err)
		}
		entries = append(entries, en)
	}
	if len(entries) != 5 {
		t.Fatalf("got %d audit entries, want 5", len(entries))
	}
	ops := map[string]int{}
	for _, en := range entries {
		ops[en.Op+"|"+en.Machine]++
		if en.Who != "admin" || en.Ts == "" || en.Result == "" {
			t.Fatalf("incomplete entry %+v", en)
		}
	}
	for _, want := range []struct{ op, machine string }{
		{"profiles.put", "kid"}, {"profiles.set", "kid"}, {"profiles.unset", "kid"}, {"profiles.delete", "kid"}, {"profiles.set", "ghost"},
	} {
		if ops[want.op+"|"+want.machine] != 1 {
			t.Fatalf("missing entry %s on %s: %v", want.op, want.machine, entries)
		}
	}
	for _, en := range entries {
		if en.Machine == "ghost" && (en.Result != "error" || en.Error == "") {
			t.Fatalf("ghost entry %+v", en)
		}
		if en.Machine == "kid" && en.Result != "ok" {
			t.Fatalf("kid entry %+v", en)
		}
	}
}

// 1b: reveal is audited on success with names only; the value is never there.
func TestAuditReveal(t *testing.T) {
	e := newPhaseCEnv(t, "kid")
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", authFull,
		setVarRequest{Variable: "TOKEN", Value: writeTestValue}); rec.Code != http.StatusOK {
		t.Fatalf("set: %d: %s", rec.Code, rec.Body.String())
	}
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"TOKEN"}}},
	}); err != nil {
		t.Fatal(err)
	}
	code, _ := totpCode(t, e.secret(t))
	rec := e.req(t, http.MethodPost, "/api/v1/profiles/dev/reveal", authFull,
		map[string]string{"machine": "kid", "variable": "TOKEN", "totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("reveal: %d: %s", rec.Code, rec.Body.String())
	}
	raw := e.auditFile(t)
	if strings.Contains(raw, writeTestValue) {
		t.Fatal("audit file contains the revealed value")
	}
	if !strings.Contains(raw, `"op":"profiles.reveal"`) || !strings.Contains(raw, `"result":"ok"`) {
		t.Fatalf("no ok reveal entry in audit: %s", raw)
	}
}

// 2: rotation — with a small limit override, rotated files exist, the current
// file stays bounded, at most 4 rotations are kept, and the mode is 0600.
func TestAuditRotation(t *testing.T) {
	e := newPhaseCEnv(t)
	a := auditFor(e.parent)
	a.mu.Lock()
	a.maxBytes = 600
	a.mu.Unlock()
	fill := strings.Repeat("x", 80)
	for i := 0; i < 40; i++ {
		if err := a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: fill}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	base := strings.TrimSuffix(a.path, ".jsonl")
	matches, _ := filepath.Glob(base + "-*.jsonl")
	if len(matches) == 0 {
		t.Fatal("no rotated files")
	}
	if len(matches) > maxAuditRotations {
		t.Fatalf("%d rotations kept, want at most %d", len(matches), maxAuditRotations)
	}
	st, err := os.Stat(a.path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > 600 {
		t.Fatalf("current file %d bytes exceeds the override", st.Size())
	}
	// Windows has no POSIX permission bits (Stat reports 0666 for a normal
	// file), so the owner-only mode is asserted on Unix only.
	if runtime.GOOS != "windows" {
		if st.Mode().Perm()&0o077 != 0 {
			t.Fatalf("audit file too open: %v", st.Mode().Perm())
		}
	}
	for _, m := range matches {
		if info, err := os.Stat(m); err != nil || info.Size() == 0 {
			t.Fatalf("rotation %s bad: %v", m, err)
		}
	}
}

// 3: GET /api/v1/audit returns entries newest-first; 401 without a session;
// CSRF enforced on the new POST endpoints (GET needs no CSRF).
func TestAuditEndpointAndAuth(t *testing.T) {
	e := newPhaseCEnv(t, "kid")
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/kid/profiles/one/set", authFull, setVarRequest{Variable: "A", Value: "1"}); rec.Code != http.StatusOK {
		t.Fatalf("first set: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/machines/kid/profiles/two/set", authFull, setVarRequest{Variable: "A", Value: "1"}); rec.Code != http.StatusOK {
		t.Fatalf("second set: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodGet, "/api/v1/audit", authNone, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("audit without session: %d, want 401", rec.Code)
	}
	rec := e.req(t, http.MethodGet, "/api/v1/audit", authFull, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit: %d: %s", rec.Code, rec.Body.String())
	}
	var resp auditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(resp.Entries))
	}
	if resp.Entries[0].Profile != "two" || resp.Entries[1].Profile != "one" {
		t.Fatalf("not newest-first: %+v", resp.Entries)
	}
	// CSRF on the new endpoints.
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/tags"},
		{http.MethodPost, "/api/v1/fanout/delete"},
		{http.MethodPost, "/api/v1/fanout/push-template"},
	} {
		if rec := e.req(t, c.method, c.path, authNoCSRF, map[string]any{}); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s without CSRF: %d, want 403", c.method, c.path, rec.Code)
		}
	}
	if rec := e.req(t, http.MethodGet, "/api/v1/templates", authNone, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("templates without session: %d", rec.Code)
	}
}

// 4: tags round trip; unknown machine 404; too many or invalid tags 400.
func TestTagsRoundTrip(t *testing.T) {
	e := newPhaseCEnv(t, "kid")
	if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
		setTagsRequest{Machine: "kid", Tags: []string{"work", "linux"}}); rec.Code != http.StatusOK {
		t.Fatalf("set tags: %d: %s", rec.Code, rec.Body.String())
	}
	rec := e.req(t, http.MethodGet, "/api/v1/tags", authFull, nil)
	var resp tagsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tags["kid"]) != 2 {
		t.Fatalf("tags %v", resp.Tags)
	}
	// Replacing the set.
	if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
		setTagsRequest{Machine: "kid", Tags: []string{"only"}}); rec.Code != http.StatusOK {
		t.Fatalf("replace tags: %d", rec.Code)
	}
	rec = e.req(t, http.MethodGet, "/api/v1/tags", authFull, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Tags["kid"]) != 1 || resp.Tags["kid"][0] != "only" {
		t.Fatalf("tags after replace %v", resp.Tags)
	}
	// Unknown machine.
	if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
		setTagsRequest{Machine: "ghost", Tags: []string{"x"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown machine: %d, want 404", rec.Code)
	}
	// Too many tags.
	many := []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9"}
	if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
		setTagsRequest{Machine: "kid", Tags: many}); rec.Code != http.StatusBadRequest {
		t.Fatalf("9 tags: %d, want 400", rec.Code)
	}
	// Invalid tag name.
	if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
		setTagsRequest{Machine: "kid", Tags: []string{"bad tag!"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid tag: %d, want 400", rec.Code)
	}
}

// 5: fan-out with an offline machine lists it as skipped while the online
// one succeeds; a read-only machine reports an error; others proceed.
func TestFanoutOfflineAndReadOnly(t *testing.T) {
	e := newPhaseCEnv(t, "kid", "offline:sleepy", "ro:rokid")
	for _, m := range []string{"kid", "sleepy", "rokid"} {
		if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
			setTagsRequest{Machine: m, Tags: []string{"fleet"}}); rec.Code != http.StatusOK {
			t.Fatalf("tags %s: %d", m, rec.Code)
		}
	}
	// The task names the endpoint fanout/use.
	rec := e.req(t, http.MethodPost, "/api/v1/fanout/use", authFull,
		fanoutRequest{Tags: []string{"fleet"}, Profile: "dev", Variable: "API_URL", Value: writeTestValue})
	if rec.Code != http.StatusOK {
		t.Fatalf("fanout: %d: %s", rec.Code, rec.Body.String())
	}
	var resp fanoutResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("results %+v", resp.Results)
	}
	byMachine := map[string]fanoutResult{}
	for _, r := range resp.Results {
		byMachine[r.Machine] = r
	}
	if !byMachine["kid"].OK {
		t.Fatalf("kid result %+v", byMachine["kid"])
	}
	if !byMachine["sleepy"].Skipped || byMachine["sleepy"].Reason != "offline" {
		t.Fatalf("sleepy result %+v", byMachine["sleepy"])
	}
	if byMachine["rokid"].OK || byMachine["rokid"].Skipped || byMachine["rokid"].Error == "" {
		t.Fatalf("rokid result %+v", byMachine["rokid"])
	}
	// The value reached the online rw child, not the others.
	p, err := e.stores["kid"].Get("dev")
	if err != nil || p.Vars["API_URL"] != writeTestValue {
		t.Fatalf("kid store: %v %v", err, p)
	}
	if _, err := e.stores["sleepy"].Get("dev"); err != profile.ErrNotFound {
		t.Fatalf("offline child was written: %v", err)
	}
	if _, err := e.stores["rokid"].Get("dev"); err != profile.ErrNotFound {
		t.Fatalf("read-only child was written: %v", err)
	}
	// The audit file carries one fanout line per machine and never the value.
	raw := e.auditFile(t)
	if strings.Contains(raw, writeTestValue) {
		t.Fatal("audit contains the fan-out value")
	}
	if !strings.Contains(raw, `"op":"fanout.set"`) || !strings.Contains(raw, `"tags":["fleet"]`) {
		t.Fatalf("no fanout audit lines: %s", raw)
	}
	// fanout unset and delete also work end to end.
	if rec := e.req(t, http.MethodPost, "/api/v1/fanout/unset", authFull,
		fanoutRequest{Tags: []string{"fleet"}, Profile: "dev", Variable: "API_URL"}); rec.Code != http.StatusOK {
		t.Fatalf("fanout unset: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodPost, "/api/v1/fanout/delete", authFull,
		fanoutRequest{Tags: []string{"fleet"}, Profile: "dev"}); rec.Code != http.StatusOK {
		t.Fatalf("fanout delete: %d", rec.Code)
	}
	if _, err := e.stores["kid"].Get("dev"); err != profile.ErrNotFound {
		t.Fatalf("profile survived fanout delete: %v", err)
	}
}

// 5b: a profile marked as holding references in inventory is refused per
// machine before its relay (both tagged machines report the refusal).
func TestFanoutSecretRefRefusedPerMachine(t *testing.T) {
	e := newPhaseCEnv(t, "kid", "offline:sleepy")
	for _, m := range []string{"kid", "sleepy"} {
		if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
			setTagsRequest{Machine: m, Tags: []string{"all"}}); rec.Code != http.StatusOK {
			t.Fatalf("tags %s: %d", m, rec.Code)
		}
	}
	// Both machines carry the profile in inventory: the secret-ref check
	// runs per machine BEFORE its relay, so even the offline one is refused
	// here rather than skipped.
	for _, m := range []string{"kid", "sleepy"} {
		if err := e.state.SaveInventory(m, remote.InventoryResult{
			Profiles: []remote.InventoryProfile{{Name: "refs", HasReferences: true}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.req(t, http.MethodPost, "/api/v1/fanout/use", authFull,
		fanoutRequest{Tags: []string{"all"}, Profile: "refs", Variable: "TOKEN", Value: "v"})
	if rec.Code != http.StatusOK {
		t.Fatalf("fanout: %d", rec.Code)
	}
	var resp fanoutResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("results %+v", resp.Results)
	}
	for _, r := range resp.Results {
		if r.OK || r.Skipped || r.Code != remote.CodeSecretProfile {
			t.Fatalf("expected per-machine secret refusal, got %+v", r)
		}
	}
}

// 6: templates store values but never echo them; push-template delivers the
// stored vars to the tagged children's real stores.
func TestTemplatesAndPush(t *testing.T) {
	e := newPhaseCEnv(t, "kid", "offline:sleepy")
	for _, m := range []string{"kid", "sleepy"} {
		if rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull,
			setTagsRequest{Machine: m, Tags: []string{"fleet"}}); rec.Code != http.StatusOK {
			t.Fatalf("tags %s: %d", m, rec.Code)
		}
	}
	rec := e.req(t, http.MethodPut, "/api/v1/templates/devbase", authFull,
		putTemplateRequest{Vars: map[string]string{"API_URL": writeTestValue, "REGION": "eu"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("put template: %d: %s", rec.Code, rec.Body.String())
	}
	// The response never echoes values.
	if strings.Contains(rec.Body.String(), writeTestValue) {
		t.Fatal("put response echoes a value")
	}
	// GET returns names only.
	rec = e.req(t, http.MethodGet, "/api/v1/templates", authFull, nil)
	var resp templatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Templates) != 1 || resp.Templates[0].Name != "devbase" || len(resp.Templates[0].VarNames) != 2 {
		t.Fatalf("templates %+v", resp.Templates)
	}
	if strings.Contains(rec.Body.String(), writeTestValue) {
		t.Fatal("GET templates echoed a value")
	}
	// The stored file holds the values (that is its purpose) at 0600.
	tpath := filepath.Join(e.parent, "templates.json")
	tb, err := os.ReadFile(tpath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tb), writeTestValue) {
		t.Fatal("templates.json does not hold the value")
	}
	info, err := os.Stat(tpath)
	if err != nil {
		t.Fatalf("templates.json stat: %v", err)
	}
	// Windows has no POSIX permission bits (Stat reports 0666 for a normal
	// file), so the owner-only mode is asserted on Unix only.
	if runtime.GOOS != "windows" {
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("templates.json mode %v", info.Mode().Perm())
		}
	}
	// Push to the fleet: the online child's store shows the pushed values.
	rec = e.req(t, http.MethodPost, "/api/v1/fanout/push-template", authFull,
		fanoutRequest{Tags: []string{"fleet"}, Template: "devbase"})
	if rec.Code != http.StatusOK {
		t.Fatalf("push-template: %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), writeTestValue) {
		t.Fatal("push response echoed a value")
	}
	p, err := e.stores["kid"].Get("devbase")
	if err != nil {
		t.Fatalf("kid store: %v", err)
	}
	if p.Vars["API_URL"] != writeTestValue || p.Vars["REGION"] != "eu" {
		t.Fatalf("pushed vars %v", p.Vars)
	}
	// Unknown template 404; delete works; invalid name 400.
	if rec := e.req(t, http.MethodPost, "/api/v1/fanout/push-template", authFull,
		fanoutRequest{Tags: []string{"fleet"}, Template: "ghost"}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown template: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodDelete, "/api/v1/templates/devbase", authFull, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete template: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodDelete, "/api/v1/templates/devbase", authFull, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d", rec.Code)
	}
	if rec := e.req(t, http.MethodPut, "/api/v1/templates/bad%20name!", authFull, putTemplateRequest{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid template name: %d", rec.Code)
	}
}
