package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Phase G test group 9, admin id: every session and token carries the admin
// id of the creds it was made under, and withAuth refuses any whose id
// differs from the current file's (fail closed).

// gBindEnv builds a coreEnv whose stack checks the admin id like production
// (newWebStackWithSetup with admin.CurrentAdminID bound to the dir); setup
// is passed through (nil: admin present, no setup).
func gBindEnv(t *testing.T, setup func(dir string) *admin.Setup) (*coreEnv, *admin.AdminCreds) {
	t.Helper()
	dir := t.TempDir()
	recovery, creds, err := admin.InitCreds(dir, gUser, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	notifier := &coreNotifier{}
	hub, err := remote.NewHub(remote.HubConfig{
		State:        remote.NewHubState(dir),
		Logger:       log.New(io.Discard, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
		Notifier:     notifier,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.CreateFor(creds.Username, creds.AdminID)
	if err != nil {
		t.Fatal(err)
	}
	webLog := &coreLogBuffer{}
	var s *admin.Setup
	if setup != nil {
		s = setup(dir)
	}
	stack := gStack(hub, sessMgr, dir, webLog, s)
	return &coreEnv{stack: stack, hub: hub, dir: dir, sessMgr: sessMgr, sess: sess, notifier: notifier, webLog: webLog, recovery: recovery}, creds
}

func gStack(hub *remote.Hub, sessMgr *admin.SessionManager, dir string, webLog *coreLogBuffer, setup *admin.Setup) *webStack {
	return newWebStackWithSetup(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }, dir,
		log.New(webLog, "", 0), setup, func() (string, error) { return admin.CurrentAdminID(dir) })
}

// gGet reads the machine list as the session sess or the bearer tok.
func gGet(e *coreEnv, sess *admin.Session, tok string) *httptest.ResponseRecorder {
	r := coreFrom(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil), "10.6.0.1")
	if sess != nil {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	}
	if tok != "" {
		coreWithToken(r, tok)
	}
	return e.coreServe(r)
}

func gWantOK(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", what, rec.Code, rec.Body.String())
	}
}

func gWantRefused(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusUnauthorized || coreErrorOf(rec) != "unauthenticated" {
		t.Fatalf("%s: %d %s, want 401 unauthenticated", what, rec.Code, rec.Body.String())
	}
}

// gWantSessionEnded checks that the refused session was destroyed and its
// cookies cleared.
func gWantSessionEnded(t *testing.T, e *coreEnv, sess *admin.Session, rec *httptest.ResponseRecorder) {
	t.Helper()
	if _, err := e.sessMgr.Validate(sess.ID); err == nil {
		t.Fatal("the refused session still exists")
	}
	cleared := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("the session cookie was not cleared")
	}
}

func TestGBindingSessionAndTokenOfAnotherAdmin(t *testing.T) {
	replaceWays := map[string]func(t *testing.T, dir string){
		"admin init --force": func(t *testing.T, dir string) {
			if _, _, err := admin.ReinitCreds(dir, gUser, testPassword, false); err != nil {
				t.Fatal(err)
			}
		},
		"removal then a new admin": func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "admin-creds.json")); err != nil {
				t.Fatal(err)
			}
			if _, _, err := admin.InitCreds(dir, gUser, testPassword); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, replace := range replaceWays {
		t.Run(name, func(t *testing.T) {
			e, _ := gBindEnv(t, nil)
			tok := hdlNewToken(t, e.dir, "ci", "read")
			// An unchanged file keeps both working, request after request.
			for i := 0; i < 3; i++ {
				gWantOK(t, "session", gGet(e, e.sess, ""))
				gWantOK(t, "token", gGet(e, nil, tok))
			}
			replace(t, e.dir)
			// More refusals than the bearer guard allows failures: a
			// mismatched token is not counted as a guess.
			for i := 0; i < 12; i++ {
				gWantRefused(t, "earlier admin's token", gGet(e, nil, tok))
			}
			rec := gGet(e, e.sess, "")
			gWantRefused(t, "earlier admin's session", rec)
			gWantSessionEnded(t, e, e.sess, rec)
			// A simulated restart: a new stack over the same dir.
			restarted := *e
			restarted.sessMgr = admin.NewSessionManager()
			restarted.stack = gStack(e.hub, restarted.sessMgr, e.dir, e.webLog, nil)
			gWantRefused(t, "token after a restart", gGet(&restarted, nil, tok))
			// The new admin's own session and token work.
			cur, _ := admin.LoadCreds(e.dir)
			ns, _ := e.sessMgr.CreateFor(cur.Username, cur.AdminID)
			gWantOK(t, "new admin's session", gGet(e, ns, ""))
			gWantOK(t, "new admin's token", gGet(e, nil, hdlNewToken(t, e.dir, "ci2", "read")))
		})
	}
}

func TestGBindingKeepAdminIDKeepsThemWorking(t *testing.T) {
	e, _ := gBindEnv(t, nil)
	tok := hdlNewToken(t, e.dir, "ci", "read")
	if _, _, err := admin.ReinitCreds(e.dir, gUser, "a-new-password-1", true); err != nil {
		t.Fatal(err)
	}
	gWantOK(t, "session", gGet(e, e.sess, ""))
	gWantOK(t, "token", gGet(e, nil, tok))
}

