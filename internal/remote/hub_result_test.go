package remote

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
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
		// U+2028 (line separator) and U+2029 (paragraph separator), as UTF-8
		// bytes: line breaks to some log viewers.
		{"one\xe2\x80\xa8two\xe2\x80\xa9three", 256, "one two three"},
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
// free of control and format characters and line or paragraph separators.
func assertClean(t *testing.T, what, s string, max int) {
	t.Helper()
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		t.Fatalf("%s: %d bytes (max %d), valid UTF-8 %v", what, len(s), max, utf8.ValidString(s))
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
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
	// Terminal escapes, a bell, a line break, a right-to-left override and a
	// line separator (U+202E and U+2028 as UTF-8 bytes) and far more than the
	// caps.
	hostile := "\x1b[2J\x1b]0;owned\x07line1\r\nline2\xe2\x80\xae\xe2\x80\xa8" + strings.Repeat("é", 2000)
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
// took on the returned channel; the returned stop ends it. stop lets the poll
// in flight end by itself (at most PollTimeout) instead of cancelling it: the
// hub may see a cancelled request only after stop returned, and that dead
// poll could still take the test's next job.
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
	quit := make(chan struct{})
	quitting := func() bool {
		select {
		case <-quit:
			return true
		default:
			return ctx.Err() != nil
		}
	}
	go func() {
		defer close(stopped)
		for !quitting() {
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
	var once sync.Once
	return taken, func() { once.Do(func() { close(quit) }); <-stopped }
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

	// The child was handed the write: the timeout says it may have landed
	// (C10 #7).
	_, err := e.admin.Relay("mute", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
	if err == nil || err.Error() != ErrRelayNoAnswer.Error() {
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

// TestRelayTimeoutAfterCloseFiresNothing: a write the child was handed and
// never answered, whose relay times out after the hub was closed, fires no
// operation.failed: a stopped hub reports nothing, as for a write whose
// caller left (writeUnanswered). Panel relays run on context.Background(),
// so they can time out after Close. The same write on a running hub fires
// operation.failed (TestRelayTimeoutEvent).
func TestRelayTimeoutAfterCloseFiresNothing(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		// Room for the hand-over and the close under a loaded race run.
		cfg.RelayTimeout = 2 * time.Second
		cfg.OfflineAfter = 10 * time.Second
	})
	c := joinChild(t, e.invite(t, "closing", RoleReadWrite), "")
	taken, stop := muteChild(t, e, c)
	hub := e.rh.Hub
	relayed := make(chan error, 1)
	go func() {
		_, err := hub.Relay(context.Background(), "closing", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
		relayed <- err
	}()
	select {
	case <-taken:
	case <-time.After(5 * time.Second):
		t.Fatal("the child never got the job")
	}
	stop()
	_ = e.rh.Close()
	hub.mu.Lock()
	waiting := len(hub.jobs)
	hub.mu.Unlock()
	if waiting != 1 {
		t.Fatalf("%d jobs waiting when the hub closed, want the handed-over write (the relay timed out too early)", waiting)
	}

	select {
	case err := <-relayed:
		if !errors.Is(err, ErrRelayTimeout) {
			t.Fatalf("relay after the close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the relay never ended")
	}
	if got := n.of("operation.failed", "closing"); len(got) != 0 {
		t.Fatalf("a closed hub reported the unanswered write: %+v", got)
	}
	hub.mu.Lock()
	pending := len(hub.jobs)
	hub.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d jobs still pending after the timeout", pending)
	}
	assertNamesOnly(t, n, sentinelValue)
}

// TestRelayCallerGone: a write the child was handed is still accounted for
// when the relay's caller stops waiting (an aborted panel request): a late
// answer fires its events like any answer (profile.changed, not a failure),
// and no answer at all fires operation.failed when the relay window ends. A
// read, and a write no poll took yet, are dropped: nothing fires, and the
// dropped write never reaches the child. The old hub dropped them all, so a
// write applied after the caller left reported nothing.
func TestRelayCallerGone(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		// Room for the hand-over and the late answer under a loaded
		// race run; the unanswered delete waits out one window.
		cfg.RelayTimeout = 2 * time.Second
		cfg.OfflineAfter = 10 * time.Second
	})
	c := joinChild(t, e.invite(t, "away", RoleReadWrite), "")
	taken, stop := muteChild(t, e, c)
	hub := e.rh.Hub
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(job Job, res Result) error {
		_, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+job.ID, c.binding.Credential, res, nil)
		return err
	}
	// leaveAfterHandover relays job, waits until the child took it, then
	// stops waiting and returns the job as the child got it.
	leaveAfterHandover := func(job Job) Job {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ret := make(chan error, 1)
		go func() {
			_, err := hub.Relay(ctx, "away", job)
			ret <- err
		}()
		var got Job
		select {
		case got = <-taken:
		case <-time.After(5 * time.Second):
			t.Fatal("the child never got the job")
		}
		cancel()
		if err := <-ret; !errors.Is(err, context.Canceled) {
			t.Fatalf("relay after its caller left: %v", err)
		}
		return got
	}

	// A late answer to a write fires its events as usual.
	job := leaveAfterHandover(Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
	if err := answer(job, Result{OK: true}); err != nil {
		t.Fatalf("late answer to a write: %v", err)
	}
	changed := n.of("profile.changed", "away")
	if len(changed) != 1 || !sameFields(changed[0].fields, map[string]string{"machine": "away", "profile": "dev", "variable": "API_URL"}) {
		t.Fatalf("profile.changed events: %+v", changed)
	}

	// No answer: operation.failed once the window ends; an answer after
	// that is refused and fires nothing.
	job = leaveAfterHandover(Job{Op: OpDelete, Args: JobArgs{Profile: "dev"}})
	failed := n.waitCount(t, "operation.failed", "away", 1)
	if !sameFields(failed[0].fields, map[string]string{"machine": "away", "op": OpDelete, "profile": "dev", "error": errNoAnswer}) {
		t.Fatalf("operation.failed: %+v", failed[0].fields)
	}
	if err := answer(job, Result{OK: true}); StatusOf(err) != http.StatusNotFound {
		t.Fatalf("answer after the window: %v", err)
	}

	// A read the child holds is dropped at once.
	job = leaveAfterHandover(Job{Op: OpList})
	if err := answer(job, Result{OK: true}); StatusOf(err) != http.StatusNotFound {
		t.Fatalf("late answer to a read: %v", err)
	}

	// A write still queued (the child stopped polling, still online) is
	// dropped and never reaches the child when it polls again.
	stop()
	waitFor(t, func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		conn := hub.conns["away"]
		return conn != nil && conn.polling == 0
	})
	ctx, cancel := context.WithCancel(context.Background())
	ret := make(chan error, 1)
	go func() {
		_, err := hub.Relay(ctx, "away", Job{Op: OpPut, Args: JobArgs{Profile: "never", Vars: map[string]string{}}})
		ret <- err
	}()
	waitFor(t, func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.jobs) == 1
	})
	cancel()
	if err := <-ret; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued relay after its caller left: %v", err)
	}
	hub.mu.Lock()
	pending := len(hub.jobs)
	hub.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d jobs still pending after the caller of a queued write left", pending)
	}
	again, stopAgain := muteChild(t, e, c)
	select {
	case j := <-again:
		t.Fatalf("a dropped write reached the child: %+v", j)
	case <-time.After(1500 * time.Millisecond):
	}
	stopAgain()

	// Every window has closed by now (the set's ended before the delete's,
	// which already reported): the answered set reported no failure on
	// top, and the dropped put nothing at all.
	if got := n.count("profile.changed", "away"); got != 1 {
		t.Fatalf("%d profile.changed events, want the late answer's", got)
	}
	if got := n.count("operation.failed", "away"); got != 1 {
		t.Fatalf("%d operation.failed events, want the unanswered write's", got)
	}
	assertNamesOnly(t, n, sentinelValue)
}

