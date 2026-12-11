package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// c10chOutcome is what one relay returned.
type c10chOutcome struct {
	res Result
	err error
}

// c10chRelay runs h.Relay(ctx, agent, job) in the background; its outcome
// arrives on the returned channel.
func c10chRelay(ctx context.Context, h *Hub, agent string, job Job) <-chan c10chOutcome {
	out := make(chan c10chOutcome, 1)
	go func() {
		res, err := h.Relay(ctx, agent, job)
		out <- c10chOutcome{res, err}
	}()
	return out
}

// c10chPending returns how many jobs the hub still waits for.
func c10chPending(h *Hub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.jobs)
}

// c10chQueued returns how many jobs wait in name's queue.
func c10chQueued(h *Hub, name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.conns[name]; c != nil {
		return len(c.queue)
	}
	return 0
}

// TestC10GrantRemovedWhileQueued (C10 #10): a job that needs a grant waits in
// the queue while the admin removes that grant. The poll that takes it off
// the queue was authenticated before the removal (its record still lists the
// grant). The hub refuses the job there: the relay returns the refusal it
// gives a job relayed after the removal (ErrAgentNoHosts or
// ErrAgentNoInventory, which the web answers 403 not_granted), nothing is
// handed to the child and nothing fires. The poll stays open and hands over
// the next job, which needs no removed grant.
func TestC10GrantRemovedWhileQueued(t *testing.T) {
	addEvil := Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.6.6.6", Hostnames: []string{"evil.local"}}}
	dryEvil := addEvil
	dryEvil.Args.DryRun = true
	for _, tc := range []struct {
		name string
		cap  string
		job  Job
		want error
	}{
		{"hosts add", CapHosts, addEvil, ErrAgentNoHosts},
		{"hosts dry run", CapHosts, dryEvil, ErrAgentNoHosts},
		{"hosts list", CapHosts, Job{Op: OpHostsList}, ErrAgentNoHosts},
		{"inventory", CapInventory, Job{Op: OpInventory}, ErrAgentNoInventory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := &captureNotifier{}
			h := newTestHub(t, n, &fakeTimers{}, nil)
			rec, cred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapHosts, CapInventory)
			c := h.pollBegins("kid")
			h.pollEnds("kid", c) // online, with no poll taking jobs off the queue

			refused := c10chRelay(context.Background(), h, "kid", tc.job)
			waitFor(t, func() bool { return c10chQueued(h, "kid") == 1 })
			if err := h.state.RemoveAgentCap("kid", tc.cap); err != nil {
				t.Fatal(err)
			}

			pollCtx, stopPoll := context.WithCancel(context.Background())
			defer stopPoll()
			req := httptest.NewRequest(http.MethodGet, "/v1/agent/poll", nil).WithContext(pollCtx)
			req.Header.Set("Authorization", "Bearer "+cred)
			w := httptest.NewRecorder()
			polled := make(chan struct{})
			go func() {
				defer close(polled)
				h.poll(w, req, rec)
			}()

			var out c10chOutcome
			select {
			case out = <-refused:
			case <-time.After(5 * time.Second):
				stopPoll()
				<-polled
				t.Fatalf("the relay never ended: the poll handed the job to the child (%d %s)", w.Code, w.Body)
			}
			if !errors.Is(out.err, tc.want) || out.res.OK || out.res.Error != "" || out.res.Code != "" {
				t.Fatalf("relay of a job whose grant was removed while it waited: %+v %v, want %v", out.res, out.err, tc.want)
			}
			// The refusal a job relayed after the removal gets at once.
			if _, err := h.Relay(context.Background(), "kid", tc.job); err == nil || err.Error() != out.err.Error() {
				t.Fatalf("relay after the removal: %v, want the same refusal %v", err, out.err)
			}

			// The same poll is still open: it takes the next job.
			nextCtx, leave := context.WithCancel(context.Background())
			defer leave()
			next := c10chRelay(nextCtx, h, "kid", Job{Op: OpList})
			select {
			case <-polled:
			case <-time.After(5 * time.Second):
				t.Fatal("the poll that refused the job never handed over the next one")
			}
			var got Job
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Op != OpList || strings.Contains(w.Body.String(), "evil.local") {
				t.Fatalf("the poll answered %d %s, want the list job alone", w.Code, w.Body)
			}
			leave() // the list job's caller stops waiting: a read is dropped
			if o := <-next; !errors.Is(o.err, context.Canceled) {
				t.Fatalf("the list relay: %+v %v", o.res, o.err)
			}

			if got := c10chPending(h); got != 0 {
				t.Fatalf("%d jobs still pending", got)
			}
			// Nothing reached the child: no operation.failed, no hosts.changed.
			wantEvents(t, n, "kid", "machine.online")
		})
	}
}

