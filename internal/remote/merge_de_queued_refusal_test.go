package remote

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Merge of phase D (C10 #10, the queued grant re-check) into phase E (one
// dotfiles job per machine, the two-phase dotfiles timer): the poll re-checks
// every job kind on the current record before it hands it over, a dotfiles
// job included, and the hub's refusal comes back from every return path of
// Relay as itself, never as ErrNotDelivered or a timeout.

// mergeDEJob returns the job the hub waits for, the only one.
func mergeDEJob(t *testing.T, h *Hub) *pendingJob {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.jobs) != 1 {
		t.Fatalf("%d jobs pending, want 1", len(h.jobs))
	}
	for _, pj := range h.jobs {
		return pj
	}
	return nil
}

// mergeDEPoll runs kid's long-poll (as the real child would) until ctx ends;
// the returned channel closes when it returned.
func mergeDEPoll(ctx context.Context, d *dfHub) (*httptest.ResponseRecorder, <-chan struct{}) {
	req := httptest.NewRequest(http.MethodGet, "/v1/agent/poll", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+d.cred)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.h.poll(w, req, d.rec)
	}()
	return w, done
}

// A job whose grant goes away while it waits in the queue is refused by the
// poll that takes it: a dotfiles job whose mirror of the child's allowance
// was dropped gets ErrAgentNoDotfiles (not ErrNotDelivered), a hosts job
// whose grant was removed ErrAgentNoHosts (not a timeout). Nothing is handed
// to the child, the dotfiles job in hand ends (the machine takes the next
// relay), no event fires and the hub logs no line for the job. The poll
// stays open.
func TestMergeDEQueuedJobRefusedAtPoll(t *testing.T) {
	for _, tc := range []struct {
		name string
		job  Job
		drop func(d *dfHub) error
		want error
	}{
		{"dotfiles pull, mirror dropped", dfJob(OpDotfilesPull), func(d *dfHub) error { return d.st.SetLocalCap(d.rec, CapDotfiles, false) }, ErrAgentNoDotfiles},
		{"dotfiles status, mirror dropped", dfJob(OpDotfilesStatus), func(d *dfHub) error { return d.st.SetLocalCap(d.rec, CapDotfiles, false) }, ErrAgentNoDotfiles},
		{"dotfiles link, mirror dropped", dfJob(OpDotfilesLink), func(d *dfHub) error { return d.st.SetLocalCap(d.rec, CapDotfiles, false) }, ErrAgentNoDotfiles},
		{"hosts add, grant removed", Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.6.6.6", Hostnames: []string{"evil.local"}}}, func(d *dfHub) error { return d.st.RemoveAgentCap("kid", CapHosts) }, ErrAgentNoHosts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDotfilesHub(t, dfOpts{mirror: true, caps: []string{CapInventory, CapHosts}})
			c := d.h.pollBegins("kid")
			d.h.pollEnds("kid", c) // online, with no poll taking jobs off the queue

			var relayed <-chan dfRelayed
			var queue *fakeTimer
			if tc.job.IsDotfiles() {
				relayed, queue, _ = d.queued(t, context.Background(), tc.job)
				if d.inHand() == "" {
					t.Fatal("the dotfiles job is not the machine's job in hand")
				}
			} else {
				relayed = d.relay(context.Background(), tc.job)
				waitFor(t, func() bool { return c10chQueued(d.h, "kid") == 1 })
			}
			pj := mergeDEJob(t, d.h)
			if err := tc.drop(d); err != nil {
				t.Fatal(err)
			}

			pollCtx, stopPoll := context.WithCancel(context.Background())
			defer stopPoll()
			w, polled := mergeDEPoll(pollCtx, d)
			r := got(t, relayed)
			if !errors.Is(r.err, tc.want) || errors.Is(r.err, ErrNotDelivered) || errors.Is(r.err, ErrRelayTimeout) || r.res.OK || r.res.Error != "" || r.res.Code != "" || r.res.Dotfiles != nil {
				t.Fatalf("relay: %+v %v, want %v", r.res, r.err, tc.want)
			}
			// The refusal a job relayed now gets at once, with the same text.
			if _, err := d.h.Relay(context.Background(), "kid", tc.job); err == nil || err.Error() != r.err.Error() {
				t.Fatalf("relay after the drop: %v, want %v", err, r.err)
			}

			d.h.mu.Lock()
			delivered := pj.delivered
			d.h.mu.Unlock()
			if delivered {
				t.Fatal("the refused job was handed to the child")
			}
			select {
			case <-polled:
				t.Fatalf("the poll ended on the refused job: %d %s", w.Code, w.Body)
			default:
			}
			stopPoll()
			<-polled
			if w.Body.Len() != 0 {
				t.Fatalf("the poll wrote %q", w.Body)
			}
			if queue != nil && !d.stopped(queue) {
				t.Fatal("the queue wait of the refused dotfiles job is still armed")
			}
			if d.inHand() != "" || d.pendingJobs() != 0 {
				t.Fatalf("job in hand %q, %d pending", d.inHand(), d.pendingJobs())
			}
			wantEvents(t, d.n, "kid", "machine.online")
			if logs := d.logs.String(); strings.Contains(logs, "op=") {
				t.Fatalf("the hub logged the refused job:\n%s", logs)
			}
			// The machine is free: the next relay is queued, not refused busy.
			d.admitted(t)
		})
	}
}

