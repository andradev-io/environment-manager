package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Asynchronous activation (phase 2, E1): a profile with secret references or
// a config-server source is resolved in a command, the screen keeps working,
// esc cancels and the work function returns, and Shutdown waits for it.

// blockingProvider blocks its first `block` reads until their context ends;
// later reads answer like tuiProvider.
type blockingProvider struct {
	block    int
	mu       sync.Mutex
	calls    int
	started  chan struct{}
	returned chan struct{}
}

func newBlockingProvider(block int) *blockingProvider {
	return &blockingProvider{block: block, started: make(chan struct{}, 8), returned: make(chan struct{}, 8)}
}

func (p *blockingProvider) Name() string { return profile.ProviderGopass }

func (p *blockingProvider) Read(ctx context.Context, refs map[string]profile.SecretRef, opts secrets.Options) (map[string]string, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	if n > p.block {
		return (&tuiProvider{}).Read(ctx, refs, opts)
	}
	p.started <- struct{}{}
	<-ctx.Done()
	p.returned <- struct{}{}
	return nil, ctx.Err()
}

func (p *blockingProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// runHeld runs the held commands concurrently, like the Bubble Tea loop, and
// returns a channel with their messages.
func (h *harness) runHeld() <-chan tea.Msg {
	cmds := h.held
	h.held = nil
	ch := make(chan tea.Msg, len(cmds))
	for _, c := range cmds {
		go func() { ch <- c() }()
	}
	return ch
}

func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func recvMsg(t *testing.T, ch <-chan tea.Msg, what string) tea.Msg {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return nil
	}
}

func TestActivationKeepsTheScreenAliveAndEscCancels(t *testing.T) {
	p := newBlockingProvider(1)
	h := newSecretsHarness(t, shell.Bash, false, p)
	h.hold = true
	h.keys("enter")
	if len(h.held) != 1 || h.screen().mode != modeActivating {
		t.Fatalf("held %d mode %v", len(h.held), h.screen().mode)
	}
	msgs := h.runHeld()
	waitSignal(t, p.started, "the read to start")

	// The first frame after enter and every one after it draws at once.
	v := h.view()
	for _, want := range []string{"Activating dev", "Reading 2 secret references (never prompts)", "(secrets give up after 15s)", "esc cancel", "ctrl+c quit"} {
		if !strings.Contains(v, want) {
			t.Fatalf("%q missing:\n%s", want, v)
		}
	}
	assertNoSecretShown(t, v)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	checkFits(t, h.view(), 80, 24, "activating after resize")

	// Every other key is ignored: no second activation, no edit, no quit.
	h.keys("enter", "a", "q", "x", "D", "d", "tab", "?", "n")
	if h.quit || len(h.held) != 0 || h.screen().mode != modeActivating || h.app.showHelp {
		t.Fatalf("quit=%v held=%d mode=%v help=%v", h.quit, len(h.held), h.screen().mode, h.app.showHelp)
	}
	if got, _ := h.store.Get("dev"); len(got.Secrets) != 2 || len(got.Vars) != 1 {
		t.Fatalf("profile changed during activation: %+v", got)
	}

	h.keys("esc")
	if msg, isErr := h.status(); isErr || msg != `activation of "dev" cancelled; nothing was changed` {
		t.Fatalf("status %q err=%v", msg, isErr)
	}
	if h.screen().mode != modeNormal || h.quit {
		t.Fatalf("mode %v quit %v", h.screen().mode, h.quit)
	}
	waitSignal(t, p.returned, "the provider to return after esc")
	late := recvMsg(t, msgs, "the work function to return")

	// The late result of the cancelled read is dropped.
	h.send(late)
	if h.quit || h.app.Result() != (Result{}) || h.screen().mode != modeNormal {
		t.Fatalf("late result used: quit=%v result=%+v", h.quit, h.app.Result())
	}
	if msg, _ := h.status(); !strings.Contains(msg, "cancelled") {
		t.Fatalf("status replaced by the late result: %q", msg)
	}
	if n := h.app.env.jobs.running(); n != 0 {
		t.Fatalf("%d jobs still running", n)
	}
	start := time.Now()
	if err := h.app.Shutdown(5 * time.Second); err != nil || time.Since(start) > time.Second {
		t.Fatalf("Shutdown = %v after %s", err, time.Since(start))
	}
}