// TestRelayRefusalsFireNothing: relays that end before anything reaches a
// child fire no event: the ones the hub refuses (offline, read-only, no
// grant, a full queue) and a queued job that a revoke ends when a poll takes
// it.
func TestRelayRefusalsFireNothing(t *testing.T) {
	t.Run("offline, read-only, no grant", func(t *testing.T) {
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
	})

	write := Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}}
	// idle returns a hub with one read-write machine, name, that polled a
	// moment ago and has no poll open: online, with nothing taking jobs off
	// its queue. Its poll fired machine.online; the cases check that nothing
	// else fires.
	idle := func(t *testing.T, name string) (*Hub, *captureNotifier, *agentConn, AgentRecord, string) {
		t.Helper()
		n := &captureNotifier{}
		h := newTestHub(t, n, &fakeTimers{}, nil)
		rec, cred := enrollAgent(t, h.state, name, RoleReadWrite)
		c := h.pollBegins(name)
		h.pollEnds(name, c)
		return h, n, c, rec, cred
	}
	pendingJobs := func(h *Hub) int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.jobs)
	}

	t.Run("busy", func(t *testing.T) {
		h, n, c, _, _ := idle(t, "full")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		queued := make(chan error, cap(c.queue))
		for range cap(c.queue) {
			go func() {
				_, err := h.Relay(ctx, "full", write)
				queued <- err
			}()
		}
		waitFor(t, func() bool { return len(c.queue) == cap(c.queue) })

		if _, err := h.Relay(context.Background(), "full", write); err == nil || !strings.Contains(err.Error(), "busy") {
			t.Fatalf("relay to a full queue: %v", err)
		}
		if got := pendingJobs(h); got != cap(c.queue) {
			t.Fatalf("%d jobs pending after the busy refusal, want only the %d queued", got, cap(c.queue))
		}
		wantEvents(t, n, "full", "machine.online")

		// The queued writes never reached the child either: their callers
		// leave, and they go without an event.
		cancel()
		for range cap(c.queue) {
			if err := <-queued; !errors.Is(err, context.Canceled) {
				t.Fatalf("queued relay after its caller left: %v", err)
			}
		}
		if got := pendingJobs(h); got != 0 {
			t.Fatalf("%d jobs still pending", got)
		}
		wantEvents(t, n, "full", "machine.online")
		if got := n.all(); len(got) != 1 {
			t.Fatalf("events: %+v", got)
		}
		assertNamesOnly(t, n, sentinelValue)
	})

	t.Run("revoked while queued", func(t *testing.T) {
		h, n, c, rec, cred := idle(t, "gone")
		type outcome struct {
			res Result
			err error
		}
		relayed := make(chan outcome, 1)
		go func() {
			res, err := h.Relay(context.Background(), "gone", write)
			relayed <- outcome{res, err}
		}()
		waitFor(t, func() bool { return len(c.queue) == 1 })
		if err := h.state.Revoke("gone"); err != nil {
			t.Fatal(err)
		}

		// A long-poll the hub authenticated just before the revoke finds the
		// job queued. It checks the credential again before it hands the job
		// over: the revoke wins, and the job ends there.
		req := httptest.NewRequest(http.MethodGet, "/v1/agent/poll", nil)
		req.Header.Set("Authorization", "Bearer "+cred)
		w := httptest.NewRecorder()
		h.poll(w, req, rec)
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), sentinelValue) {
			t.Fatalf("poll after the revoke: %d %s", w.Code, w.Body)
		}
		select {
		case out := <-relayed:
			if out.err != nil || out.res.OK || !strings.Contains(out.res.Error, "not authorized") {
				t.Fatalf("relay ended by the revoke: %+v %v", out.res, out.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the relay never ended")
		}
		if got := pendingJobs(h); got != 0 {
			t.Fatalf("%d jobs still pending", got)
		}
		wantEvents(t, n, "gone", "machine.online")
		if got := n.all(); len(got) != 1 {
			t.Fatalf("events: %+v", got)
		}
		assertNamesOnly(t, n, sentinelValue)
	})
}
