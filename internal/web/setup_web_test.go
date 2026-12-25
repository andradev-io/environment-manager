package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
	"golang.org/x/crypto/bcrypt"
)

// Test group 9 (first-run setup), the web side: the routes, the gate, the
// page gate and the security headers, on stacks built with
// newWebStackWithSetup over a temporary parent dir. Nothing listens: every
// request goes through the handler in memory.

const (
	setupHost     = "hub.lan:7780"
	setupOrigin   = "https://" + setupHost
	setupPassword = "correct horse battery"
)

// setupWebClock is an injected clock that starts at the real time, so a TOTP
// code computed on it is also valid for a real login.
type setupWebClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *setupWebClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *setupWebClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type setupWebEnv struct {
	dir      string
	clock    *setupWebClock
	setup    *admin.Setup
	stack    *webStack
	hub      *remote.Hub
	sessMgr  *admin.SessionManager
	notifier *coreNotifier
	webLog   *coreLogBuffer
	code     string
}

// newSetupWebEnv builds a stack with a real Setup (setup on unless off) over
// dir ("" for a new temp dir), and takes the code.
func newSetupWebEnv(t *testing.T, dir string, enabled bool) *setupWebEnv {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	e := &setupWebEnv{dir: dir, clock: &setupWebClock{t: time.Now()}, notifier: &coreNotifier{}, webLog: &coreLogBuffer{}}
	hub, err := remote.NewHub(remote.HubConfig{State: remote.NewHubState(dir), Logger: log.New(io.Discard, "", 0), Notifier: e.notifier,
		PollTimeout: 300 * time.Millisecond, RelayTimeout: 5 * time.Second, OfflineAfter: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	e.hub = hub
	e.sessMgr = admin.NewSessionManager()
	setup, err := admin.NewSetup(admin.SetupOptions{Dir: dir, Enabled: enabled, Loopback: false, Now: e.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	logger := log.New(e.webLog, "", 0)
	setup.SetLogger(logger)
	e.setup = setup
	e.code, _ = setup.TakeCode()
	credsLoader := func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }
	adminID := func() (string, error) { return admin.CurrentAdminID(dir) }
	e.stack = newWebStackWithSetup(hub, e.sessMgr, credsLoader, dir, logger, setup, adminID)
	return e
}

// setupClient is one browser: its cookies, its IP, and the Origin it sends.
type setupClient struct {
	e       *setupWebEnv
	ip      string
	origin  string
	cookies map[string]string
}

func (e *setupWebEnv) client(ip string) *setupClient {
	return &setupClient{e: e, ip: ip, origin: setupOrigin, cookies: map[string]string{}}
}

// req builds a request as this browser sends it: JSON body for a POST, the
// Origin, the cookies and the setup CSRF header.
func (c *setupClient) req(method, path string, body any) *http.Request {
	var reader io.Reader = http.NoBody
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	default:
		js, _ := json.Marshal(b)
		reader = bytes.NewReader(js)
	}
	r := httptest.NewRequest(method, "https://"+setupHost+path, reader)
	r.RemoteAddr = c.ip + ":40000"
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if tok := c.cookies[setupCSRFCookieName]; tok != "" {
			r.Header.Set("X-CSRF-Token", tok)
		}
	}
	for name, v := range c.cookies {
		if name == setupCookieName && !isSetupAPIPath(path) {
			continue // Path=/api/v1/setup
		}
		r.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	return r
}

// send serves r and keeps the cookies the answer sets or clears.
func (c *setupClient) send(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c.e.stack.top.ServeHTTP(rec, r)
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge < 0 {
			delete(c.cookies, ck.Name)
		} else {
			c.cookies[ck.Name] = ck.Value
		}
	}
	return rec
}

func (c *setupClient) do(method, path string, body any) *httptest.ResponseRecorder {
	return c.send(c.req(method, path, body))
}

func setupBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("answer %d %q is not JSON: %v", rec.Code, rec.Body.String(), err)
	}
	return m
}

func setupCodeOf(rec *httptest.ResponseRecorder) string {
	var b struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	return b.Code
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || setupCodeOf(rec) != code {
		t.Fatalf("got %d %s, want %d code %q", rec.Code, rec.Body.String(), status, code)
	}
}

// totpView is route 4's answer.
type totpView struct {
	Stage      string `json:"stage"`
	Username   string `json:"username"`
	TOTPSecret string `json:"totpSecret"`
	OTPAuthURI string `json:"otpauthURI"`
	QR         struct {
		Size int      `json:"size"`
		Rows []string `json:"rows"`
	} `json:"qr"`
}

func (c *setupClient) start(t *testing.T) {
	t.Helper()
	rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": c.e.code})
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
}

func (c *setupClient) account(t *testing.T, user string) totpView {
	t.Helper()
	rec := c.do(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": user, "password": setupPassword})
	if rec.Code != http.StatusOK {
		t.Fatalf("account: %d %s", rec.Code, rec.Body.String())
	}
	var v totpView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (c *setupClient) verify(t *testing.T, secret string) []string {
	t.Helper()
	code := coreTOTPCodeAt(t, secret, c.e.clock.now().Unix()/30)
	rec := c.do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": code})
	if rec.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body.String())
	}
	var b struct {
		Stage         string   `json:"stage"`
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	if b.Stage != "codes" || len(b.RecoveryCodes) != 10 {
		t.Fatalf("verify answer %s", rec.Body.String())
	}
	return b.RecoveryCodes
}

// toCodes drives a new session to the codes stage.
func (c *setupClient) toCodes(t *testing.T, user string) (totpView, []string) {
	t.Helper()
	c.start(t)
	v := c.account(t, user)
	return v, c.verify(t, v.TOTPSecret)
}

func (c *setupClient) finish(saved bool) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, "/api/v1/setup/finish", map[string]bool{"savedRecoveryCodes": saved})
}

// credsFiles lists the admin-creds files of dir (the file and any temp),
// not the lock file.
func credsFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, en := range entries {
		// admin-creds.lock is the creds lock every write takes; it stays by
		// design (internal/filelock never removes a lock file), so it is no
		// sign of a write. The file itself and any temp file left behind
		// (admin-creds.json.<hex>.tmp) are.
		if en.Name() == "admin-creds.lock" {
			continue
		}
		if strings.HasPrefix(en.Name(), "admin-creds") {
			out = append(out, en.Name())
		}
	}
	return out
}

func checkSecurityHeaders(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	for k, v := range map[string]string{
		"Content-Security-Policy": "frame-ancestors 'none'",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
	} {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s (%d): %s %q, want %q", what, rec.Code, k, got, v)
		}
	}
}

// concretePath turns a route pattern into a request: "{x}" segments become
// "x".
func concretePath(pattern string) (string, string) {
	method, path, _ := strings.Cut(pattern, " ")
	return method, regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "x")
}

// ---- the gate ----

