package parent

import (
	"bytes"
	ctx "context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// syncBuffer is a bytes.Buffer that the hub's log writers may share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// runContext runs args like run does, under c, with stderr going to errOut.
func runContext(c ctx.Context, errOut io.Writer, args ...string) error {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	root.SetOut(io.Discard)
	root.SetErr(errOut)
	root.SetArgs(args)
	return root.ExecuteContext(c)
}

// watchedNotifier wraps the notifier serve builds and reports, when serve
// stops it, whether the hub was already closed: RunningHub.Close removes
// admin.json before it shuts the listeners down.
type watchedNotifier struct {
	serveNotifier
	dir          string
	closedBefore chan bool
}

func (w *watchedNotifier) Stop() {
	_, err := agent.ReadAdminInfo(w.dir)
	select {
	case w.closedBefore <- errors.Is(err, agent.ErrHubNotRunning):
	default: // stopped twice: the first answer stands
	}
	w.serveNotifier.Stop()
}

// watchServeNotifier makes serve build its real notifier wrapped in a
// watchedNotifier and hands each one built to the returned channel.
func watchServeNotifier(t *testing.T) <-chan *watchedNotifier {
	t.Helper()
	built := make(chan *watchedNotifier, 4)
	orig := newServeNotifier
	newServeNotifier = func(parentDir string, logger *log.Logger) serveNotifier {
		w := &watchedNotifier{serveNotifier: orig(parentDir, logger), dir: parentDir, closedBefore: make(chan bool, 1)}
		built <- w
		return w
	}
	t.Cleanup(func() { newServeNotifier = orig })
	return built
}

// waitForHub waits until the hub that serve started answers on its admin API.
func waitForHub(t *testing.T, dir string, done <-chan error, serveErr *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(onlineDeadline)
	for {
		if c, err := agent.NewAdminClient(dir); err == nil {
			if _, err := c.Agents(); err == nil {
				return
			}
		}
		select {
		case err := <-done:
			t.Fatalf("parent serve ended early: %v\n%s", err, serveErr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("parent serve never answered\n%s", serveErr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// checkSignature recomputes the X-Envmgr-Signature of a delivery from the
// design note (HMAC-SHA256 with the subscription secret over "<t>." + body),
// independently of the webhooks package.
func checkSignature(t *testing.T, secret, header string, body []byte) {
	t.Helper()
	var ts, sig string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(part, "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		t.Fatalf("malformed signature header %q", header)
	}
	if d := time.Since(time.Unix(unix, 0)); d > 5*time.Minute || d < -5*time.Minute {
		t.Errorf("signature timestamp %d is %s away from now", unix, d)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	if want := hex.EncodeToString(mac.Sum(nil)); !hmac.Equal([]byte(sig), []byte(want)) {
		t.Errorf("signature %q does not verify with the subscription secret", header)
	}
}

// payloadKeys are the only keys a webhook payload may hold (decision D15).
var payloadKeys = map[string]bool{"event": true, "ts": true, "machine": true, "profile": true, "variable": true, "op": true, "error": true, "user": true, "ip": true}

// `parent serve` wires the outgoing webhook notifier into the hub without
// --web, and a subscription made with `parent webhook add` gets the hub's own
// events: a child's first poll reaches a loopback receiver as a signed
// machine.online delivery, which `parent webhook deliveries` then lists.
// Stopping serve closes the listeners before the notifier. Only loopback
// listeners on ports the system picks and a temporary home are used.
func TestServeDeliversHubEventsToCLISubscriptions(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}

	type delivery struct {
		signature string
		body      []byte
	}
	got := make(chan delivery, 8)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case got <- delivery{signature: r.Header.Get(webhooks.SignatureHeader), body: body}:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer recv.Close()

	built := watchServeNotifier(t)
	serveCtx, stopServe := ctx.WithCancel(ctx.Background())
	var serveErr syncBuffer
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- runContext(serveCtx, &serveErr, "parent", "serve", "--addr", "127.0.0.1:0")
		close(finished)
	}()
	// Whatever happens below, serve is stopped and gone before the test ends.
	t.Cleanup(func() {
		stopServe()
		select {
		case <-finished:
		case <-time.After(onlineDeadline):
		}
	})
	waitForHub(t, dir, done, &serveErr)
	var notifier *watchedNotifier
	select {
	case notifier = <-built:
	default:
		t.Fatal("parent serve did not build the webhook notifier")
	}

	// The subscription is made while the hub runs: the hub reads it from
	// the file for each event.
	secret, stderr, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", recv.URL+"/hook", "--event", "machine.online")
	if err != nil {
		t.Fatalf("webhook add: %v (%s)", err, stderr)
	}
	secret = strings.TrimSuffix(secret, "\n")
	idx := strings.Index(stderr, "id wh-")
	if idx < 0 {
		t.Fatalf("webhook add output has no id: %q", stderr)
	}
	id := stderr[idx+len("id "):]
	id = id[:strings.IndexByte(id, ')')]

	startChild(t, joinCode(t, "--name", "kid", "--no-inventory"), filepath.Join(t.TempDir(), "hosts"))

	var d delivery
	select {
	case d = <-got:
	case <-time.After(onlineDeadline):
		t.Fatalf("no delivery reached the receiver\n%s", serveErr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(d.body, &payload); err != nil {
		t.Fatalf("delivery body %q: %v", d.body, err)
	}
	if payload["event"] != "machine.online" || payload["machine"] != "kid" {
		t.Errorf("delivery body %s, want machine.online for kid", d.body)
	}
	for k := range payload {
		if !payloadKeys[k] {
			t.Errorf("delivery body %s holds the key %q", d.body, k)
		}
	}
	checkSignature(t, secret, d.signature, d.body)

	// The attempt is logged once the receiver has answered.
	delivered := func(ds []deliveryView) bool {
		for _, v := range ds {
			if v.Event == "machine.online" && v.Status == webhooks.StatusDelivered && v.HTTPStatus == http.StatusNoContent {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(onlineDeadline)
	for {
		var ds []deliveryView
		js := mustRun(t, "parent", "webhook", "deliveries", id, "--json")
		if err := json.Unmarshal([]byte(js), &ds); err != nil {
			t.Fatalf("deliveries --json %q: %v", js, err)
		}
		if delivered(ds) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deliveries never listed the delivered machine.online attempt: %s", js)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stopServe()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("parent serve: %v\n%s", err, serveErr.String())
		}
	case <-time.After(onlineDeadline):
		t.Fatalf("parent serve did not stop\n%s", serveErr.String())
	}
	select {
	case closedFirst := <-notifier.closedBefore:
		if !closedFirst {
			t.Error("parent serve stopped the webhook notifier before closing the hub")
		}
	default:
		t.Error("parent serve never stopped the webhook notifier")
	}
	if _, err := agent.ReadAdminInfo(dir); !errors.Is(err, agent.ErrHubNotRunning) {
		t.Errorf("admin.json left behind after serve stopped: %v", err)
	}
	if !strings.Contains(serveErr.String(), "shutting down") {
		t.Errorf("serve output %q", serveErr.String())
	}
}

// fakeSignals stands in for the system's signal delivery (signalNotify,
// signalStop): it keeps the channels registered with the signals each asked
// for and delivers a signal by hand, as the system does, only to the channels
// registered for it. No real signal reaches the test process.
type fakeSignals struct {
	mu   sync.Mutex
	regs map[chan<- os.Signal][]os.Signal
	// onRelease, when set, runs as a channel is released, before the
	// release takes effect.
	onRelease func()
	// registered gets a value for each registration.
	registered chan struct{}
}

// fakeSystemSignals makes the commands of this package register their stop
// signals with a new fakeSignals until the test ends.
func fakeSystemSignals(t *testing.T) *fakeSignals {
	t.Helper()
	f := &fakeSignals{regs: map[chan<- os.Signal][]os.Signal{}, registered: make(chan struct{}, 8)}
	notify, stop := signalNotify, signalStop
	signalNotify, signalStop = f.notify, f.stop
	t.Cleanup(func() { signalNotify, signalStop = notify, stop })
	return f
}

func (f *fakeSignals) notify(c chan<- os.Signal, sigs ...os.Signal) {
	f.mu.Lock()
	f.regs[c] = append(f.regs[c], sigs...)
	f.mu.Unlock()
	select {
	case f.registered <- struct{}{}:
	default:
	}
}

func (f *fakeSignals) stop(c chan<- os.Signal) {
	f.mu.Lock()
	hook := f.onRelease
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	delete(f.regs, c)
	f.mu.Unlock()
}

// send delivers sig to every channel registered for it, without blocking (a
// full channel misses it, as with signal.Notify). It reports whether any
// channel was registered for sig: when none is, the real signal has its
// default effect, and SIGTERM ends the process on the spot.
func (f *fakeSignals) send(sig os.Signal) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	caught := false
	for c, sigs := range f.regs {
		if !slices.Contains(sigs, sig) {
			continue
		}
		caught = true
		select {
		case c <- sig:
		default:
		}
	}
	return caught
}

// caught reports whether a channel is registered for sig.
func (f *fakeSignals) caught(sig os.Signal) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, sigs := range f.regs {
		if slices.Contains(sigs, sig) {
			return true
		}
	}
	return false
}

// addSubscription subscribes url to events with `parent webhook add` and
// returns the subscription id.
func addSubscription(t *testing.T, url string, events ...string) string {
	t.Helper()
	args := []string{"parent", "webhook", "add", "--name", "ops", "--url", url}
	for _, e := range events {
		args = append(args, "--event", e)
	}
	_, stderr, err := run(t, args...)
	if err != nil {
		t.Fatalf("webhook add: %v (%s)", err, stderr)
	}
	idx := strings.Index(stderr, "id wh-")
	if idx < 0 {
		t.Fatalf("webhook add output has no id: %q", stderr)
	}
	id := stderr[idx+len("id "):]
	return id[:strings.IndexByte(id, ')')]
}

// deliveries lists the delivery attempts of subscription id, newest first,
// with `parent webhook deliveries --json`.
func deliveries(t *testing.T, id string) []deliveryView {
	t.Helper()
	js := mustRun(t, "parent", "webhook", "deliveries", id, "--json")
	var ds []deliveryView
	if err := json.Unmarshal([]byte(js), &ds); err != nil {
		t.Fatalf("deliveries --json %q: %v", js, err)
	}
	return ds
}

// A service stop sends SIGTERM (systemd, launchd; on Windows Go reports a
// closed console window, a logoff and a shutdown as SIGTERM), and parent serve
// must take it like Ctrl+C and run its clean stop: the hub closes (admin.json
// goes) and then the webhook notifier stops, which records a delivery waiting
// for its retry as failed "hub stopped before the next attempt" instead of
// leaving it pending. The signals are let go before the hub closes, so a
// second one ends the process at once. The signal is delivered by hand to the
// channel serve registered (fakeSignals): the test process gets no real
// signal. Only loopback listeners on ports the system picks and a temporary
// home are used.
func TestServeStopsCleanlyOnSIGTERM(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	sigs := fakeSystemSignals(t)
	hubUpAtRelease := make(chan bool, 1)
	sigs.onRelease = func() {
		_, err := agent.ReadAdminInfo(dir)
		select {
		case hubUpAtRelease <- err == nil:
		default: // released twice: the first answer stands
		}
	}
	built := watchServeNotifier(t)

	// Every attempt fails, so the delivery waits for its retry (10 s after
	// the first attempt) when the stop comes.
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer recv.Close()

	serveCtx, stopServe := ctx.WithCancel(ctx.Background())
	var serveErr syncBuffer
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- runContext(serveCtx, &serveErr, "parent", "serve", "--addr", "127.0.0.1:0")
		close(finished)
	}()
	// Whatever happens below, serve is stopped and gone before the test ends.
	t.Cleanup(func() {
		stopServe()
		select {
		case <-finished:
		case <-time.After(onlineDeadline):
		}
	})
	waitForHub(t, dir, done, &serveErr)
	var notifier *watchedNotifier
	select {
	case notifier = <-built:
	default:
		t.Fatal("parent serve did not build the webhook notifier")
	}
	select {
	case <-sigs.registered:
	case <-time.After(onlineDeadline):
		t.Fatalf("parent serve never asked for its stop signals\n%s", serveErr.String())
	}

	id := addSubscription(t, recv.URL+"/hook", "machine.online")
	startChild(t, joinCode(t, "--name", "kid", "--no-inventory"), filepath.Join(t.TempDir(), "hosts"))
	// The first attempt is answered 500: the delivery is pending, waiting
	// for its retry.
	var waiting deliveryView
	deadline := time.Now().Add(onlineDeadline)
	for waiting.ID == "" {
		if time.Now().After(deadline) {
			t.Fatalf("no pending machine.online delivery was recorded\n%s", serveErr.String())
		}
		time.Sleep(20 * time.Millisecond)
		for _, v := range deliveries(t, id) {
			if v.Event == "machine.online" && v.Status == webhooks.StatusPending && v.HTTPStatus == http.StatusInternalServerError {
				waiting = v
				break
			}
		}
	}

	if !sigs.send(syscall.SIGTERM) {
		t.Fatalf("parent serve does not catch SIGTERM (it asked for %v): a service stop ends it without its clean stop", stopSignals)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("parent serve: %v\n%s", err, serveErr.String())
		}
	case <-time.After(onlineDeadline):
		t.Fatalf("parent serve did not stop on SIGTERM\n%s", serveErr.String())
	}

	if !strings.Contains(serveErr.String(), "shutting down") {
		t.Errorf("serve output %q", serveErr.String())
	}
	if _, err := agent.ReadAdminInfo(dir); !errors.Is(err, agent.ErrHubNotRunning) {
		t.Errorf("admin.json left behind after SIGTERM: %v", err)
	}
	select {
	case closedFirst := <-notifier.closedBefore:
		if !closedFirst {
			t.Error("parent serve stopped the webhook notifier before closing the hub")
		}
	default:
		t.Error("parent serve never stopped the webhook notifier")
	}
	select {
	case up := <-hubUpAtRelease:
		if !up {
			t.Error("parent serve let go of its stop signals only after the hub closed: a second signal waits for the close")
		}
	default:
		t.Error("parent serve never let go of its stop signals")
	}
	if sigs.caught(os.Interrupt) || sigs.caught(syscall.SIGTERM) {
		t.Error("the stop signals are still caught after parent serve returned")
	}
	// The newest record of the waiting delivery is the stop's.
	var last *deliveryView
	for _, v := range deliveries(t, id) {
		if v.ID == waiting.ID {
			last = &v
			break
		}
	}
	const stopped = "hub stopped before the next attempt"
	if last == nil || last.Status != webhooks.StatusFailed || last.Error != stopped || last.HTTPStatus != 0 {
		t.Errorf("last record of delivery %s: %+v, want %s %q without an HTTP status", waiting.ID, last, webhooks.StatusFailed, stopped)
	}
}

// A hub that cannot start must not leave the notifier's dispatcher running.
func TestStartServedHubStopsTheNotifierWhenTheHubFails(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	built := watchServeNotifier(t)
	st, err := hubState()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startServedHub(st, "127.0.0.1:99999", "", agent.WebConfig{}, log.New(io.Discard, "", 0)); err == nil {
		t.Fatal("hub started on an invalid port")
	}
	select {
	case n := <-built:
		select {
		case <-n.closedBefore:
		default:
			t.Error("the notifier was not stopped")
		}
	default:
		t.Error("no notifier was built")
	}
}

// --- first-run admin setup (phase G, G4, sections 15.2 and 15.8) ---

// setupTestPassword is the password of the test admins (never a real one).
const setupTestPassword = "correct-horse-battery"

// servedRun is a `parent serve` running in the test's home.
type servedRun struct {
	dir  string
	out  *syncBuffer
	done chan error
}

// startServe runs `parent serve --addr 127.0.0.1:0 args...` in the home the
// test set, waits until the hub answers and its start lines are printed, and
// stops it when the test ends. Only loopback listeners on ports the system
// picks are used.
func startServe(t *testing.T, args ...string) *servedRun {
	t.Helper()
	fakeSystemSignals(t)
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := ctx.WithCancel(ctx.Background())
	s := &servedRun{dir: dir, out: &syncBuffer{}, done: make(chan error, 1)}
	finished := make(chan struct{})
	go func() {
		s.done <- runContext(c, s.out, append([]string{"parent", "serve", "--addr", "127.0.0.1:0"}, args...)...)
		close(finished)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(onlineDeadline):
		}
	})
	waitForHub(t, dir, s.done, s.out)
	s.waitFor(t, "invite a child with:")
	return s
}

// waitFor waits until serve's stderr holds text.
func (s *servedRun) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(onlineDeadline)
	for !strings.Contains(s.out.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("serve never printed %q:\n%s", text, s.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// webAddr is the address of the "admin panel on" line.
func (s *servedRun) webAddr(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`admin panel on https://(\S+)`).FindStringSubmatch(s.out.String())
	if m == nil {
		t.Fatalf("no admin panel line:\n%s", s.out.String())
	}
	return m[1]
}

// setupCodeLine matches the one fixed code line of section 15.2.
var setupCodeLine = regexp.MustCompile(`(?m)^envmgr admin setup code: ([a-z2-7]{4}(?:-[a-z2-7]{4}){5}) \(valid until (\S+); open https://(\S+)/setup\)$`)

// webCall sends one request to the hub's web listener (its certificate is
// the hub identity's; the test trusts the loopback peer).
func webCall(t *testing.T, method, url string, body string) (int, map[string]any) {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}} //nolint:gosec // loopback test peer
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

// writeTestAdmin writes a usable admin into dir.
func writeTestAdmin(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.InitCreds(dir, "vini", setupTestPassword); err != nil {
		t.Fatal(err)
	}
}

// writeCredsFile writes content as dir's admin-creds.json.
func writeCredsFile(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "admin-creds.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// nonLoopbackServe makes serve apply the non-loopback rules of section 15.8
// to its loopback test listener (no test listens beyond loopback).
func nonLoopbackServe(t *testing.T) {
	t.Helper()
	orig := serveIsLoopback
	serveIsLoopback = func(string) bool { return false }
	t.Cleanup(func() { serveIsLoopback = orig })
}

// A loopback hub without an admin prints the code line once, before the
// panel line, and the printed code starts a setup session; no warning, the
// new loopback note, and every other API route answers 503 setup_required.
func TestServeSetupCodeLineOnLoopback(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	before := time.Now()
	s := startServe(t, "--web", "--web-addr", "127.0.0.1:0")
	out := s.out.String()
	lines := setupCodeLine.FindAllStringSubmatch(out, -1)
	if len(lines) != 1 {
		t.Fatalf("want exactly one code line:\n%s", out)
	}
	code, until, addr := lines[0][1], lines[0][2], lines[0][3]
	if strings.Count(out, code) != 1 || strings.Count(out, strings.ReplaceAll(code, "-", "")) != 0 {
		t.Errorf("the code appears more than once:\n%s", out)
	}
	if strings.Index(out, "envmgr admin setup code:") > strings.Index(out, "admin panel on https://") {
		t.Errorf("the code line comes after the panel line:\n%s", out)
	}
	if addr != s.webAddr(t) {
		t.Errorf("code line names %s, the panel is on %s", addr, s.webAddr(t))
	}
	exp, err := time.Parse(time.RFC3339, until)
	if err != nil || exp.Before(before.Add(29*time.Minute)) || exp.After(time.Now().Add(31*time.Minute)) {
		t.Errorf("valid until %q (%v), want about 30 minutes from the start", until, err)
	}
	if strings.Contains(out, "admin setup is open") {
		t.Errorf("a loopback hub printed the setup warning:\n%s", out)
	}
	if !strings.Contains(out, "web listener on loopback only; use --web-addr <lan-ip>:7780 to expose it on the LAN (finish the admin setup first)") {
		t.Errorf("no loopback note:\n%s", out)
	}
	base := "https://" + addr
	if st, m := webCall(t, http.MethodGet, base+"/api/v1/setup", ""); st != http.StatusOK || m["state"] != "open" || m["loopback"] != true {
		t.Errorf("GET /api/v1/setup: %d %v", st, m)
	}
	if st, m := webCall(t, http.MethodGet, base+"/api/v1/machines", ""); st != http.StatusServiceUnavailable || m["code"] != "setup_required" {
		t.Errorf("machines without an admin: %d %v", st, m)
	}
	if st, m := webCall(t, http.MethodPost, base+"/api/v1/setup/start", `{"code":"`+code+`"}`); st != http.StatusOK || m["stage"] != "account" {
		t.Errorf("start with the printed code: %d %v", st, m)
	}
}

// Under --no-setup no code is made or printed: GET /api/v1/setup answers
// {"state":"off"}, start 410 setup_off, and the API 503 setup_required.
func TestServeNoSetupOnLoopback(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	s := startServe(t, "--web", "--web-addr", "127.0.0.1:0", "--no-setup")
	if strings.Contains(s.out.String(), "setup code") {
		t.Errorf("a code line under --no-setup:\n%s", s.out.String())
	}
	base := "https://" + s.webAddr(t)
	if st, m := webCall(t, http.MethodGet, base+"/api/v1/setup", ""); st != http.StatusOK || len(m) != 1 || m["state"] != "off" {
		t.Errorf("GET /api/v1/setup: %d %v", st, m)
	}
	if st, m := webCall(t, http.MethodPost, base+"/api/v1/setup/start", `{"code":"abcd"}`); st != http.StatusGone || m["code"] != "setup_off" {
		t.Errorf("start: %d %v", st, m)
	}
	if st, m := webCall(t, http.MethodGet, base+"/api/v1/machines", ""); st != http.StatusServiceUnavailable || m["code"] != "setup_required" {
		t.Errorf("machines: %d %v", st, m)
	}
}

// The bind rule of section 15.8, row by row.
func TestServeWebBindRule(t *testing.T) {
	const noTOTP = `{"username":"vini","adminId":"0123456789abcdef0123456789abcdef","passwordHash":"x","totpSecret":"","recoveryCodes":[],"createdAt":"2026-12-09T00:00:00Z"}`
	type creds int
	const (
		none creds = iota
		usable
		broken
		withoutTOTP
	)
	write := func(t *testing.T, c creds) {
		dir, err := agent.ParentDir()
		if err != nil {
			t.Fatal(err)
		}
		switch c {
		case usable:
			writeTestAdmin(t, dir)
		case broken:
			writeCredsFile(t, dir, "{")
		case withoutTOTP:
			writeCredsFile(t, dir, noTOTP)
		}
	}
	refusals := []struct {
		name    string
		creds   creds
		noSetup bool
		want    string
	}{
		{"broken file", broken, false, "refusing to bind web listener to non-loopback address 127.0.0.1:0: admin-creds.json cannot be used (run 'envmgr parent admin init --force')"},
		{"file without TOTP secret", withoutTOTP, false, "refusing to bind web listener to non-loopback address 127.0.0.1:0: admin-creds.json cannot be used (run 'envmgr parent admin init --force')"},
		{"no admin and --no-setup", none, true, "refusing to bind web listener to non-loopback address 127.0.0.1:0: no admin exists and --no-setup is set (run 'envmgr parent admin init' first)"},
	}
	for _, tc := range refusals {
		t.Run("non-loopback refuses "+tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			nonLoopbackServe(t)
			fakeSystemSignals(t)
			write(t, tc.creds)
			args := []string{"parent", "serve", "--addr", "127.0.0.1:0", "--web", "--web-addr", "127.0.0.1:0"}
			if tc.noSetup {
				args = append(args, "--no-setup")
			}
			var out syncBuffer
			err := runContext(ctx.Background(), &out, args...)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("serve: %v, want %q\n%s", err, tc.want, out.String())
			}
			if strings.Contains(out.String(), "setup code") {
				t.Errorf("a refused start printed a code line:\n%s", out.String())
			}
		})
	}
	starts := []struct {
		name        string
		nonLoopback bool
		creds       creds
		noSetup     bool
		code        bool
	}{
		{"non-loopback with an admin", true, usable, false, false},
		{"non-loopback without an admin", true, none, false, true},
		{"loopback with an admin", false, usable, false, false},
		{"loopback with a broken file", false, broken, false, false},
		{"loopback without an admin", false, none, false, true},
		{"loopback without an admin and --no-setup", false, none, true, false},
	}
	for _, tc := range starts {
		t.Run(tc.name+" starts", func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			if tc.nonLoopback {
				nonLoopbackServe(t)
			}
			write(t, tc.creds)
			args := []string{"--web", "--web-addr", "127.0.0.1:0"}
			if tc.noSetup {
				args = append(args, "--no-setup")
			}
			s := startServe(t, args...)
			if got := setupCodeLine.MatchString(s.out.String()); got != tc.code {
				t.Errorf("code line printed %v, want %v:\n%s", got, tc.code, s.out.String())
			}
			if tc.nonLoopback && tc.code {
				s.waitFor(t, setupWarning(s.webAddr(t)))
			}
			if !tc.code && strings.Contains(s.out.String(), "admin setup is open") {
				t.Errorf("a warning without setup:\n%s", s.out.String())
			}
			if tc.creds != none {
				// An admin file is present: /setup is gone.
				if st, _ := webCall(t, http.MethodGet, "https://"+s.webAddr(t)+"/api/v1/setup", ""); st != http.StatusNotFound {
					t.Errorf("GET /api/v1/setup with an admin file: %d", st)
				}
			}
		})
	}
}

// fakeSetupTicker makes serve's setup watcher tick only when the test sends
// on the returned channel, and records the period it asked for.
func fakeSetupTicker(t *testing.T) (chan time.Time, *time.Duration) {
	t.Helper()
	ch := make(chan time.Time, 4)
	var period time.Duration
	orig := newSetupTicker
	newSetupTicker = func(d time.Duration) (<-chan time.Time, func()) {
		period = d
		return ch, func() {}
	}
	t.Cleanup(func() { newSetupTicker = orig })
	return ch, &period
}

// On a non-loopback address the warning is printed at start and on every
// 5-minute tick while setup is open; once an admin appears the close line is
// printed once and the ticks print nothing more. The code is never part of
// either.
func TestServeSetupWarningAndCloseLine(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	nonLoopbackServe(t)
	tick, period := fakeSetupTicker(t)
	s := startServe(t, "--web", "--web-addr", "127.0.0.1:0")
	warning := setupWarning(s.webAddr(t))
	s.waitFor(t, warning)
	tick <- time.Now()
	deadline := time.Now().Add(onlineDeadline)
	for strings.Count(s.out.String(), warning) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("no warning on the tick:\n%s", s.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// read only now: the hub sets it before it takes the tick
	if *period != 5*time.Minute {
		t.Errorf("ticker period %s, want 5m", *period)
	}
	writeTestAdmin(t, s.dir)
	tick <- time.Now()
	s.waitFor(t, "admin setup closed: an admin exists\n")
	select {
	case tick <- time.Now():
	default:
	}
	time.Sleep(100 * time.Millisecond)
	out := s.out.String()
	if n := strings.Count(out, warning); n != 2 {
		t.Errorf("%d warnings, want 2 (start and one tick):\n%s", n, out)
	}
	if n := strings.Count(out, "admin setup closed:"); n != 1 {
		t.Errorf("%d close lines, want 1:\n%s", n, out)
	}
	code := setupCodeLine.FindStringSubmatch(out)
	if code == nil || strings.Count(out, code[1]) != 1 {
		t.Errorf("the code is printed other than on its line:\n%s", out)
	}
}

// fakeSetupHandle is a remote.SetupHandle whose state the test sets.
type fakeSetupHandle struct {
	mu     sync.Mutex
	view   agent.SetupView
	closed chan struct{}
}

func (f *fakeSetupHandle) TakeCode() (string, time.Time) { return "", time.Time{} }

func (f *fakeSetupHandle) Status() agent.SetupView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view
}

func (f *fakeSetupHandle) Closed() <-chan struct{} { return f.closed }

func (f *fakeSetupHandle) close(reason string) {
	f.mu.Lock()
	f.view = agent.SetupView{State: "expired", Reason: reason}
	f.mu.Unlock()
	close(f.closed)
}

// The close line is printed once for each reason, and no warning follows a
// close; a loopback hub never gets the warning.
func TestWatchSetupCloseLinePerReason(t *testing.T) {
	for _, reason := range []string{"an admin exists", "the setup code expired", "the setup code was disabled"} {
		t.Run(reason, func(t *testing.T) {
			tick, _ := fakeSetupTicker(t)
			h := &fakeSetupHandle{view: agent.SetupView{State: "open"}, closed: make(chan struct{})}
			var out syncBuffer
			stop := watchSetup(&out, h, "10.0.0.5:7780", true)
			tick <- time.Now()
			h.close(reason)
			deadline := time.Now().Add(onlineDeadline)
			for !strings.Contains(out.String(), "admin setup closed:") {
				if time.Now().After(deadline) {
					t.Fatalf("no close line:\n%s", out.String())
				}
				time.Sleep(5 * time.Millisecond)
			}
			stop()
			stop()
			if got, want := strings.Count(out.String(), "admin setup closed: "+reason+"\n"), 1; got != want {
				t.Errorf("close lines %d, want %d:\n%s", got, want, out.String())
			}
			if n := strings.Count(out.String(), "WARNING: admin setup is open on https://10.0.0.5:7780 (not loopback)"); n < 1 || n > 2 {
				t.Errorf("%d warnings:\n%s", n, out.String())
			}
		})
	}
	t.Run("loopback", func(t *testing.T) {
		tick, _ := fakeSetupTicker(t)
		h := &fakeSetupHandle{view: agent.SetupView{State: "open"}, closed: make(chan struct{})}
		var out syncBuffer
		stop := watchSetup(&out, h, "127.0.0.1:7780", false)
		tick <- time.Now()
		time.Sleep(50 * time.Millisecond)
		stop()
		if strings.Contains(out.String(), "WARNING") {
			t.Errorf("loopback warning:\n%s", out.String())
		}
	})
}

// serve prepares the admin id before the hub starts, and a failure stops it
// with the fixed text without starting a hub; a file that vanished under the
// lock is such a failure. Without a creds file nothing is asked.
func TestServeEnsureAdminIDBeforeTheHub(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"lock busy", admin.ErrCredsBusy, "cannot start: could not prepare admin-creds.json (" + admin.ErrCredsBusy.Error() + "); make sure no other envmgr command is using this home, then start again"},
		{"vanished", admin.ErrCredsNotExist, "cannot start: could not prepare admin-creds.json (the file disappeared while it was being read); make sure no other envmgr command is using this home, then start again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			fakeSystemSignals(t)
			dir, err := agent.ParentDir()
			if err != nil {
				t.Fatal(err)
			}
			writeTestAdmin(t, dir)
			hubRunning := make(chan bool, 1)
			orig := ensureAdminID
			ensureAdminID = func(d string) (string, error) {
				_, err := agent.ReadAdminInfo(d)
				hubRunning <- err == nil
				return "", tc.err
			}
			t.Cleanup(func() { ensureAdminID = orig })
			var out syncBuffer
			err = runContext(ctx.Background(), &out, "parent", "serve", "--addr", "127.0.0.1:0")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("serve: %v, want %q", err, tc.want)
			}
			select {
			case up := <-hubRunning:
				if up {
					t.Error("EnsureAdminID ran after the hub started")
				}
			default:
				t.Fatal("serve never called EnsureAdminID")
			}
			if _, err := agent.ReadAdminInfo(dir); !errors.Is(err, agent.ErrHubNotRunning) {
				t.Errorf("a hub started: %v", err)
			}
		})
	}
	t.Run("no creds file", func(t *testing.T) {
		t.Setenv("ENVMGR_HOME", t.TempDir())
		called := false
		orig := ensureAdminID
		ensureAdminID = func(string) (string, error) { called = true; return "", nil }
		t.Cleanup(func() { ensureAdminID = orig })
		startServe(t)
		if called {
			t.Error("EnsureAdminID was asked without a creds file")
		}
	})
}

// A creds file made before phase G gets its admin id when serve starts.
//
// Depends on wp-auth: EnsureAdminID's body (the C0 stub returns the file's
// id without writing one).
func TestServeMigratesAPreGCredsFile(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	writeTestAdmin(t, dir)
	c, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	c.AdminID = ""
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "adminId")
	b, _ = json.Marshal(m)
	writeCredsFile(t, dir, string(b))
	startServe(t)
	got, err := admin.LoadCreds(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(got.AdminID) {
		t.Errorf("admin id after serve: %q, want 32 hex characters", got.AdminID)
	}
}
