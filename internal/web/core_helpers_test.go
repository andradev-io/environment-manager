package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// coreNotifier captures the webhook events the hub emits (a fake
// webhooks.Notifier for remote.HubConfig).
type coreNotifier struct {
	mu     sync.Mutex
	events []coreEvent
}

type coreEvent struct {
	name   string
	fields map[string]string
}

func (n *coreNotifier) Emit(event string, fields map[string]string) {
	cp := make(map[string]string, len(fields))
	for k, v := range fields {
		cp[k] = v
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, coreEvent{name: event, fields: cp})
}

// coreNamed returns the captured events called name, in order.
func (n *coreNotifier) coreNamed(name string) []coreEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []coreEvent
	for _, e := range n.events {
		if e.name == name {
			out = append(out, e)
		}
	}
	return out
}

// coreLogBuffer is a log sink that concurrent requests may share.
type coreLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *coreLogBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *coreLogBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// coreEnv is the whole web stack (newWebStack) over a real hub in a temp
// folder with admin credentials, a capturing notifier and an authenticated
// session. It never touches a real ENVMGR_HOME.
type coreEnv struct {
	stack    *webStack
	hub      *remote.Hub
	dir      string
	sessMgr  *admin.SessionManager
	sess     *admin.Session
	notifier *coreNotifier
	webLog   *coreLogBuffer
	recovery []string
}

func coreNewEnv(t *testing.T) *coreEnv {
	t.Helper()
	dir := t.TempDir()
	recovery, _, err := admin.InitCreds(dir, admin.DefaultUsername, testPassword)
	if err != nil {
		t.Fatalf("InitCreds: %v", err)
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
		t.Fatalf("NewHub: %v", err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	webLog := &coreLogBuffer{}
	credsLoader := func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }
	stack := newWebStack(hub, sessMgr, credsLoader, dir, log.New(webLog, "", 0))
	return &coreEnv{stack: stack, hub: hub, dir: dir, sessMgr: sessMgr, sess: sess, notifier: notifier, webLog: webLog, recovery: recovery}
}

// coreSecret returns the admin TOTP secret.
func (e *coreEnv) coreSecret(t *testing.T) string {
	t.Helper()
	creds, err := admin.LoadCreds(e.dir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
	return creds.TOTPSecret
}

// coreServe runs r through the whole stack.
func (e *coreEnv) coreServe(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.stack.root.ServeHTTP(rec, r)
	return rec
}

// coreRequest builds a request with body (nil for none) and headers.
func coreRequest(method, path string, body []byte, headers map[string]string) *http.Request {
	var reader io.Reader = http.NoBody
	if body != nil {
		reader = bytes.NewReader(body)
	}
	r := httptest.NewRequest(method, path, reader)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// coreWithSession adds the env session's cookies and CSRF header.
func (e *coreEnv) coreWithSession(r *http.Request) *http.Request {
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: e.sess.ID})
	r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: e.sess.CSRFToken})
	r.Header.Set("X-CSRF-Token", e.sess.CSRFToken)
	return r
}

// coreWithToken adds an Authorization: Bearer header.
func coreWithToken(r *http.Request, tok string) *http.Request {
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}

// coreFrom sets the client address.
func coreFrom(r *http.Request, ip string) *http.Request {
	r.RemoteAddr = ip + ":40000"
	return r
}

// coreJSON marshals v.
func coreJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// coreErrorOf returns the "error" field of a JSON error body.
func coreErrorOf(rec *httptest.ResponseRecorder) string {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Error
}

// coreCreateToken stores a token directly (the store side, without the
// session-only REST endpoint).
func coreCreateToken(t *testing.T, dir, name string, scopes ...string) string {
	t.Helper()
	plain, _, err := admin.CreateToken(dir, name, scopes, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateToken %s: %v", name, err)
	}
	return plain
}

// coreCacheCounts returns the number of keys the idempotency cache holds and
// how many of them are finished (kept responses or markers).
func coreCacheCounts(c *idempotencyCache) (keys, done int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.all.Len()
}

