package remote

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func TestCleanText(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"profile \"dev\" not found", 256, "profile \"dev\" not found"},
		{"a\x1b[31mred\x07\r\n\tb\x7f\u0085c", 256, "a [31mred    b  c"},
		// U+202E (right-to-left override), U+200B (zero width space), U+FEFF
		// (byte order mark), as UTF-8 bytes.
		{"left\xe2\x80\xaeright\xe2\x80\x8bzero\xef\xbb\xbf", 256, "left right zero "},
		{"bad\xffutf8", 256, "bad utf8"},
		{"ééé", 5, "éé"}, // cut on a character boundary
		{"abcdef", 3, "abc"},
		{"abc", 0, ""},
		{"", 10, ""},
	}
	for _, c := range cases {
		if got := cleanText(c.in, c.max); got != c.want {
			t.Errorf("cleanText(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}

// assertClean fails unless s is valid UTF-8, at most max bytes, non-empty and
// free of control and format characters.
func assertClean(t *testing.T, what, s string, max int) {
	t.Helper()
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		t.Fatalf("%s: %d bytes (max %d), valid UTF-8 %v", what, len(s), max, utf8.ValidString(s))
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("%s holds %U", what, r)
		}
	}
}

// TestChildErrorSanitizedAndCapped: a child's error text reaches the relay's
// caller with control characters replaced and capped at 1024 bytes, and
// operation.failed carries machine, op, profile and that text capped at 256
// bytes (D15).
func TestChildErrorSanitizedAndCapped(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })
	c := joinChild(t, e.invite(t, "noisy", RoleReadWrite), "")
	// Terminal escapes, a bell, a line break, a right-to-left override
	// (U+202E as UTF-8 bytes) and far more than the caps.
	hostile := "\x1b[2J\x1b]0;owned\x07line1\r\nline2\xe2\x80\xae" + strings.Repeat("é", 2000)
	hostileChild(t, e, c, func(Job) Result { return Result{Error: hostile, Code: "bad\x1bcode"} })

	res, err := e.admin.Relay("noisy", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
	if err != nil || res.OK {
		t.Fatalf("relay: %+v %v", res, err)
	}
	assertClean(t, "relay error", res.Error, maxResultErrorBytes)
	assertClean(t, "relay code", res.Code, maxResultCodeBytes)
	if !strings.Contains(res.Error, "line1  line2") {
		t.Fatalf("relay error lost its text: %.40q", res.Error)
	}

	failed := n.of("operation.failed", "noisy")
	if len(failed) != 1 {
		t.Fatalf("operation.failed events: %d", len(failed))
	}
	f := failed[0].fields
	if f["op"] != OpSet || f["profile"] != "dev" {
		t.Fatalf("operation.failed fields: %v", f)
	}
	if _, ok := f["variable"]; ok {
		t.Fatalf("operation.failed carries a variable: %v", f)
	}
	assertClean(t, "event error", f["error"], maxEventErrorBytes)
	if !strings.HasPrefix(res.Error, f["error"]) {
		t.Fatalf("event error is not the relay error cut short: %q", f["error"])
	}
	if n.count("profile.changed", "noisy") != 0 {
		t.Fatal("a failed set emitted profile.changed")
	}
	assertNamesOnly(t, n, sentinelValue)
}

// slowWriter delays every log line, so concurrent result posts all reach the
// hub before any of them finished (the old handler logged between its lookup
// and its claim).
type slowWriter struct{ delay time.Duration }

func (w slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	return len(p), nil
}

// TestResultClaimedOnce: of several concurrent answers to one job, exactly one
// is taken (204) and reaches the relay, and exactly one event is fired; every
// other post gets 404 and changes nothing.
func TestResultClaimedOnce(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.Logger = log.New(slowWriter{delay: 20 * time.Millisecond}, "", 0)
	})
	c := joinChild(t, e.invite(t, "twice", RoleReadWrite), "")
	hub := e.rh.Hub
	// A job the hub waits for, registered as Relay does.
	pj := &pendingJob{job: Job{ID: randomID(16), Op: OpSet, Args: JobArgs{Profile: "dev", Var: "K"}}, agent: "twice", done: make(chan Result, 1)}
	hub.mu.Lock()
	hub.jobs[pj.job.ID] = pj
	hub.mu.Unlock()

	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const posts = 8
	statuses := make([]int, posts)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range posts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res := Result{Error: fmt.Sprintf("answer %d", i)}
			status, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+pj.job.ID, c.binding.Credential, res, nil)
			if err != nil {
				status = StatusOf(err)
			}
			statuses[i] = status
		}()
	}
	close(start)
	wg.Wait()

	winner := -1
	for i, s := range statuses {
		switch s {
		case http.StatusNoContent:
			if winner >= 0 {
				t.Fatalf("answers %d and %d both taken: %v", winner, i, statuses)
			}
			winner = i
		case http.StatusNotFound:
		default:
			t.Fatalf("post %d: status %d", i, s)
		}
	}
	if winner < 0 {
		t.Fatalf("no answer taken: %v", statuses)
	}
	select {
	case res := <-pj.done:
		if res.Error != fmt.Sprintf("answer %d", winner) {
			t.Fatalf("relay got %q, the taken answer was %d", res.Error, winner)
		}
	default:
		t.Fatal("the relay got no answer")
	}
	if got := n.count("operation.failed", "twice"); got != 1 {
		t.Fatalf("%d operation.failed events for one job", got)
	}
	hub.mu.Lock()
	_, still := hub.jobs[pj.job.ID]
	hub.mu.Unlock()
	if still {
		t.Fatal("the answered job is still pending")
	}
}