func TestCtrlCDuringActivationQuitsWithoutOutput(t *testing.T) {
	p := newBlockingProvider(1)
	h := newSecretsHarness(t, shell.PowerShell, false, p)
	h.hold = true
	h.keys("enter")
	msgs := h.runHeld()
	waitSignal(t, p.started, "the read to start")
	h.hold = false
	h.keys("ctrl+c")
	if !h.quit || h.app.Result() != (Result{}) {
		t.Fatalf("quit=%v result=%+v", h.quit, h.app.Result())
	}
	// Quitting cancels at once; Shutdown only waits.
	waitSignal(t, p.returned, "the provider to return after ctrl+c")
	start := time.Now()
	if err := h.app.Shutdown(3 * time.Second); err != nil || time.Since(start) > 2*time.Second {
		t.Fatalf("Shutdown = %v after %s", err, time.Since(start))
	}
	recvMsg(t, msgs, "the work function to return")
}

func TestEscThenEnterUsesOnlyTheNewRead(t *testing.T) {
	p := newBlockingProvider(1)
	h := newSecretsHarness(t, shell.Bash, false, p)
	h.hold = true
	h.keys("enter")
	first := h.runHeld()
	waitSignal(t, p.started, "the first read")
	h.keys("esc", "enter")
	if len(h.held) != 1 || h.screen().mode != modeActivating {
		t.Fatalf("second activation not started: held %d mode %v", len(h.held), h.screen().mode)
	}
	// The cancelled read returns while the second one runs: dropped.
	h.send(recvMsg(t, first, "the first work function"))
	if h.quit || h.screen().mode != modeActivating {
		t.Fatalf("stale result ended the second activation: quit=%v mode=%v", h.quit, h.screen().mode)
	}
	second := h.held[0]
	h.held, h.hold = nil, false
	h.run(second)
	res := h.app.Result()
	if !h.quit || !strings.Contains(res.Code, "export API_KEY='"+tuiAPISecret+"'") || p.callCount() != 2 {
		t.Fatalf("quit=%v calls=%d result %+v", h.quit, p.callCount(), res.Action)
	}
}

func TestActivationCancelledBeforeItStartsReadsNothing(t *testing.T) {
	p := &tuiProvider{}
	h := newSecretsHarness(t, shell.Bash, false, p)
	h.hold = true
	h.keys("enter", "esc")
	if len(h.held) != 1 {
		t.Fatalf("held %d", len(h.held))
	}
	if msg := h.held[0](); msg != nil {
		t.Fatalf("cancelled command yielded %v", msg)
	}
	if p.calls != 0 || h.app.env.jobs.running() != 0 {
		t.Fatalf("calls=%d running=%d", p.calls, h.app.env.jobs.running())
	}
}

func TestActivationDoneMessageNeverFormatsValues(t *testing.T) {
	m := activationDoneMsg{gen: 7, resolved: profile.Profile{Name: "dev", Vars: map[string]string{"API_KEY": tuiAPISecret}}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		assertNoSecretShown(t, fmt.Sprintf(verb, m))
	}
	var msg tea.Msg = m
	assertNoSecretShown(t, fmt.Sprintf("%v %#v", msg, msg))
}

func TestActivatingViewFitsAnySize(t *testing.T) {
	sizes := [][2]int{{120, 40}, {80, 24}, {60, 15}, {59, 14}, {40, 10}, {30, 8}, {24, 6}, {20, 5}, {10, 3}}
	for _, sz := range sizes {
		h := newSecretsHarness(t, shell.Bash, false, &tuiProvider{})
		h.hold = true
		h.app.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		h.keys("enter")
		checkFits(t, h.view(), sz[0], sz[1], "activating")
		if sz[0] >= tinyWidth && sz[1] >= tinyHeight {
			if body := h.screen().View(sz[0], sz[1]-3); !strings.Contains(body, "esc cancel") {
				t.Errorf("%v: esc cancel dropped:\n%s", sz, body)
			}
		}
	}
}

func TestActivationTicksOnlyWhileRunning(t *testing.T) {
	h := newSecretsHarness(t, shell.Bash, false, newBlockingProvider(1))
	ticks := 0
	h.app.env.tick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		if d != time.Second {
			t.Fatalf("tick every %s", d)
		}
		ticks++
		return func() tea.Msg { return fn(time.Now()) }
	}
	h.hold = true
	h.keys("enter")
	gen := h.screen().act.job.gen
	if ticks != 1 {
		t.Fatalf("ticks %d", ticks)
	}
	h.send(activationTickMsg{gen: gen})
	h.send(activationTickMsg{gen: gen + 1}) // not ours
	if ticks != 2 {
		t.Fatalf("ticks %d", ticks)
	}
	h.keys("esc")
	h.send(activationTickMsg{gen: gen})
	if ticks != 2 {
		t.Fatalf("tick re-armed after cancel: %d", ticks)
	}
}