// While no admin exists every API route answers 503 setup_required before
// authentication: with a session cookie, with an API token written before,
// with an Idempotency-Key, and login and the session probe too.
func TestSetupGateRefusesTheAPIWithoutAnAdmin(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	tok := coreCreateToken(t, e.dir, "ci", "read", "profiles:write", "hosts:write", "webhooks:admin", "dotfiles:write", "packages:request")
	sess, err := e.sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	for pattern := range apiRouteRules {
		method, path := concretePath(pattern)
		for name, decorate := range map[string]func(*http.Request){
			"session": func(r *http.Request) {
				r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
				r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: sess.CSRFToken})
				r.Header.Set("X-CSRF-Token", sess.CSRFToken)
			},
			"token": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) },
			"idempotency": func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+tok)
				r.Header.Set(idempotencyKeyHeader, "k1")
			},
			"nothing": func(*http.Request) {},
		} {
			r := httptest.NewRequest(method, "https://"+setupHost+path, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			decorate(r)
			rec := httptest.NewRecorder()
			e.stack.top.ServeHTTP(rec, r)
			if rec.Code != http.StatusServiceUnavailable || setupCodeOf(rec) != "setup_required" || coreErrorOf(rec) != "admin setup required" {
				t.Errorf("%s with %s: %d %s", pattern, name, rec.Code, rec.Body.String())
			}
		}
	}
	keys, _ := coreCacheCounts(e.stack.idem)
	if keys != 0 {
		t.Errorf("the idempotency cache holds %d keys", keys)
	}
}

// Once an admin exists (written by another goroutine between two requests,
// no restart) every setup path answers 404 to every method, GET /setup
// answers 404, and the other routes work as before.
func TestSetupGateClosesWhenAnAdminAppears(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.start(t)
	if rec := c.do(http.MethodGet, "/", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("page before the admin: %d", rec.Code)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := admin.InitCreds(e.dir, "vini", testPassword)
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	paths := append([]string{"/api/v1/setup/nope"}, func() []string {
		var out []string
		for _, p := range setupRoutesWant {
			_, path := concretePath(p)
			out = append(out, path)
		}
		return out
	}()...)
	for _, path := range paths {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			rec := c.do(method, path, []byte(`{"code":"x"}`))
			if rec.Code != http.StatusNotFound || coreErrorOf(rec) != "not found" {
				t.Errorf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
			}
			checkSecurityHeaders(t, method+" "+path, rec)
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: Cache-Control %q", method, path, rec.Header().Get("Cache-Control"))
			}
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := c.do(method, "/setup", nil)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Not found") {
			t.Errorf("%s /setup: %d %q", method, rec.Code, rec.Body.String())
		}
		checkSecurityHeaders(t, "/setup", rec)
	}
	// The rest works: pages and a session's API calls.
	if rec := c.do(http.MethodGet, "/", nil); rec.Code != http.StatusOK {
		t.Errorf("page after the admin: %d", rec.Code)
	}
	creds, err := admin.LoadCreds(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.sessMgr.CreateFor(creds.Username, creds.AdminID)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "https://"+setupHost+"/api/v1/machines", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
	rec := httptest.NewRecorder()
	e.stack.top.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("machines after the admin: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(e.webLog.String(), "admin setup: admin credentials found on disk") {
		t.Errorf("log:\n%s", e.webLog.String())
	}
}

// An empty, corrupt or directory admin-creds.json keeps setup closed (and on
// Unix an unreadable one): presence is the path.
func TestSetupGateBrokenCredsFileKeepsSetupClosed(t *testing.T) {
	cases := map[string]func(p string) error{
		"empty":     func(p string) error { return os.WriteFile(p, nil, 0o600) },
		"corrupt":   func(p string) error { return os.WriteFile(p, []byte("{"), 0o600) },
		"directory": func(p string) error { return os.Mkdir(p, 0o700) },
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		cases["unreadable"] = func(p string) error { return os.WriteFile(p, []byte("{}"), 0o000) }
	}
	for name, make := range cases {
		dir := t.TempDir()
		if err := make(filepath.Join(dir, "admin-creds.json")); err != nil {
			t.Fatal(err)
		}
		e := newSetupWebEnv(t, dir, true)
		if e.code != "" {
			t.Errorf("%s: a code was made", name)
		}
		c := e.client("10.0.0.1")
		if rec := c.do(http.MethodGet, "/api/v1/setup", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: GET setup %d", name, rec.Code)
		}
		if rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "x"}); rec.Code != http.StatusNotFound {
			t.Errorf("%s: start %d", name, rec.Code)
		}
		if rec := c.do(http.MethodGet, "/api/v1/machines", nil); rec.Code == http.StatusServiceUnavailable {
			t.Errorf("%s: the API answers setup_required", name)
		}
	}
}

// Removing the file while the hub runs gives "expired", never "open"; the
// API answers setup_required again.
func TestSetupGateFileRemovedGivesExpired(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	if _, _, err := admin.InitCreds(e.dir, "vini", testPassword); err != nil {
		t.Fatal(err)
	}
	if rec := c.do(http.MethodGet, "/api/v1/setup", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("with the admin: %d", rec.Code)
	}
	if err := os.Remove(filepath.Join(e.dir, "admin-creds.json")); err != nil {
		t.Fatal(err)
	}
	rec := c.do(http.MethodGet, "/api/v1/setup", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"state\":\"expired\"}\n" {
		t.Errorf("after removal: %d %q", rec.Code, rec.Body.String())
	}
	expectStatus(t, c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code}), http.StatusGone, "setup_expired")
	expectStatus(t, c.do(http.MethodGet, "/api/v1/machines", nil), http.StatusServiceUnavailable, "setup_required")
	if !strings.Contains(e.webLog.String(), "admin setup: admin credentials removed; all panel sessions ended") {
		t.Errorf("log:\n%s", e.webLog.String())
	}
}