func TestGBindingFailsClosed(t *testing.T) {
	for name, breakIt := range map[string]func(dir string) error{
		"removed": func(dir string) error { return os.Remove(filepath.Join(dir, "admin-creds.json")) },
		"undecodable": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "admin-creds.json"), []byte("{"), 0o600)
		},
		"a directory": func(dir string) error {
			p := filepath.Join(dir, "admin-creds.json")
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Mkdir(p, 0o700)
		},
		"no admin id": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "admin-creds.json"), []byte(`{"username":"vini","passwordHash":"x"}`), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := gBindEnv(t, nil)
			tok := hdlNewToken(t, e.dir, "ci", "read")
			if err := breakIt(e.dir); err != nil {
				t.Fatal(err)
			}
			gWantRefused(t, "token", gGet(e, nil, tok))
			gWantRefused(t, "session", gGet(e, e.sess, ""))
		})
	}
}

// A token made while no creds file existed (no admin id) never works, also
// once an admin exists; a session without an admin id neither.
func TestGBindingUnboundTokenAndSession(t *testing.T) {
	e, _ := gBindEnv(t, nil)
	if err := os.Remove(filepath.Join(e.dir, "admin-creds.json")); err != nil {
		t.Fatal(err)
	}
	early := hdlNewToken(t, e.dir, "early", "read")
	if _, _, err := admin.InitCreds(e.dir, gUser, testPassword); err != nil {
		t.Fatal(err)
	}
	gWantRefused(t, "unbound token", gGet(e, nil, early))
	legacy, _ := e.sessMgr.Create()
	gWantRefused(t, "session without an admin id", gGet(e, legacy, ""))
}

// The login under the check makes a session bound to the current admin.
func TestGBindingLoginMakesABoundSession(t *testing.T) {
	e, creds := gBindEnv(t, nil)
	code := coreTOTPCodeAt(t, creds.TOTPSecret, time.Now().Unix()/30)
	rec := e.coreLogin(t, "10.6.1.1", map[string]string{"username": gUser, "password": testPassword, "totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	sess := gSessionOf(t, e, rec)
	if sess.AdminID != creds.AdminID {
		t.Fatalf("session admin id %q, want %q", sess.AdminID, creds.AdminID)
	}
	gWantOK(t, "logged-in session", gGet(e, sess, ""))
}

// Production stack: newWebStackWithSetup with a real Setup and
// admin.CurrentAdminID over a real creds file: login, a profile write
// through a fake child, a token read, the session probe and an idempotent
// replay all work; after ReinitCreds(..., false) the old session and token
// are refused.
func TestGProductionStackRun(t *testing.T) {
	e, creds := gBindEnv(t, func(dir string) *admin.Setup {
		s, err := admin.NewSetup(admin.SetupOptions{Dir: dir, Enabled: true, Loopback: true})
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
	agent := coreStartAgent(t, e, "kid", false)
	code := coreTOTPCodeAt(t, creds.TOTPSecret, time.Now().Unix()/30)
	login := e.coreLogin(t, "10.6.2.1", map[string]string{"username": gUser, "password": testPassword, "totpCode": code})
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	sess := gSessionOf(t, e, login)
	write := func() *httptest.ResponseRecorder {
		r := coreRequest(http.MethodPut, corePutPath, coreJSON(t, putProfileRequest{Vars: map[string]string{"A": "1"}}), map[string]string{idempotencyKeyHeader: "G-RUN-1"})
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
		r.Header.Set("X-CSRF-Token", sess.CSRFToken)
		return e.coreServe(coreFrom(r, "10.6.2.1"))
	}
	first := write()
	if first.Code != http.StatusOK {
		t.Fatalf("write: %d %s", first.Code, first.Body.String())
	}
	replay := write()
	if replay.Code != http.StatusOK || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	if n := agent.jobs.Load(); n != 1 {
		t.Fatalf("the child ran %d jobs, want 1 (the replay must not relay)", n)
	}
	tok := hdlNewToken(t, e.dir, "reader", "read")
	gWantOK(t, "token read", gGet(e, nil, tok))
	probe := coreRequest(http.MethodGet, "/api/v1/session", nil, nil)
	probe.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	if rec := e.coreServe(probe); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"vini"`) {
		t.Fatalf("probe: %d %s", rec.Code, rec.Body.String())
	}
	if _, _, err := admin.ReinitCreds(e.dir, gUser, testPassword, false); err != nil {
		t.Fatal(err)
	}
	gWantRefused(t, "old token", gGet(e, nil, tok))
	gWantRefused(t, "old session", gGet(e, sess, ""))
}

// No handler path records an audit entry without naming its caller: every
// call of record outside hdlAudit passes a literal that sets Who.
func TestGAuditRecordAlwaysNamesTheCaller(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				return true
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "record" || len(call.Args) != 1 {
					return true
				}
				if fn.Name.Name == "hdlAudit" {
					return true // sets e.Who = requestActor(r) first
				}
				lit, ok := call.Args[0].(*ast.CompositeLit)
				if !ok || !gLitSetsWho(lit) {
					t.Errorf("%s: %s calls record without naming who", fset.Position(call.Pos()), fn.Name.Name)
				}
				return true
			})
			return false
		})
	}
}

func gLitSetsWho(lit *ast.CompositeLit) bool {
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Who" {
				return true
			}
		}
	}
	return false
}