// newSecretHostsHarness: "dev" has a reference and a hosts entry.
func newSecretHostsHarness(t *testing.T, provider secrets.Provider) (*harness, string) {
	t.Helper()
	h, hf := newHostsHarness(t, false)
	if err := h.store.SetSecret("dev", "API_KEY", tuiAPIRef); err != nil {
		t.Fatal(err)
	}
	h.app.env.secrets = provider
	h.screen().reload("")
	return h, hf
}

func TestActivateBothReadsSecretsBeforeWritingHosts(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		h, hf := newSecretHostsHarness(t, &tuiProvider{})
		h.keys("enter", "b")
		res := h.app.Result()
		if !h.quit || !strings.Contains(res.Code, "export API_KEY='"+tuiAPISecret+"'") || !strings.Contains(readHosts(t, hf), "10.0.0.5") {
			t.Fatalf("quit=%v action=%v hosts:\n%s", h.quit, res.Action, readHosts(t, hf))
		}
		if !strings.Contains(res.Message, `activated profile "dev"`) || !strings.Contains(res.Message, "applied hosts") {
			t.Fatalf("message %q", res.Message)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		p := newBlockingProvider(1)
		h, hf := newSecretHostsHarness(t, p)
		h.hold = true
		h.keys("enter", "b")
		msgs := h.runHeld()
		waitSignal(t, p.started, "the read")
		h.keys("esc")
		h.send(recvMsg(t, msgs, "the work function"))
		if h.quit || readHosts(t, hf) != tuiHosts {
			t.Fatalf("quit=%v hosts:\n%s", h.quit, readHosts(t, hf))
		}
	})
	t.Run("read fails", func(t *testing.T) {
		h, hf := newSecretHostsHarness(t, &tuiProvider{err: errors.New("no secret for you")})
		h.keys("enter", "b")
		if h.quit || readHosts(t, hf) != tuiHosts || h.screen().mode != modeNotice {
			t.Fatalf("quit=%v mode=%v hosts:\n%s", h.quit, h.screen().mode, readHosts(t, hf))
		}
	})
}

// newSourceHarness: "cfg" has a config-server source on server and, with
// ref, a secret reference.
func newSourceHarness(t *testing.T, server string, ref bool, lookup KeyLookup, provider secrets.Provider) *harness {
	t.Helper()
	store := &profile.Store{Dir: t.TempDir()}
	norm, err := configsrc.NormalizeServer(server)
	if err != nil {
		t.Fatal(err)
	}
	p := profile.Profile{
		Name:   "cfg",
		Vars:   map[string]string{"LOCAL": "1"},
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: norm, App: "billing", Env: "dev"},
	}
	if ref {
		p.Secrets = map[string]profile.SecretRef{"TOKEN": tuiAPIRef}
	}
	if err := store.Save(p); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: store}
	h.app = New(Options{
		Store:     store,
		Shell:     shell.Bash,
		Lookup:    shell.MapLookup(map[string]string{}),
		Secrets:   provider,
		KeyLookup: lookup,
	})
	h.app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return h
}

func TestHungKeyLookupIsCancelled(t *testing.T) {
	started, returned := make(chan struct{}, 1), make(chan struct{}, 1)
	lookup := func(ctx context.Context, server, app, env string) (string, string, error) {
		started <- struct{}{}
		<-ctx.Done()
		returned <- struct{}{}
		return "", "", ctx.Err()
	}
	provider := &tuiProvider{}
	h := newSourceHarness(t, "https://config.example.test", true, lookup, provider)
	h.hold = true
	h.keys("enter")
	msgs := h.runHeld()
	waitSignal(t, started, "the key lookup")
	if v := h.view(); !strings.Contains(v, "Fetching variables from the config server") || !strings.Contains(v, "Reading 1 secret reference ") {
		t.Fatalf("progress:\n%s", v)
	}
	h.keys("esc")
	waitSignal(t, returned, "the key lookup to return after esc")
	h.send(recvMsg(t, msgs, "the work function"))
	start := time.Now()
	if err := h.app.Shutdown(5 * time.Second); err != nil || time.Since(start) > time.Second {
		t.Fatalf("Shutdown = %v after %s", err, time.Since(start))
	}
	if provider.calls != 0 || h.quit {
		t.Fatalf("gopass asked %d times, quit=%v", provider.calls, h.quit)
	}
}