// A stack built with newWebStack (nil Setup, no admin-id check) and no creds
// file behaves as before G4: no 503, no redirect, setup paths 404.
func TestSetupNilSetupBehavesAsBefore(t *testing.T) {
	dir := t.TempDir()
	sessMgr := admin.NewSessionManager()
	sess, _ := sessMgr.Create()
	stack := newWebStack(nil, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }, dir, log.New(io.Discard, "", 0))
	serve := func(method, path string, withSession bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://"+setupHost+path, nil)
		if withSession {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess.ID})
		}
		rec := httptest.NewRecorder()
		stack.top.ServeHTTP(rec, r)
		return rec
	}
	if rec := serve(http.MethodGet, "/api/v1/session", true); rec.Code != http.StatusOK {
		t.Errorf("session probe: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(http.MethodGet, "/api/v1/session", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("session probe without a session: %d", rec.Code)
	}
	if rec := serve(http.MethodGet, "/", false); rec.Code != http.StatusOK {
		t.Errorf("page: %d", rec.Code)
	}
	for _, p := range []string{"/api/v1/setup", "/api/v1/setup/start"} {
		if rec := serve(http.MethodGet, p, false); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	if rec := serve(http.MethodGet, "/setup", false); rec.Code != http.StatusNotFound {
		t.Errorf("/setup: %d", rec.Code)
	}
}

// Page routes redirect 303 to /setup while no admin exists; /setup and the
// embedded assets are served; /v1/ and /admin/ answer 404 before and after
// setup. Every answer carries the security headers.
func TestSetupPageGateAndSecurityHeaders(t *testing.T) {
	prev := panelFiles
	panelFiles = func() fs.FS {
		return fstest.MapFS{"assets/app.js": {Data: []byte("x")}, "favicon.svg": {Data: []byte("x")}}
	}
	t.Cleanup(func() { panelFiles = prev })
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	for _, p := range []string{"/", "/machines", "/login", "/index.html"} {
		rec := c.do(http.MethodGet, p, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/setup" {
			t.Errorf("%s: %d Location %q", p, rec.Code, rec.Header().Get("Location"))
		}
		checkSecurityHeaders(t, p, rec)
	}
	for _, p := range []string{"/setup", "/assets/app.js", "/favicon.svg"} {
		if rec := c.do(http.MethodGet, p, nil); rec.Code != http.StatusOK {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	rec := c.do(http.MethodGet, "/api/v1/setup", nil)
	checkSecurityHeaders(t, "GET /api/v1/setup", rec)
	rec = c.do(http.MethodGet, "/api/v1/machines", nil)
	checkSecurityHeaders(t, "503", rec)
	for _, p := range []string{"/v1/agent/poll", "/admin/v1/agents"} {
		rec := c.do(http.MethodGet, p, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s before setup: %d", p, rec.Code)
		}
		checkSecurityHeaders(t, p, rec)
	}
	if _, _, err := admin.InitCreds(e.dir, "vini", testPassword); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/v1/agent/poll", "/admin/v1/agents"} {
		rec := c.do(http.MethodGet, p, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s after setup: %d", p, rec.Code)
		}
		checkSecurityHeaders(t, p, rec)
	}
	rec = c.do(http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK {
		t.Errorf("/ after setup: %d", rec.Code)
	}
	checkSecurityHeaders(t, "200 page", rec)
}

// Under --no-setup: GET answers {"state":"off"}, every other setup route 410
// setup_off, the API 503, and no code exists.
func TestSetupOffRoutes(t *testing.T) {
	e := newSetupWebEnv(t, "", false)
	if e.code != "" {
		t.Fatal("a code was made with --no-setup")
	}
	c := e.client("10.0.0.1")
	rec := c.do(http.MethodGet, "/api/v1/setup", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"state\":\"off\"}\n" {
		t.Errorf("GET setup: %d %q", rec.Code, rec.Body.String())
	}
	for _, p := range []string{"start", "account", "verify", "codes", "finish", "cancel"} {
		rec := c.do(http.MethodPost, "/api/v1/setup/"+p, []byte("{}"))
		expectStatus(t, rec, http.StatusGone, "setup_off")
		if !strings.Contains(coreErrorOf(rec), "envmgr parent admin init") {
			t.Errorf("%s: text %q", p, coreErrorOf(rec))
		}
	}
	expectStatus(t, c.do(http.MethodGet, "/api/v1/setup/totp", nil), http.StatusGone, "setup_off")
	expectStatus(t, c.do(http.MethodGet, "/api/v1/profiles", nil), http.StatusServiceUnavailable, "setup_required")
}

// ---- start ----

func TestSetupStartRefusalsAndCounting(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.7")
	// Refusals that never count.
	r := c.req(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "x"})
	r.Header.Set("Content-Type", "text/plain")
	if rec := c.send(r); rec.Code != http.StatusUnsupportedMediaType || coreErrorOf(rec) != "expected application/json" {
		t.Errorf("text/plain: %d %s", rec.Code, rec.Body.String())
	}
	for _, o := range []string{"https://evil.example", "http://" + setupHost, "https://hub.lan:7781", "https://hub.lan", "null"} {
		r := c.req(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "x"})
		r.Header.Set("Origin", o)
		if rec := c.send(r); rec.Code != http.StatusForbidden || coreErrorOf(rec) != "cross-origin request refused" {
			t.Errorf("Origin %q: %d %s", o, rec.Code, rec.Body.String())
		}
	}
	big := append([]byte(`{"code":"`), bytes.Repeat([]byte("a"), maxAPIBodyBytes)...)
	big = append(big, '"', '}')
	if rec := c.do(http.MethodPost, "/api/v1/setup/start", big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("over 1 MiB: %d", rec.Code)
	}
	for _, b := range []string{`{"code":"x","extra":1}`, `{"code":"x"} {}`, `[]`, `nope`} {
		rec := c.do(http.MethodPost, "/api/v1/setup/start", []byte(b))
		if rec.Code != http.StatusBadRequest || coreErrorOf(rec) != "invalid request body" || strings.Contains(rec.Body.String(), "extra") {
			t.Errorf("body %s: %d %s", b, rec.Code, rec.Body.String())
		}
	}
	// Every wrong code answers the same.
	oneOff := []byte(e.code)
	if oneOff[0] == 'a' {
		oneOff[0] = 'b'
	} else {
		oneOff[0] = 'a'
	}
	var bodies []string
	for _, b := range []string{`{}`, `{"code":""}`, `{"code":"zz!"}`, `{"code":"` + string(oneOff) + `"}`, `{"code":"` + strings.ToUpper(string(oneOff)) + `"}`} {
		rec := c.do(http.MethodPost, "/api/v1/setup/start", []byte(b))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %s: %d %s", b, rec.Code, rec.Body.String())
		}
		bodies = append(bodies, rec.Body.String())
	}
	for _, b := range bodies {
		if b != bodies[0] || b != "{\"error\":\"invalid setup code\"}\n" {
			t.Errorf("wrong-code answers differ: %q", bodies)
			break
		}
	}
	// That was 5 counted: the 6th is locked.
	rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code})
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(coreErrorOf(rec), "envmgr parent admin init") {
		t.Errorf("6th: %d Retry-After %q %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Pragma") != "no-cache" {
		t.Errorf("no-store missing on 429")
	}
}

// 50 parallel wrong starts from one IP through the routes: 5 counted 401s
// and 45 429s; another IP still gets 401.
func TestSetupStartParallelWrongCodesFromOneIP(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	var mu sync.Mutex
	counts := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := e.client("10.0.0.50")
			rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "aaaa-bbbb-cccc-dddd-eeee-ffff"})
			if rec.Code == http.StatusTooManyRequests && rec.Header().Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
			mu.Lock()
			counts[rec.Code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if counts[http.StatusUnauthorized] != 5 || counts[http.StatusTooManyRequests] != 45 || len(counts) != 2 {
		t.Errorf("answers %v, want 5 x 401 and 45 x 429", counts)
	}
	if rec := e.client("10.0.0.51").do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "x"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("another IP: %d", rec.Code)
	}
}