// muteChild takes every job it polls and never answers. It sends the jobs it
// took on the returned channel; cancel stops it.
func muteChild(t *testing.T, e *hubEnv, c *child) (<-chan Job, context.CancelFunc) {
	t.Helper()
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	taken := make(chan Job, 8)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for ctx.Err() == nil {
			var job Job
			status, err := doJSON(ctx, cl, http.MethodGet, "https://"+e.rh.PublicAddr+"/v1/agent/poll", c.binding.Credential, nil, &job)
			if err == nil && status == http.StatusOK {
				taken <- job
			}
		}
	}()
	waitFor(t, func() bool {
		st, _ := e.admin.Agents()
		return len(st) == 1 && st[0].Online
	})
	return taken, func() { cancel(); <-stopped }
}

// TestRelayTimeoutEvent (HUB-07): a write the child was handed and never
// answered fires operation.failed "no answer before the timeout"; a late
// answer is refused and fires nothing; a read that times out and a write
// that never left the hub fire nothing.
func TestRelayTimeoutEvent(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.RelayTimeout = 500 * time.Millisecond
		cfg.OfflineAfter = 5 * time.Second
	})
	c := joinChild(t, e.invite(t, "mute", RoleReadWrite), "")
	taken, stop := muteChild(t, e, c)

	_, err := e.admin.Relay("mute", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
	if err == nil || err.Error() != ErrRelayTimeout.Error() {
		t.Fatalf("relay: %v", err)
	}
	job := <-taken
	failed := n.of("operation.failed", "mute")
	want := map[string]string{"machine": "mute", "op": OpSet, "profile": "dev", "error": errNoAnswer}
	if len(failed) != 1 || !sameFields(failed[0].fields, want) {
		t.Fatalf("operation.failed events: %+v", failed)
	}

	// The answer comes too late: refused, no event.
	cl, _ := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	_, err = doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+job.ID, c.binding.Credential, Result{OK: true}, nil)
	if StatusOf(err) != http.StatusNotFound {
		t.Fatalf("late answer: %v", err)
	}

	// A read that times out: no event.
	if _, err := e.admin.Relay("mute", Job{Op: OpList}); err == nil {
		t.Fatal("list answered")
	}
	<-taken

	// The child stops polling but is still online (inside the window): the
	// write waits in the queue, never leaves the hub, and fires nothing.
	stop()
	hub := e.rh.Hub
	waitFor(t, func() bool { // the hub has seen the last poll end
		hub.mu.Lock()
		defer hub.mu.Unlock()
		conn := hub.conns["mute"]
		return conn != nil && conn.polling == 0
	})
	if _, err := e.admin.Relay("mute", Job{Op: OpDelete, Args: JobArgs{Profile: "dev"}}); err == nil || err.Error() != ErrRelayTimeout.Error() {
		t.Fatalf("relay to a child not polling: %v", err)
	}
	if got := len(n.of("operation.failed", "mute")); got != 1 {
		t.Fatalf("%d operation.failed events, want only the delivered write's", got)
	}
	if got := n.count("profile.changed", "mute"); got != 0 {
		t.Fatalf("%d profile.changed events", got)
	}
	assertNamesOnly(t, n, sentinelValue)
}

// TestRelayRefusalsFireNothing: relays the hub refuses before anything
// reaches a child (offline, read-only, no grant) fire no event.
func TestRelayRefusalsFireNothing(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })
	joinChild(t, e.invite(t, "ro", RoleReadOnly), "")
	if _, err := e.admin.Relay("ro", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "K", Value: ptr("v")}}); err == nil {
		t.Fatal("read-only child accepted a write")
	}
	if _, err := e.admin.Relay("ro", Job{Op: OpHostsList}); err == nil {
		t.Fatal("hosts job without the grant accepted")
	}
	if _, err := e.admin.Relay("ro", Job{Op: OpList}); err == nil {
		t.Fatal("offline child answered")
	}
	if got := n.all(); len(got) != 0 {
		t.Fatalf("refusals fired events: %+v", got)
	}
}