// TestHungKeyLookupIgnoringContextIsCancelled needs work package B: the
// resolver must honour ctx during the key lookup even when the lookup itself
// ignores it (configsrc.FindKeyContext and the resolver change). Until then
// esc only abandons the goroutine and Shutdown times out.
func TestHungKeyLookupIgnoringContextIsCancelled(t *testing.T) {
	if os.Getenv("ENVMGR_TEST_WP_B") == "" {
		t.Skip("needs phase 2 WP B (context-aware key lookup in internal/resolve); set ENVMGR_TEST_WP_B=1 once it is merged")
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	started := make(chan struct{}, 1)
	lookup := func(context.Context, string, string, string) (string, string, error) {
		started <- struct{}{}
		<-release // ignores ctx, like a locked key store
		return "", "", errors.New("released")
	}
	h := newSourceHarness(t, "https://config.example.test", true, lookup, &tuiProvider{})
	h.hold = true
	h.keys("enter")
	msgs := h.runHeld()
	waitSignal(t, started, "the key lookup")
	h.keys("esc")
	recvMsg(t, msgs, "the work function to return although the lookup hangs")
	if err := h.app.Shutdown(2 * time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestHangingConfigServerIsCancelled(t *testing.T) {
	t.Setenv(configsrc.EnvTimeout, "60s") // only the cancel may end the request
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	lookup := func(context.Context, string, string, string) (string, string, error) { return "k", "test", nil }
	h := newSourceHarness(t, srv.URL, false, lookup, &tuiProvider{})
	h.hold = true
	h.keys("enter")
	msgs := h.runHeld()
	waitSignal(t, arrived, "the request")
	h.keys("esc")
	h.send(recvMsg(t, msgs, "the work function"))
	if err := h.app.Shutdown(time.Second); err != nil || h.quit {
		t.Fatalf("Shutdown = %v quit=%v", err, h.quit)
	}
}

func TestActivationWarningsGoToTheFinalMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	lookup := func(context.Context, string, string, string) (string, string, error) { return "k", "test", nil }
	h := newSourceHarness(t, srv.URL, false, lookup, &tuiProvider{})
	norm, _ := configsrc.NormalizeServer(srv.URL)
	if err := (configsrc.Cache{Dir: h.store.Dir}).Put(norm, "billing", "dev", map[string]string{"REMOTE": "cached"}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	h.keys("enter")
	res := h.app.Result()
	if !h.quit || !strings.Contains(res.Code, "export REMOTE='cached'") {
		t.Fatalf("quit=%v action=%v", h.quit, res.Action)
	}
	lines := strings.Split(res.Message, "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "envmgr: warning:") || !strings.Contains(lines[0], "using the cached copy") || lines[1] != `envmgr: activated profile "cfg" (2 variables)` {
		t.Fatalf("message %q", res.Message)
	}
}

func TestJobs(t *testing.T) {
	t.Run("cancelled before it began", func(t *testing.T) {
		j := newJobs()
		ran := false
		jb, cmd := j.start(func(context.Context, uint64) tea.Msg { ran = true; return "x" })
		j.cancel(jb)
		if msg := cmd(); msg != nil || ran || j.running() != 0 {
			t.Fatalf("msg=%v ran=%v running=%d", msg, ran, j.running())
		}
	})
	t.Run("never executed command does not hold up shutdown", func(t *testing.T) {
		j := newJobs()
		_, cmd := j.start(func(context.Context, uint64) tea.Msg { return "x" })
		start := time.Now()
		if err := j.shutdown(5 * time.Second); err != nil || time.Since(start) > time.Second {
			t.Fatalf("shutdown = %v after %s", err, time.Since(start))
		}
		if msg := cmd(); msg != nil {
			t.Fatalf("ran after shutdown: %v", msg)
		}
	})
	t.Run("start after shutdown", func(t *testing.T) {
		j := newJobs()
		_ = j.shutdown(time.Second)
		_, cmd := j.start(func(context.Context, uint64) tea.Msg { return "x" })
		if msg := cmd(); msg != nil || j.running() != 0 {
			t.Fatalf("msg=%v running=%d", msg, j.running())
		}
	})
	t.Run("work that ignores cancel times out", func(t *testing.T) {
		j := newJobs()
		release, began := make(chan struct{}), make(chan struct{})
		_, cmd := j.start(func(context.Context, uint64) tea.Msg { close(began); <-release; return "x" })
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		<-began
		if err := j.shutdown(50 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "did not stop") {
			t.Fatalf("shutdown = %v", err)
		}
		close(release)
		<-done
		if err := j.shutdown(time.Second); err != nil {
			t.Fatalf("second shutdown = %v", err)
		}
	})
	t.Run("generations differ", func(t *testing.T) {
		j := newJobs()
		a, _ := j.start(func(context.Context, uint64) tea.Msg { return nil })
		b, _ := j.start(func(context.Context, uint64) tea.Msg { return nil })
		if a.gen == b.gen {
			t.Fatal("same generation")
		}
	})
}