// 100 parallel wrong starts from 100 IPs: exactly 20 counted, then 410
// setup_disabled, also for the right code; the text names admin init.
func TestSetupStartDisabledAfterTwenty(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	var mu sync.Mutex
	counts := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := e.client(fmt.Sprintf("10.9.0.%d", i))
			rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "nope"})
			mu.Lock()
			counts[rec.Code]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if counts[http.StatusUnauthorized] != 20 || counts[http.StatusGone] != 80 {
		t.Errorf("answers %v, want 20 x 401 and 80 x 410", counts)
	}
	rec := e.client("10.8.0.1").do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code})
	expectStatus(t, rec, http.StatusGone, "setup_disabled")
	if !strings.Contains(coreErrorOf(rec), "envmgr parent admin init") {
		t.Errorf("text %q", coreErrorOf(rec))
	}
	if r := e.client("10.8.0.1").do(http.MethodGet, "/api/v1/setup", nil); r.Body.String() != "{\"state\":\"disabled\"}\n" {
		t.Errorf("state %q", r.Body.String())
	}
}

// After the code's 30 minutes a right code answers 410 setup_expired while
// another session lives; its holder still sees "open" with its stage, every
// other caller "expired" without expiresAt.
func TestSetupStartExpiredWhileASessionLives(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	holder := e.client("10.0.0.1")
	rec := holder.do(http.MethodGet, "/api/v1/setup", nil)
	m := setupBody(t, rec)
	if m["state"] != "open" || m["stage"] != "code" || m["expiresAt"] == nil || m["loopback"] != false {
		t.Errorf("open state %v", m)
	}
	e.clock.advance(5 * time.Minute)
	holder.start(t)
	for i := 0; i < 2; i++ {
		e.clock.advance(10 * time.Minute)
		if r := holder.do(http.MethodGet, "/api/v1/setup", nil); setupBody(t, r)["stage"] != "account" {
			t.Fatalf("holder's stage %s", r.Body.String())
		}
	}
	e.clock.advance(6 * time.Minute) // 31 minutes after the code was made
	other := e.client("10.0.0.2")
	rec = other.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code})
	expectStatus(t, rec, http.StatusGone, "setup_expired")
	if !strings.Contains(coreErrorOf(rec), "envmgr parent admin init") {
		t.Errorf("text %q", coreErrorOf(rec))
	}
	m = setupBody(t, holder.do(http.MethodGet, "/api/v1/setup", nil))
	if m["state"] != "open" || m["stage"] != "account" || m["expiresAt"] != nil {
		t.Errorf("holder's state %v", m)
	}
	if r := other.do(http.MethodGet, "/api/v1/setup", nil); r.Body.String() != "{\"state\":\"expired\"}\n" {
		t.Errorf("other's state %q", r.Body.String())
	}
	// Without a session of its own the other caller gets 410 on a POST step
	// and, on the GET of the TOTP view, the ended-session answer (only off
	// answers a GET with 410).
	expectStatus(t, other.do(http.MethodPost, "/api/v1/setup/cancel", map[string]string{}), http.StatusGone, "setup_expired")
	expectStatus(t, other.do(http.MethodGet, "/api/v1/setup/totp", nil), http.StatusUnauthorized, "setup_session")
	// The holder can still go on.
	holder.account(t, "vini")
}

// ---- stages and session ----

func TestSetupStagesSessionAndCSRF(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	// No session.
	for _, p := range []string{"account", "verify", "codes", "finish", "cancel"} {
		expectStatus(t, c.do(http.MethodPost, "/api/v1/setup/"+p, []byte("{}")), http.StatusUnauthorized, "setup_session")
	}
	expectStatus(t, c.do(http.MethodGet, "/api/v1/setup/totp", nil), http.StatusUnauthorized, "setup_session")
	// The session id is the hub's, never the client's.
	c.cookies[setupCookieName] = "client-chosen"
	c.start(t)
	if id := c.cookies[setupCookieName]; id == "client-chosen" || len(id) != 64 {
		t.Errorf("session id %q", id)
	}
	// Wrong stage at account.
	expectStatus(t, c.do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": "123456"}), http.StatusConflict, "setup_stage")
	expectStatus(t, c.do(http.MethodPost, "/api/v1/setup/codes", []byte("{}")), http.StatusConflict, "setup_stage")
	expectStatus(t, c.finish(true), http.StatusConflict, "setup_stage")
	expectStatus(t, c.do(http.MethodGet, "/api/v1/setup/totp", nil), http.StatusConflict, "setup_stage")
	// CSRF: the login cookie's token or none is refused.
	csrf := c.cookies[setupCSRFCookieName]
	r := c.req(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "vini", "password": setupPassword})
	r.Header.Set("X-CSRF-Token", "login-token")
	r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "login-token"})
	if rec := c.send(r); rec.Code != http.StatusForbidden || coreErrorOf(rec) != "invalid CSRF token" {
		t.Errorf("login CSRF token: %d %s", rec.Code, rec.Body.String())
	}
	r = c.req(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "vini", "password": setupPassword})
	r.Header.Del("X-CSRF-Token")
	if rec := c.send(r); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF header: %d", rec.Code)
	}
	if c.cookies[setupCSRFCookieName] != csrf {
		t.Fatal("a refusal changed the cookies")
	}
	// Account rules.
	rec := c.do(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "Vini", "password": setupPassword})
	if rec.Code != http.StatusBadRequest || !strings.HasPrefix(coreErrorOf(rec), "username must be") {
		t.Errorf("bad username: %d %s", rec.Code, rec.Body.String())
	}
	rec = c.do(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "vini"})
	if rec.Code != http.StatusBadRequest || coreErrorOf(rec) != "password must be at least 12 characters" {
		t.Errorf("missing password: %d %s", rec.Code, rec.Body.String())
	}
	rec = c.do(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "vini", "password": strings.Repeat("p", 1025)})
	if rec.Code != http.StatusBadRequest || coreErrorOf(rec) != "password must be at most 1024 characters" {
		t.Errorf("long password: %d %s", rec.Code, rec.Body.String())
	}
	// Origin with the Host's port is fine; the matching Origin was sent all
	// along. Going back from verify makes a new secret.
	v1 := c.account(t, "vini")
	if v1.Stage != "verify" || v1.Username != "vini" || v1.QR.Size == 0 || len(v1.QR.Rows) != v1.QR.Size || len(v1.QR.Rows[0]) != v1.QR.Size {
		t.Fatalf("totp view %+v", v1)
	}
	m := setupBody(t, c.do(http.MethodGet, "/api/v1/setup", nil))
	if m["stage"] != "verify" || m["username"] != "vini" {
		t.Errorf("state at verify %v", m)
	}
	again := c.do(http.MethodGet, "/api/v1/setup/totp", nil)
	var v1b totpView
	_ = json.Unmarshal(again.Body.Bytes(), &v1b)
	if again.Code != http.StatusOK || v1b.TOTPSecret != v1.TOTPSecret || v1b.OTPAuthURI != v1.OTPAuthURI {
		t.Errorf("totp again: %d", again.Code)
	}
	v2 := c.account(t, "vini")
	if v2.TOTPSecret == v1.TOTPSecret {
		t.Error("going back kept the TOTP secret")
	}
	// A second start ends the first session.
	other := e.client("10.0.0.2")
	other.start(t)
	expectStatus(t, c.do(http.MethodGet, "/api/v1/setup/totp", nil), http.StatusUnauthorized, "setup_session")
	if _, ok := c.cookies[setupCookieName]; ok {
		t.Error("the ended session's cookie was not cleared")
	}
	// Cancel answers the code stage and clears both cookies.
	rec = other.do(http.MethodPost, "/api/v1/setup/cancel", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"stage\":\"code\"}\n" {
		t.Errorf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	if len(other.cookies) != 0 {
		t.Errorf("cookies after cancel: %v", other.cookies)
	}
	for _, b := range []string{`{"x":1}`, `[]`, `{} {}`} {
		third := e.client("10.0.0.3")
		third.start(t)
		if rec := third.do(http.MethodPost, "/api/v1/setup/cancel", []byte(b)); rec.Code != http.StatusBadRequest {
			t.Errorf("cancel body %s: %d", b, rec.Code)
		}
		if rec := third.do(http.MethodPost, "/api/v1/setup/cancel", []byte(" \n")); rec.Code != http.StatusOK {
			t.Errorf("cancel with whitespace: %d", rec.Code)
		}
	}
}

// The cookies of start: the session cookie is HttpOnly, Secure, Strict, on
// /api/v1/setup only and without Max-Age; the CSRF cookie is readable.
func TestSetupStartCookies(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	rec := c.do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code})
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	m := setupBody(t, rec)
	if m["stage"] != "account" || m["csrfToken"] != c.cookies[setupCSRFCookieName] || m["sessionExpiresAt"] == nil {
		t.Errorf("start answer %v", m)
	}
	for _, ck := range rec.Result().Cookies() {
		switch ck.Name {
		case setupCookieName:
			if !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api/v1/setup" || ck.MaxAge != 0 || !ck.Expires.IsZero() {
				t.Errorf("session cookie %+v", ck)
			}
		case setupCSRFCookieName:
			if ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" {
				t.Errorf("CSRF cookie %+v", ck)
			}
		default:
			t.Errorf("unexpected cookie %s", ck.Name)
		}
	}
}

