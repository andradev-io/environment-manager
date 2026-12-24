package web

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// mergeDEChildText is the child's own read-only refusal text: the panel
// answers and audits the hub's text instead.
const mergeDEChildText = "this child is read-only for its parent"

// newReadOnlyChildEnv is newHostsEnv with a child whose own binding is
// read-only while the hub's record says read-write (the hub lets every write
// through, so the child's CodeReadOnly refusal is what comes back).
func newReadOnlyChildEnv(t *testing.T) *hostsEnv {
	t.Helper()
	webLog, hubLog := &bytes.Buffer{}, &bytes.Buffer{}
	state := remote.NewHubState(t.TempDir())
	hub, err := remote.NewHub(remote.HubConfig{
		State:        state,
		Logger:       log.New(hubLog, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	invSecret, _, err := state.CreateInvite("kid", remote.RoleReadWrite, time.Hour, remote.CapHosts)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := state.Enroll(invSecret, "")
	if err != nil {
		t.Fatal(err)
	}
	childDir := t.TempDir()
	store := &profile.Store{Dir: childDir}
	hostsPath := filepath.Join(childDir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startAgent(t, func(ctx context.Context) {
		runExecutingAgent(ctx, hub.PublicHandler(), cred, remote.Target{
			Store: store, Role: remote.RoleReadOnly, Caps: []string{remote.CapHosts}, HostsFile: hostsPath,
		})
	})
	waitOnline(t, hub, "kid")
	if _, _, err := admin.InitCreds(state.Dir(), admin.DefaultUsername, testPassword); err != nil {
		t.Fatal(err)
	}
	creds, err := admin.LoadCreds(state.Dir())
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(state.Dir()) }, state.Dir(), log.New(webLog, "", 0))
	return &hostsEnv{
		handler: h, hub: hub, state: state, sessMgr: sessMgr, sess: sess,
		webLog: webLog, hubLog: hubLog, childDir: childDir, store: store,
		hosts: hostsPath, secret: creds.TOTPSecret,
	}
}

// TestMergeDEChildReadOnlyRefusal: a child that refuses a write as read-only
// (CodeReadOnly) is answered 403 like the hub's own role refusal, with the
// hub's text, and audited "agent is read-only", for the profile jobs
// (hdlProfileRefusal) and the hosts jobs (hdlChildRefusal) alike. The
// child's own words reach neither the answer nor the audit line.
func TestMergeDEChildReadOnlyRefusal(t *testing.T) {
	e := newReadOnlyChildEnv(t)
	const p = "/api/v1/machines/kid/profiles/dev"
	check := func(what, op string, rec *httptest.ResponseRecorder) {
		t.Helper()
		hdlWant(t, what, rec, http.StatusForbidden)
		if got := hdlErrorText(t, rec); got != remote.ErrAgentReadOnly.Error() {
			t.Fatalf("%s: answered %q, want the hub's text", what, got)
		}
		last := hdlLastEntry(t, e.state.Dir())
		if last.Op != op || last.Result != "error" || last.Error != "agent is read-only" {
			t.Fatalf("%s: audit entry %+v", what, last)
		}
		if strings.Contains(rec.Body.String(), mergeDEChildText) || strings.Contains(hdlAuditRaw(t, e.state.Dir()), mergeDEChildText) {
			t.Fatalf("%s: the child's text reached the answer or the audit log", what)
		}
	}
	check("a put", "profiles.put", hdlDo(t, e.handler, http.MethodPut, p, e.sess, "",
		putProfileRequest{Vars: map[string]string{"API_URL": "https://example.invalid"}}))
	check("a set", "profiles.set", hdlDo(t, e.handler, http.MethodPost, p+"/set", e.sess, "",
		setVarRequest{Variable: "API_URL", Value: "https://example.invalid"}))
	check("an unset", "profiles.unset", hdlDo(t, e.handler, http.MethodPost, p+"/unset", e.sess, "",
		unsetVarRequest{Variable: "API_URL"}))
	check("a delete", "profiles.delete", hdlDo(t, e.handler, http.MethodDelete, p, e.sess, "", nil))
	check("a hosts add", "hosts.add", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", e.sess, "",
		map[string]any{"ip": "10.20.30.40", "hostnames": []string{"ro.local"}, "group": "lab"}))
	if b, err := os.ReadFile(e.hosts); err != nil || string(b) != "127.0.0.1 localhost\n" {
		t.Fatalf("the read-only child's hosts file changed (read error: %v)", err)
	}
}

// TestMergeDERefusalClassifiers pins the classifiers on a child's role
// refusal: both answer 403 read_only with the hub's text and audit the hub's
// reason; a reference refusal keeps the child's words in the profile
// classifier and gets the fixed reason in the hosts one.
func TestMergeDERefusalClassifiers(t *testing.T) {
	ro := remote.Result{Code: remote.CodeReadOnly, Error: mergeDEChildText}
	for name, o := range map[string]relayOutcome{"profile": hdlProfileRefusal(ro), "hosts": hdlChildRefusal(ro)} {
		if o.OK || o.Status != http.StatusForbidden || o.Code != remote.CodeReadOnly || o.Message != remote.ErrAgentReadOnly.Error() || o.Audit != "agent is read-only" {
			t.Fatalf("%s classifier, read-only: %+v", name, o)
		}
	}
	sec := remote.Result{Code: remote.CodeSecretProfile, Error: `profile "dev" cannot be read`}
	if o := hdlProfileRefusal(sec); o.Status != http.StatusBadRequest || o.Code != remote.CodeSecretProfile || o.Message != sec.Error || o.Audit != sec.Error {
		t.Fatalf("profile classifier, references: %+v", o)
	}
	if o := hdlChildRefusal(sec); o.Status != http.StatusBadRequest || o.Message != sec.Error || o.Audit != "profile has secret references or cannot be read" {
		t.Fatalf("hosts classifier, references: %+v", o)
	}
}