// TestC10QueuedRefusalClaimsOnce (C10 #10): a poll's refusal claims the job
// like any answer. When the relay's timer fires just after the refusal, the
// relay still returns the refusal (timedOut hands back what claimed the job,
// and answer turns it into the error), never an empty answer. A refusal that
// comes after the relay gave up changes nothing. Neither fires an event.
func TestC10QueuedRefusalClaimsOnce(t *testing.T) {
	n := &captureNotifier{}
	h := newTestHub(t, n, &fakeTimers{}, nil)
	register := func() *pendingJob {
		pj := &pendingJob{job: Job{ID: randomID(16), Op: OpHostsList}, agent: "kid", done: make(chan Result, 1)}
		h.mu.Lock()
		h.jobs[pj.job.ID] = pj
		h.mu.Unlock()
		return pj
	}

	pj := register()
	h.refuseQueued(pj, ErrAgentNoHosts)
	if res, err := pj.answer(h.timedOut(pj)); !errors.Is(err, ErrAgentNoHosts) || res.OK || res.Error != "" {
		t.Fatalf("relay timer after the refusal: %+v %v, want %v", res, err, ErrAgentNoHosts)
	}

	pj = register()
	if _, err := pj.answer(h.timedOut(pj)); !errors.Is(err, ErrRelayTimeout) {
		t.Fatalf("timed out: %v", err)
	}
	h.refuseQueued(pj, ErrAgentNoHosts)
	if pj.refused != nil || len(pj.done) != 0 {
		t.Fatalf("a refusal after the relay gave up was recorded: %v, %d answers", pj.refused, len(pj.done))
	}
	if got := c10chPending(h); got != 0 {
		t.Fatalf("%d jobs still pending", got)
	}
	if got := n.all(); len(got) != 0 {
		t.Fatalf("events: %+v", got)
	}
}

// c10chHoldWithJob takes h.mu as soon as the hub has registered a job and
// returns that job with h.mu still held: the caller must release it.
func c10chHoldWithJob(t *testing.T, h *Hub) *pendingJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		for _, pj := range h.jobs {
			return pj // h.mu stays held
		}
		h.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the relay never registered its job, or its timer fired before the test held the hub's lock")
		}
		time.Sleep(time.Millisecond)
	}
}

// c10chRelayInTimedOut reports whether a relay started by c10chRelay is
// inside Hub.timedOut: its timer fired and it waits there for h.mu.
func c10chRelayInTimedOut() bool {
	buf := make([]byte, 64<<10)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, ".(*Hub).timedOut(") && strings.Contains(g, "c10chRelay") {
			return true
		}
	}
	return false
}