// ---- the flow ----

// start, account, totp, verify, codes, finish: the file, the login cookies,
// the cleared setup cookies, the audit entry and the event.
func TestSetupFlowCreatesTheAdminAndLogsIn(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	v, first := c.toCodes(t, "vini")
	rec := c.do(http.MethodPost, "/api/v1/setup/codes", nil)
	var second struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	if rec.Code != http.StatusOK || len(second.RecoveryCodes) != 10 || second.RecoveryCodes[0] == first[0] {
		t.Fatalf("new codes: %d %s", rec.Code, rec.Body.String())
	}
	expectStatus(t, c.finish(false), http.StatusBadRequest, "")
	rec = c.finish(true)
	if rec.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body.String())
	}
	m := setupBody(t, rec)
	if m["username"] != "vini" || m["csrfToken"] == nil || m["csrfToken"] != c.cookies[csrfCookieName] || m["signInRequired"] != nil {
		t.Errorf("finish answer %v", m)
	}
	if c.cookies[sessionCookieName] == "" {
		t.Error("no login session cookie")
	}
	if _, ok := c.cookies[setupCookieName]; ok {
		t.Error("the setup cookie was not cleared")
	}
	if _, ok := c.cookies[setupCSRFCookieName]; ok {
		t.Error("the setup CSRF cookie was not cleared")
	}
	creds, err := admin.LoadCreds(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Username != "vini" || creds.TOTPSecret != v.TOTPSecret || len(creds.RecoveryCodes) != 10 {
		t.Errorf("creds %+v", creds)
	}
	if ok, err := admin.VerifyPassword(creds.PasswordHash, setupPassword); err != nil || !ok {
		t.Errorf("the stored hash does not verify the password: %v", err)
	}
	for i, h := range creds.RecoveryCodes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(strings.ReplaceAll(second.RecoveryCodes[i], "-", ""))) != nil {
			t.Errorf("hash %d does not match the last set", i)
		}
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(strings.ReplaceAll(first[i], "-", ""))) == nil {
			t.Errorf("hash %d matches the earlier set", i)
		}
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(e.dir, "admin-creds.json"))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("file mode %v (%v)", st.Mode(), err)
		}
	}
	// The login session works (C0's withAuth reads no admin id; with wp-auth
	// the session carries the new file's id).
	r := httptest.NewRequest(http.MethodGet, "https://"+setupHost+"/api/v1/machines", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: c.cookies[sessionCookieName]})
	got := httptest.NewRecorder()
	e.stack.top.ServeHTTP(got, r)
	if got.Code != http.StatusOK {
		t.Errorf("machines with the new session: %d %s", got.Code, got.Body.String())
	}
	// Now /setup is gone.
	if rec := c.do(http.MethodGet, "/api/v1/setup", nil); rec.Code != http.StatusNotFound {
		t.Errorf("setup after finish: %d", rec.Code)
	}
	if !strings.Contains(e.webLog.String(), "admin setup: admin vini created from 10.0.0.1") {
		t.Errorf("log:\n%s", e.webLog.String())
	}
}

// After finish the session probe names the user, and the TOTP code typed in
// the verify stage cannot log in again (its step was claimed).
//
// Depends on wp-auth: the username in GET /api/v1/session and the login
// body's username field.
func TestSetupFinishSessionProbeAndClaimedStep(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.start(t)
	v := c.account(t, "vini")
	code := coreTOTPCodeAt(t, v.TOTPSecret, e.clock.now().Unix()/30)
	if rec := c.do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": code}); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if rec := c.finish(true); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	r := httptest.NewRequest(http.MethodGet, "https://"+setupHost+"/api/v1/session", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: c.cookies[sessionCookieName]})
	rec := httptest.NewRecorder()
	e.stack.top.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"authenticated\":true,\"username\":\"vini\"}\n" {
		t.Errorf("session probe: %d %q", rec.Code, rec.Body.String())
	}
	login := httptest.NewRequest(http.MethodPost, "https://"+setupHost+"/api/v1/login",
		strings.NewReader(`{"username":"vini","password":"`+setupPassword+`","totpCode":"`+code+`"}`))
	login.Header.Set("Content-Type", "application/json")
	login.RemoteAddr = "10.0.0.1:40000"
	rec = httptest.NewRecorder()
	e.stack.top.ServeHTTP(rec, login)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("login with the setup's TOTP code: %d %s", rec.Code, rec.Body.String())
	}
}