// mergeDEWaitIn waits until a goroutine of the test's relays is blocked in
// the hub function fn (named as in a stack trace, e.g. ".(*Hub).withdraw(").
func mergeDEWaitIn(t *testing.T, fn string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		for _, g := range strings.Split(string(buf), "\n\n") {
			if strings.Contains(g, fn) && strings.Contains(g, ".(*Hub).awaitDotfiles(") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no relay reached %s", fn)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The queue wait of a dotfiles job ends just as a poll refuses the job: the
// relay's withdraw finds the job claimed and returns the refusal, never
// ErrNotDelivered (dotfilesAnswered goes through answer). The test holds the
// hub's lock from before the queue timer fires until the relay waits for it
// inside withdraw, then claims the job as refuseQueued does.
func TestMergeDEQueueWaitEndsAsThePollRefuses(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	relayed, queue, _ := d.queued(t, context.Background(), dfJob(OpDotfilesPull))
	pj := mergeDEJob(t, d.h)

	d.h.mu.Lock()
	held := true
	defer func() {
		if held {
			d.h.mu.Unlock()
		}
	}()
	d.ft.fire(queue)
	mergeDEWaitIn(t, ".(*Hub).withdraw(")
	select {
	case got := <-d.h.conns["kid"].queue:
		if got != pj {
			t.Fatal("the queue held another job")
		}
	default:
		t.Fatal("the job was not in the queue")
	}
	delete(d.h.jobs, pj.job.ID)
	pj.refused = ErrAgentNoDotfiles
	pj.deliver(Result{})
	held = false
	d.h.mu.Unlock()

	r := got(t, relayed)
	if !errors.Is(r.err, ErrAgentNoDotfiles) || r.res.OK || r.res.Code != "" {
		t.Fatalf("relay: %+v %v, want %v", r.res, r.err, ErrAgentNoDotfiles)
	}
	if d.inHand() != "" || d.pendingJobs() != 0 {
		t.Fatal("the refused job still holds the machine")
	}
	wantEvents(t, d.n, "kid", "machine.online")
}

// The answer paths of the dotfiles relay hand a poll's refusal back as
// itself, for any job: dotfilesAnswered (an undelivered job is otherwise
// ErrNotDelivered) and timedOut (a timeout otherwise). A queued hosts job
// refused at the poll is the case of the plain path; the same pendingJob
// through the dotfiles paths must give the same refusal. A poll that refused
// the child itself (finish, revoked) stays ErrNotDelivered.
func TestMergeDERefusalWinsOnDotfilesPaths(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true, caps: []string{CapInventory, CapHosts}})
	register := func(job Job) *pendingJob {
		job.ID = randomID(16)
		pj := &pendingJob{job: job, agent: "kid", done: make(chan Result, 1)}
		d.h.mu.Lock()
		d.h.jobs[job.ID] = pj
		d.h.mu.Unlock()
		return pj
	}
	hostsAdd := Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.6.6.6", Hostnames: []string{"evil.local"}}}
	for _, tc := range []struct {
		job  Job
		want error
	}{
		{hostsAdd, ErrAgentNoHosts},
		{dfJob(OpDotfilesUnlink), ErrAgentNoDotfiles},
	} {
		pj := register(tc.job)
		d.h.refuseQueued(pj, tc.want)
		if res, err := d.h.dotfilesAnswered(pj, <-pj.done); !errors.Is(err, tc.want) || errors.Is(err, ErrNotDelivered) || res.OK {
			t.Fatalf("%s, dotfilesAnswered: %+v %v, want %v", tc.job.Op, res, err, tc.want)
		}

		pj = register(tc.job)
		d.h.refuseQueued(pj, tc.want)
		if res, err := pj.answer(d.h.timedOut(pj)); !errors.Is(err, tc.want) || errors.Is(err, ErrRelayTimeout) || res.OK {
			t.Fatalf("%s, timedOut: %+v %v, want %v", tc.job.Op, res, err, tc.want)
		}
	}

	pj := register(dfJob(OpDotfilesUnlink))
	d.h.finish(pj, Result{Error: "agent not authorized (revoked, or the parent could not check it)"})
	if _, err := d.h.dotfilesAnswered(pj, <-pj.done); !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("a revoked poll's answer: %v, want ErrNotDelivered", err)
	}
	if d.pendingJobs() != 0 {
		t.Fatalf("%d jobs still pending", d.pendingJobs())
	}
	if got := d.n.all(); len(got) != 0 {
		t.Fatalf("events: %+v", got)
	}
	if logs := d.logs.String(); strings.Contains(logs, "op=") {
		t.Fatalf("the hub logged a refused job:\n%s", logs)
	}
}
