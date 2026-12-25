package web

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Helpers of the C10 hosts, grants and TOTP fix-round tests (c10_cs_*).

// c10csLog is a log sink the hub's goroutines and the handler may share.
type c10csLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *c10csLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *c10csLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// c10csEnv is a parent with admin credentials, an admin session and four
// enrolled machines, in temp folders only:
//   - kid: read-write, hosts and inventory grants, online: it executes every
//     relayed job with remote.ExecuteJob against its own profile store and
//     hosts file;
//   - sleepy: read-write, hosts and inventory grants, never polls (offline);
//   - ro: read-only, hosts grant, offline;
//   - plain: read-write, no grant, offline.
type c10csEnv struct {
	handler http.Handler
	hub     *remote.Hub
	state   *remote.HubState
	parent  string
	sessMgr *admin.SessionManager
	sess    *admin.Session
	secret  string
	store   *profile.Store // kid's profile store (also its envmgr home)
	hosts   string         // kid's hosts file
	webLog  *c10csLog
	hubLog  *c10csLog
}

func newC10csEnv(t *testing.T) *c10csEnv {
	t.Helper()
	state := remote.NewHubState(t.TempDir())
	hubLog, webLog := &c10csLog{}, &c10csLog{}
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
	enroll := func(name string, role remote.Role, caps ...string) string {
		t.Helper()
		inv, _, err := state.CreateInvite(name, role, time.Hour, caps...)
		if err != nil {
			t.Fatal(err)
		}
		_, cred, err := state.Enroll(inv, "")
		if err != nil {
			t.Fatal(err)
		}
		return cred
	}
	kidCaps := []string{remote.CapHosts, remote.CapInventory}
	cred := enroll("kid", remote.RoleReadWrite, kidCaps...)
	enroll("sleepy", remote.RoleReadWrite, remote.CapHosts, remote.CapInventory)
	enroll("ro", remote.RoleReadOnly, remote.CapHosts)
	enroll("plain", remote.RoleReadWrite)

	childDir := t.TempDir()
	store := &profile.Store{Dir: childDir}
	hostsPath := filepath.Join(childDir, "hosts")
	if err := os.WriteFile(hostsPath, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	startAgent(t, func(ctx context.Context) {
		runExecutingAgent(ctx, hub.PublicHandler(), cred, remote.Target{
			Store: store, Role: remote.RoleReadWrite, Caps: kidCaps, HostsFile: hostsPath,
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
	return &c10csEnv{
		handler: h, hub: hub, state: state, parent: state.Dir(), sessMgr: sessMgr, sess: sess,
		secret: creds.TOTPSecret, store: store, hosts: hostsPath, webLog: webLog, hubLog: hubLog,
	}
}

// code returns the TOTP code of the current 30-second step.
func (e *c10csEnv) code(t *testing.T) string {
	t.Helper()
	c, _ := totpCode(t, e.secret)
	return c
}

// hostsText returns kid's hosts file.
func (e *c10csEnv) hostsText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.hosts)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// auditCount returns the number of audit lines written so far.
func (e *c10csEnv) auditCount(t *testing.T) int {
	t.Helper()
	return len(hdlAuditEntries(t, e.parent))
}

// c10csWant fails unless rec has status and, when want is not "", the JSON
// error text want.
func c10csWant(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	hdlWant(t, what, rec, status)
	if want == "" {
		return
	}
	if got := hdlErrorText(t, rec); got != want {
		t.Fatalf("%s: error %q, want %q", what, got, want)
	}
}

// c10csNoAuditSince fails when audit lines were written after the first
// before of them.
func (e *c10csEnv) c10csNoAuditSince(t *testing.T, what string, before int) {
	t.Helper()
	if entries := hdlAuditEntries(t, e.parent); len(entries) != before {
		t.Fatalf("%s: %d audit lines written: %+v", what, len(entries)-before, entries[before:])
	}
}

// c10csCriticalRefusal is the text a child answers a hosts add of names
// with when one of them is critical: its own words, from remote.ExecuteJob
// on a scratch hosts file, so the hub's early refusal can be compared with
// them.
func c10csCriticalRefusal(t *testing.T, names []string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts")
	if err := os.WriteFile(path, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := remote.ExecuteJob(remote.Target{Store: &profile.Store{Dir: dir}, Role: remote.RoleReadWrite, Caps: []string{remote.CapHosts}, HostsFile: path},
		remote.Job{Op: remote.OpHostsAdd, Args: remote.JobArgs{IP: "10.0.0.9", Hostnames: names, Group: "lab"}})
	if res.OK || res.Error == "" {
		t.Fatalf("the child took the names %q: %+v", names, res)
	}
	return res.Error
}