// A login session that cannot be made after the publish still answers 200,
// with signInRequired and no login cookie.
func TestSetupFinishSessionFailureAnswersSignIn(t *testing.T) {
	prev := setupLoginSession
	setupLoginSession = func(*admin.SessionManager, string, string, int64) (*admin.Session, error) {
		return nil, errors.New("no session for you")
	}
	t.Cleanup(func() { setupLoginSession = prev })
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	rec := c.finish(true)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"username\":\"vini\",\"signInRequired\":true}\n" {
		t.Errorf("finish: %d %s", rec.Code, rec.Body.String())
	}
	if c.cookies[sessionCookieName] != "" || c.cookies[csrfCookieName] != "" {
		t.Error("login cookies were set")
	}
	if len(credsFiles(t, e.dir)) != 1 {
		t.Error("the admin was not written")
	}
}

// A double click: two parallel finishes of one session publish once, and
// the second answers 200 signInRequired (never the hijack text). The marker
// works for 5 minutes, only for that cookie and after the CSRF check.
func TestSetupDoubleFinishAndTheMarker(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	snapshot := map[string]string{}
	for k, v := range c.cookies {
		snapshot[k] = v
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() {
			cc := &setupClient{e: e, ip: c.ip, origin: c.origin, cookies: map[string]string{}}
			for k, v := range snapshot {
				cc.cookies[k] = v
			}
			results <- cc.finish(true)
		}()
	}
	var loggedIn, signIn int
	for i := 0; i < 2; i++ {
		rec := <-results
		m := setupBody(t, rec)
		switch {
		case rec.Code == http.StatusOK && m["csrfToken"] != nil:
			loggedIn++
		case rec.Code == http.StatusOK && m["signInRequired"] == true && m["username"] == "vini":
			signIn++
		default:
			t.Errorf("finish: %d %s", rec.Code, rec.Body.String())
		}
	}
	if loggedIn != 1 || signIn != 1 {
		t.Errorf("logged in %d, sign-in %d; want 1 and 1", loggedIn, signIn)
	}
	if n := len(e.notifier.coreNamed(eventAdminCreated)); n != 1 {
		t.Errorf("%d admin.created events", n)
	}
	repeat := func(mod func(*http.Request)) *httptest.ResponseRecorder {
		cc := &setupClient{e: e, ip: c.ip, origin: c.origin, cookies: map[string]string{}}
		for k, v := range snapshot {
			cc.cookies[k] = v
		}
		r := cc.req(http.MethodPost, "/api/v1/setup/finish", map[string]bool{"savedRecoveryCodes": true})
		if mod != nil {
			mod(r)
		}
		return cc.send(r)
	}
	e.clock.advance(4 * time.Minute)
	if rec := repeat(nil); rec.Code != http.StatusOK || setupBody(t, rec)["signInRequired"] != true {
		t.Errorf("repeat at 4 min: %d %s", rec.Code, rec.Body.String())
	}
	if rec := repeat(func(r *http.Request) { r.Header.Set("X-CSRF-Token", "x") }); rec.Code != http.StatusForbidden {
		t.Errorf("repeat with a wrong CSRF token: %d", rec.Code)
	}
	if rec := repeat(func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); rec.Code != http.StatusForbidden {
		t.Errorf("repeat cross-origin: %d", rec.Code)
	}
	if rec := repeat(func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("repeat as text/plain: %d", rec.Code)
	}
	other := e.client("10.0.0.2")
	other.cookies[setupCookieName] = "another"
	other.cookies[setupCSRFCookieName] = snapshot[setupCSRFCookieName]
	if rec := other.finish(true); rec.Code != http.StatusNotFound {
		t.Errorf("another cookie: %d", rec.Code)
	}
	if rec := repeat(func(r *http.Request) { r.URL.Path = "/api/v1/setup/codes" }); rec.Code != http.StatusNotFound {
		t.Errorf("the marker on another route: %d", rec.Code)
	}
	e.clock.advance(time.Minute)
	if rec := repeat(nil); rec.Code != http.StatusNotFound {
		t.Errorf("repeat at 5 min: %d", rec.Code)
	}
}

// Nothing is on disk after a session ends any other way than finish.
func TestSetupNothingOnDiskWithoutFinish(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, e *setupWebEnv, c *setupClient){
		"cancel": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.toCodes(t, "vini")
			c.do(http.MethodPost, "/api/v1/setup/cancel", nil)
		},
		"newer start": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.toCodes(t, "vini")
			e.client("10.0.0.2").start(t)
			expectStatus(t, c.finish(true), http.StatusUnauthorized, "setup_session")
		},
		"5 wrong TOTP codes": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.start(t)
			v := c.account(t, "vini")
			wrong := coreWrongTOTP(t, v.TOTPSecret)
			for i := 0; i < 4; i++ {
				if rec := c.do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": wrong}); rec.Code != http.StatusUnauthorized || coreErrorOf(rec) != "invalid TOTP code" {
					t.Fatalf("wrong %d: %d %s", i, rec.Code, rec.Body.String())
				}
			}
			expectStatus(t, c.do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": wrong}), http.StatusUnauthorized, "setup_session")
			if len(c.cookies) != 0 {
				t.Errorf("cookies after the 5th wrong code: %v", c.cookies)
			}
		},
		"idle 15 minutes": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.toCodes(t, "vini")
			e.clock.advance(15 * time.Minute)
			expectStatus(t, c.finish(true), http.StatusUnauthorized, "setup_session")
		},
		"absolute 30 minutes": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.toCodes(t, "vini")
			for i := 0; i < 3; i++ {
				e.clock.advance(10 * time.Minute)
				c.do(http.MethodGet, "/api/v1/setup", nil)
			}
			if rec := c.finish(true); rec.Code == http.StatusOK {
				t.Fatal("a session past its 30 minutes finished")
			}
		},
		"finish without saved codes": func(t *testing.T, e *setupWebEnv, c *setupClient) {
			c.toCodes(t, "vini")
			rec := c.finish(false)
			if rec.Code != http.StatusBadRequest || coreErrorOf(rec) != "confirm that you saved the recovery codes" {
				t.Fatalf("finish: %d %s", rec.Code, rec.Body.String())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSetupWebEnv(t, "", true)
			run(t, e, e.client("10.0.0.1"))
			if files := credsFiles(t, e.dir); len(files) != 0 {
				t.Errorf("on disk: %v", files)
			}
		})
	}
}

// ---- exactly one admin ----