// TestC10RelayTimerReturnsTheRefusal (C10 #10): Relay itself, through its
// timer branch, returns a poll's refusal that claims the job just as
// RelayTimeout fires. That branch hands what timedOut found (the refusal's
// empty answer) to answer, which turns it into the refusal; without answer
// the caller would get an empty answer and no error, which the panel would
// answer with a 400 carrying no message and audit with an empty error. The
// test holds the hub's lock from before the timer fires until the relay
// waits for it inside timedOut, then, still holding it, claims the job as a
// poll's refuseQueued does, and lets go.
func TestC10RelayTimerReturnsTheRefusal(t *testing.T) {
	n := &captureNotifier{}
	h := newTestHub(t, n, &fakeTimers{}, nil)
	// Room for the test to hold the lock before the relay's timer fires.
	h.cfg.RelayTimeout = time.Second
	enrollAgent(t, h.state, "kid", RoleReadWrite, CapHosts)
	c := h.pollBegins("kid")
	h.pollEnds("kid", c) // online, with no poll taking jobs off the queue

	relayed := c10chRelay(context.Background(), h, "kid", Job{Op: OpHostsList})
	pj := c10chHoldWithJob(t, h)
	held := true
	defer func() {
		if held {
			h.mu.Unlock()
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !c10chRelayInTimedOut() {
		if time.Now().After(deadline) {
			t.Fatal("the relay never reached timedOut: its timer did not fire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A poll takes the job off the queue and refuses it: what refuseQueued
	// does, under the lock the test already holds.
	select {
	case got := <-c.queue:
		if got != pj {
			t.Fatal("the queue held another job")
		}
	default:
		t.Fatal("the job was not in the queue")
	}
	if h.jobs[pj.job.ID] != pj || pj.delivered {
		t.Fatal("the job was claimed or handed over before the refusal")
	}
	delete(h.jobs, pj.job.ID)
	pj.refused = ErrAgentNoHosts
	pj.deliver(Result{})
	held = false
	h.mu.Unlock()

	var out c10chOutcome
	select {
	case out = <-relayed:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never ended")
	}
	if !errors.Is(out.err, ErrAgentNoHosts) || out.res.OK || out.res.Error != "" || out.res.Code != "" {
		t.Fatalf("relay whose timer fired as a poll refused its job: %+v %v, want %v", out.res, out.err, ErrAgentNoHosts)
	}
	if got := c10chPending(h); got != 0 {
		t.Fatalf("%d jobs still pending", got)
	}
	// timedOut found the job claimed: nothing fires for a job that never
	// reached the child.
	wantEvents(t, n, "kid", "machine.online")
}

// TestC10GrantRemovedWhileQueuedRealChild (C10 #10) is the review's case with
// a real child, which keeps the hosts grant in its own parent.json: a
// hosts.add relayed while the child is between polls waits in the queue, the
// admin removes the hosts grant, and the child polls again. The hub refuses
// the job instead of handing it over, so the child's hosts file stays as it
// was and the relay reports the missing grant, not a success.
func TestC10GrantRemovedWhileQueuedRealChild(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.OfflineAfter = 10 * time.Second // online between the two polls
	})
	c := joinChild(t, e.inviteCaps(t, "kid", RoleReadWrite, CapHosts), "")
	if !HasCap(c.binding.Caps, CapHosts) {
		t.Fatalf("binding caps %v", c.binding.Caps)
	}
	_, stop := muteChild(t, e, c)
	stop()
	hub := e.rh.Hub
	waitFor(t, func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		conn := hub.conns["kid"]
		return conn != nil && conn.polling == 0
	})

	add := Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.6.6.6", Hostnames: []string{"evil.local"}}}
	relayed := c10chRelay(context.Background(), hub, "kid", add)
	waitFor(t, func() bool { return c10chQueued(hub, "kid") == 1 })
	if err := e.st.RemoveAgentCap("kid", CapHosts); err != nil {
		t.Fatal(err)
	}

	hf := tempHosts(t)
	c.runHosts(t, e, hf)
	var out c10chOutcome
	select {
	case out = <-relayed:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never ended")
	}
	if !errors.Is(out.err, ErrAgentNoHosts) || out.res.OK {
		t.Fatalf("relay: %+v %v, want %v", out.res, out.err, ErrAgentNoHosts)
	}
	if got := readFile(t, hf); got != hostsFixture {
		t.Fatalf("the child applied a hosts job queued before the grant removal:\n%s", got)
	}
	// The admin client (the CLI) gets the hub's text, as for a job relayed
	// after the removal.
	if _, err := e.admin.Relay("kid", add); err == nil || err.Error() != ErrAgentNoHosts.Error() {
		t.Fatalf("relay after the removal: %v", err)
	}
	if got := readFile(t, hf); got != hostsFixture {
		t.Fatalf("hosts file changed:\n%s", got)
	}
	if got := n.count("hosts.changed", "kid") + n.count("operation.failed", "kid"); got != 0 {
		t.Fatalf("%d job events for jobs that never reached the child: %+v", got, n.all())
	}
	if got := c10chPending(hub); got != 0 {
		t.Fatalf("%d jobs still pending", got)
	}
}
