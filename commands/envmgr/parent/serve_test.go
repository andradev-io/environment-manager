package parent

import (
	"bytes"
	ctx "context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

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
	if _, err := startServedHub(st, "127.0.0.1:99999", agent.WebConfig{}, log.New(io.Discard, "", 0)); err == nil {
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