// coreTOTPCodeAt computes the RFC 6238 code of secret at step (the code the
// authenticator app shows during that 30-second step).
func coreTOTPCodeAt(t *testing.T, secret string, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(buf)
	h := mac.Sum(nil)
	off := h[len(h)-1] & 0x0f
	code := binary.BigEndian.Uint32(h[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1000000)
}

// coreWrongTOTP returns a six-digit code that no step of the accepted window
// (now -1, 0, +1, and one more for a step change during the test) matches.
func coreWrongTOTP(t *testing.T, secret string) string {
	t.Helper()
	now := time.Now().Unix() / 30
	valid := map[string]bool{}
	for step := now - 1; step <= now+2; step++ {
		valid[coreTOTPCodeAt(t, secret, step)] = true
	}
	for i := 0; ; i++ {
		c := fmt.Sprintf("%06d", i)
		if !valid[c] {
			return c
		}
	}
}

// coreAgent is an enrolled fake child that executes every job with
// remote.ExecuteJob against its own temp store, counting the jobs it ran.
// When gated, each job waits for a value on gate before it runs.
type coreAgent struct {
	store   *profile.Store
	jobs    atomic.Int64
	gate    chan struct{}
	arrived chan string
}

func coreStartAgent(t *testing.T, e *coreEnv, name string, gated bool) *coreAgent {
	t.Helper()
	invSecret, _, err := e.hub.State().CreateInvite(name, remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	_, cred, err := e.hub.State().Enroll(invSecret, "")
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	a := &coreAgent{store: &profile.Store{Dir: t.TempDir()}, arrived: make(chan string, 64)}
	if gated {
		a.gate = make(chan struct{})
	}
	target := remote.Target{Store: a.store, Role: remote.RoleReadWrite}
	startAgent(t, func(ctx context.Context) { coreRunAgent(ctx, e.hub.PublicHandler(), cred, target, a) })
	waitOnline(t, e.hub, name)
	return a
}

// coreRunAgent is the poll loop of coreAgent (runExecutingAgent plus the
// count and the gate).
func coreRunAgent(ctx context.Context, pub http.Handler, cred string, target remote.Target, a *coreAgent) {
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
		select {
		case a.arrived <- job.Op:
		default:
		}
		if a.gate != nil {
			select {
			case <-a.gate:
			case <-ctx.Done():
				return
			}
		}
		a.jobs.Add(1)
		body, _ := json.Marshal(remote.ExecuteJob(target, job))
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/v1/agent/result/"+job.ID, bytes.NewReader(body))
		req2.Header.Set("Authorization", "Bearer "+cred)
		if resp2, err := cl.Do(req2); err == nil {
			resp2.Body.Close()
		}
	}
}

// coreSourceRoutes lists every "<METHOD> /api/v1/..." pattern registered in
// the package's non-test source with a HandleFunc or Handle call whose
// pattern is a string literal. A call with a computed pattern would hide a
// route from this list, so it fails the test; the recorder's own forwarding
// call is the one exception. The first-run setup patterns (/api/v1/setup and
// below, phase G) are left out: they live on the setup mux, outside
// apiRouteRules; coreSetupSourceRoutes lists them.
func coreSourceRoutes(t *testing.T) []string {
	t.Helper()
	api, _ := coreSourceRoutesSplit(t)
	return api
}

// coreSetupSourceRoutes lists the "<METHOD> /api/v1/setup..." patterns of
// the package's non-test source, found the way coreSourceRoutes finds the
// others.
func coreSetupSourceRoutes(t *testing.T) []string {
	t.Helper()
	_, setup := coreSourceRoutesSplit(t)
	return setup
}

// coreIsSetupPattern reports whether the "<METHOD> /path" pattern is a
// first-run setup route.
func coreIsSetupPattern(p string) bool {
	_, path, _ := strings.Cut(p, " ")
	return path == "/api/v1/setup" || strings.HasPrefix(path, "/api/v1/setup/")
}

// coreSourceRoutesSplit returns the API and the setup patterns of the
// package's non-test source.
func coreSourceRoutesSplit(t *testing.T) (api, setup []string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range f.Decls {
			if coreIsRecorderForward(decl) {
				continue
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if p, ok := coreRouteLiteral(t, fset, n); ok {
					if coreIsSetupPattern(p) {
						setup = append(setup, p)
					} else {
						api = append(api, p)
					}
				}
				return true
			})
		}
	}
	return api, setup
}

// coreIsRecorderForward reports whether decl is routeRecorder.HandleFunc or
// setupRouteRecorder.HandleFunc, which forward whatever pattern they were
// given.
func coreIsRecorderForward(decl ast.Decl) bool {
	fn, ok := decl.(*ast.FuncDecl)
	if !ok || fn.Recv == nil || fn.Name.Name != "HandleFunc" || len(fn.Recv.List) != 1 {
		return false
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && (id.Name == "routeRecorder" || id.Name == "setupRouteRecorder")
}

// coreRouteLiteral returns the API pattern registered by n, when n is a
// HandleFunc/Handle call.
func coreRouteLiteral(t *testing.T, fset *token.FileSet, n ast.Node) (string, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
		return "", false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		t.Errorf("%s: route registered with a computed pattern; the route coverage test cannot see it", fset.Position(call.Pos()))
		return "", false
	}
	p, err := strconv.Unquote(lit.Value)
	if err != nil || !strings.Contains(p, " /api/v1/") {
		return "", false
	}
	return p, true
}

// coreRequestFor builds a request that the given "<METHOD> /path" pattern
// serves, every {wildcard} replaced by a sample value.
func coreRequestFor(pattern string) *http.Request {
	method, path, _ := strings.Cut(pattern, " ")
	segs := strings.Split(path, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			segs[i] = "nosuch"
		}
	}
	return httptest.NewRequest(method, strings.Join(segs, "/"), http.NoBody)
}