// Another setup finishing first: the loser's next request is 404 (the
// owner's rule), and the file is the winner's.
func TestSetupFinishAfterAnotherStackWon(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	other := newSetupWebEnv(t, e.dir, true)
	oc := other.client("10.0.0.2")
	oc.toCodes(t, "eve")
	if rec := oc.finish(true); rec.Code != http.StatusOK {
		t.Fatalf("the other finish: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.finish(true); rec.Code != http.StatusNotFound {
		t.Errorf("the loser's finish: %d %s", rec.Code, rec.Body.String())
	}
	creds, _ := admin.LoadCreds(e.dir)
	if creds == nil || creds.Username != "eve" {
		t.Errorf("creds %+v", creds)
	}
}

// The create's answers inside finish: ErrAdminExists is 409 admin_exists
// with the cookies cleared and setup closed; ErrCredsBusy is 503 setup_busy
// with the session kept; any other error before the publish is 500
// "internal error", the session kept, the error only in the hub log.
func TestSetupFinishCreateAnswers(t *testing.T) {
	prev := setupCreateCreds
	t.Cleanup(func() { setupCreateCreds = prev })
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.toCodes(t, "vini")
	setupCreateCreds = func(string, *admin.AdminCreds) error { return admin.ErrCredsBusy }
	rec := c.finish(true)
	expectStatus(t, rec, http.StatusServiceUnavailable, "setup_busy")
	if coreErrorOf(rec) != "the admin credentials are being written by another envmgr; try again" {
		t.Errorf("busy text %q", coreErrorOf(rec))
	}
	setupCreateCreds = func(string, *admin.AdminCreds) error { return errors.New("disk on fire at /secret/path") }
	rec = c.finish(true)
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "{\"error\":\"internal error\"}\n" {
		t.Errorf("other error: %d %s", rec.Code, rec.Body.String())
	}
	setupCreateCreds = func(string, *admin.AdminCreds) error { return admin.ErrAdminExists }
	rec = c.finish(true)
	expectStatus(t, rec, http.StatusConflict, "admin_exists")
	if coreErrorOf(rec) != "an admin already exists; sign in instead" {
		t.Errorf("exists text %q", coreErrorOf(rec))
	}
	if len(c.cookies) != 0 {
		t.Errorf("cookies after admin_exists: %v", c.cookies)
	}
	select {
	case <-e.setup.Closed():
	default:
		t.Error("setup did not close")
	}
	if len(e.notifier.coreNamed(eventAdminCreated)) != 0 {
		t.Error("a lost finish emitted admin.created")
	}
}

// Two web stacks with their own Setup over one directory, each finishing
// its own session, and InitCreds from a third goroutine: exactly one admin
// is written; the others get 409 admin_exists (or a 404 from the gate) and
// ErrAdminExists.
//
// Depends on wp-auth: CreateCreds' lock and no-replace publish (the C0 stub
// checks presence and then renames, so two writers can both succeed).
func TestSetupTwoStacksOverOneDirWriteOneAdmin(t *testing.T) {
	dir := t.TempDir()
	a := newSetupWebEnv(t, dir, true)
	b := newSetupWebEnv(t, dir, true)
	ca, cb := a.client("10.0.0.1"), b.client("10.0.0.2")
	ca.toCodes(t, "alice")
	cb.toCodes(t, "bob")
	start := make(chan struct{})
	type outcome struct {
		who  string
		code int
		err  error
	}
	out := make(chan outcome, 3)
	go func() { <-start; rec := ca.finish(true); out <- outcome{"alice", rec.Code, nil} }()
	go func() { <-start; rec := cb.finish(true); out <- outcome{"bob", rec.Code, nil} }()
	go func() {
		<-start
		_, _, err := admin.InitCreds(dir, "carol", testPassword)
		out <- outcome{"carol", 0, err}
	}()
	close(start)
	winners := map[string]bool{}
	for i := 0; i < 3; i++ {
		o := <-out
		switch {
		case o.who == "carol" && o.err == nil, o.who != "carol" && o.code == http.StatusOK:
			winners[o.who] = true
		case o.who == "carol" && errors.Is(o.err, admin.ErrAdminExists):
		case o.who != "carol" && (o.code == http.StatusConflict || o.code == http.StatusNotFound):
		default:
			t.Errorf("%s: %d %v", o.who, o.code, o.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("winners %v, want exactly one", winners)
	}
	creds, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !winners[creds.Username] {
		t.Errorf("the file names %q, the winner was %v", creds.Username, winners)
	}
	if files := credsFiles(t, dir); len(files) != 1 {
		t.Errorf("files %v", files)
	}
}

// ---- no leak ----

// A complete setup with a hub logger, an audit log and a webhook receiver:
// none holds the setup code, the password, the TOTP secret, the URI or a
// recovery code; one admin.create entry and one admin.created event with
// exactly user and ip; every setup answer is no-store.
func TestSetupLeaksNoSecret(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	var answers []*httptest.ResponseRecorder
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		rec := c.do(method, path, body)
		answers = append(answers, rec)
		return rec
	}
	do(http.MethodGet, "/api/v1/setup", nil)
	do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": "wrong-code"})
	do(http.MethodPost, "/api/v1/setup/start", map[string]string{"code": e.code})
	rec := do(http.MethodPost, "/api/v1/setup/account", map[string]string{"username": "vini", "password": setupPassword})
	var v totpView
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	do(http.MethodGet, "/api/v1/setup/totp", nil)
	do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": coreWrongTOTP(t, v.TOTPSecret)})
	rec = do(http.MethodPost, "/api/v1/setup/verify", map[string]string{"totpCode": coreTOTPCodeAt(t, v.TOTPSecret, e.clock.now().Unix()/30)})
	var codes struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &codes)
	rec = do(http.MethodPost, "/api/v1/setup/codes", nil)
	var codes2 struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &codes2)
	if rec := do(http.MethodPost, "/api/v1/setup/finish", map[string]bool{"savedRecoveryCodes": true}); rec.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body.String())
	}
	for _, a := range answers {
		if a.Header().Get("Cache-Control") != "no-store" || a.Header().Get("Pragma") != "no-cache" {
			t.Errorf("answer %d %s without no-store", a.Code, a.Body.String())
		}
	}
	audit, err := os.ReadFile(filepath.Join(e.dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var events strings.Builder
	for _, ev := range e.notifier.events {
		js, _ := json.Marshal(ev.fields)
		events.WriteString(ev.name + string(js) + "\n")
	}
	secrets := []string{e.code, strings.ReplaceAll(e.code, "-", ""), setupPassword, v.TOTPSecret, v.OTPAuthURI}
	secrets = append(secrets, codes.RecoveryCodes...)
	secrets = append(secrets, codes2.RecoveryCodes...)
	for _, s := range secrets {
		for where, text := range map[string]string{"hub log": e.webLog.String(), "audit": string(audit), "webhooks": events.String()} {
			if s != "" && strings.Contains(text, s) {
				t.Errorf("the %s holds %q", where, s)
			}
		}
	}
	var entries []auditEntry
	for _, line := range strings.Split(strings.TrimSpace(string(audit)), "\n") {
		var en auditEntry
		if err := json.Unmarshal([]byte(line), &en); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		entries = append(entries, en)
	}
	if len(entries) != 1 || entries[0].Op != "admin.create" || entries[0].Who != "vini" || entries[0].Result != "ok" || entries[0].Machine != "" || entries[0].Profile != "" {
		t.Errorf("audit %+v", entries)
	}
	got := e.notifier.coreNamed(eventAdminCreated)
	if len(got) != 1 || len(got[0].fields) != 2 || got[0].fields["user"] != "vini" || got[0].fields["ip"] != "10.0.0.1" {
		t.Errorf("admin.created events %+v", got)
	}
}

// The route-4 matrix equals EncodeQRMatrix(otpauthURI), row by row.
func TestSetupTOTPRowsAreTheURIMatrix(t *testing.T) {
	e := newSetupWebEnv(t, "", true)
	c := e.client("10.0.0.1")
	c.start(t)
	v := c.account(t, "vini")
	m, err := admin.EncodeQRMatrix(v.OTPAuthURI)
	if err != nil {
		t.Fatal(err)
	}
	if v.QR.Size != len(m) || len(v.QR.Rows) != len(m) {
		t.Fatalf("size %d rows %d, want %d", v.QR.Size, len(v.QR.Rows), len(m))
	}
	for i, row := range m {
		var b strings.Builder
		for _, d := range row {
			if d {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		if v.QR.Rows[i] != b.String() {
			t.Fatalf("row %d differs", i)
		}
	}
	if !strings.HasPrefix(v.OTPAuthURI, "otpauth://totp/envmgr:vini@") || !strings.Contains(v.OTPAuthURI, "secret="+v.TOTPSecret) {
		t.Errorf("URI %q", v.OTPAuthURI)
	}
}

// The web starter's adapter hands parent serve the code once, the Setup's
// Closed channel, and after a close the reason it closed with.
func TestSetupHandleAdapter(t *testing.T) {
	clock := &setupWebClock{t: time.Now()}
	setup, err := admin.NewSetup(admin.SetupOptions{Dir: t.TempDir(), Enabled: true, Loopback: true, Now: clock.now})
	if err != nil {
		t.Fatal(err)
	}
	var h remote.SetupHandle = setupHandle{setup}
	if st := h.Status(); st.State != "open" || st.Reason != "" || !st.Loopback || st.ExpiresAt.IsZero() {
		t.Errorf("open status %+v", st)
	}
	if code, exp := h.TakeCode(); code == "" || exp.IsZero() {
		t.Error("no code from the handle")
	}
	if code, _ := h.TakeCode(); code != "" {
		t.Error("the handle gave the code twice")
	}
	if h.Closed() != setup.Closed() {
		t.Error("the handle's Closed is not the Setup's")
	}
	clock.advance(admin.SetupCodeTTL)
	if st := h.Status(); st.State != "expired" || st.Reason != "the setup code expired" {
		t.Errorf("expired status %+v", st)
	}
	select {
	case <-h.Closed():
	default:
		t.Error("Closed did not fire on expiry")
	}
}

// The production stack (group 9): newWebStackWithSetup with a real Setup and
// admin.CurrentAdminID, as server.go wires it, over a creds file written by
// InitCreds. Login, a profile write through a fake child, a read with a
// token from CreateToken, the session probe and an idempotent replay all
// work; after ReinitCreds with a new admin id the old session and the old
// token are refused.
//
// Depends on wp-auth: the login body's username, the admin id that
// InitCreds and CreateToken record, the session probe's username and the
// admin-id check in withAuth.
func TestSetupProductionStack(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := admin.InitCreds(dir, "vini", setupPassword); err != nil {
		t.Fatal(err)
	}
	creds, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := remote.NewHub(remote.HubConfig{State: remote.NewHubState(dir), Logger: log.New(io.Discard, "", 0),
		PollTimeout: 300 * time.Millisecond, RelayTimeout: 5 * time.Second, OfflineAfter: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	setup, err := admin.NewSetup(admin.SetupOptions{Dir: dir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := setup.TakeCode(); code != "" {
		t.Fatal("a code was made although an admin exists")
	}
	loader := func() (*admin.AdminCreds, error) { return admin.LoadCreds(dir) }
	stack := newWebStackWithSetup(hub, sessMgr, loader, dir, log.New(io.Discard, "", 0), setup,
		func() (string, error) { return admin.CurrentAdminID(dir) })
	child := coreStartAgent(t, &coreEnv{stack: stack, hub: hub, dir: dir, sessMgr: sessMgr}, "m1", false)
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		stack.top.ServeHTTP(rec, coreFrom(r, "10.0.0.1"))
		return rec
	}

	login := serve(coreRequest(http.MethodPost, "/api/v1/login", coreJSON(t, map[string]string{
		"username": "vini", "password": setupPassword, "totpCode": coreTOTPCodeAt(t, creds.TOTPSecret, time.Now().Unix()/30),
	}), nil))
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	var sessID, csrf string
	for _, c := range login.Result().Cookies() {
		switch c.Name {
		case sessionCookieName:
			sessID = c.Value
		case csrfCookieName:
			csrf = c.Value
		}
	}
	withSession := func(r *http.Request) *http.Request {
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
		r.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf})
		r.Header.Set("X-CSRF-Token", csrf)
		return r
	}
	if rec := serve(withSession(coreRequest(http.MethodGet, "/api/v1/session", nil, nil))); rec.Code != http.StatusOK ||
		rec.Body.String() != "{\"authenticated\":true,\"username\":\"vini\"}\n" {
		t.Errorf("session probe: %d %q", rec.Code, rec.Body.String())
	}

	write := func() *httptest.ResponseRecorder {
		return serve(withSession(coreRequest(http.MethodPost, "/api/v1/machines/m1/profiles/dev/set",
			coreJSON(t, map[string]string{"variable": "API_URL", "value": "https://dev.example"}),
			map[string]string{"Idempotency-Key": "prod-stack-1"})))
	}
	first := write()
	if first.Code != http.StatusOK {
		t.Fatalf("profile write: %d %s", first.Code, first.Body.String())
	}
	replay := write()
	if replay.Code != first.Code || replay.Body.String() != first.Body.String() || replay.Header().Get(idempotencyReplayedHeader) != "true" {
		t.Errorf("replay: %d %q replayed=%q", replay.Code, replay.Body.String(), replay.Header().Get(idempotencyReplayedHeader))
	}
	if n := child.jobs.Load(); n != 1 {
		t.Errorf("the child ran %d jobs, want 1", n)
	}

	tok := coreCreateToken(t, dir, "reader", "read")
	if rec := serve(coreWithToken(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil), tok)); rec.Code != http.StatusOK {
		t.Errorf("token read: %d %s", rec.Code, rec.Body.String())
	}

	// A new admin id: the old session and token stop working.
	if _, _, err := admin.ReinitCreds(dir, "vini", setupPassword, false); err != nil {
		t.Fatal(err)
	}
	if rec := serve(withSession(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil))); rec.Code != http.StatusUnauthorized {
		t.Errorf("old session after the new admin id: %d", rec.Code)
	}
	if rec := serve(coreWithToken(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil), tok)); rec.Code != http.StatusUnauthorized {
		t.Errorf("old token after the new admin id: %d", rec.Code)
	}
}
