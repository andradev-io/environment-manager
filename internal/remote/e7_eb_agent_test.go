package remote

// Gate E7, package eb: the running agent. A job's answer reaches the parent
// also when `agent run` stops during the job (finding 9): a link the stop cut
// short says which entries it applied. Only a post after the stop has the
// short bound; while the loop runs, a slow parent or uplink gets the HTTP
// client's own time, as for every other call.

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// shortResultPosts sets the bound of an answer's post after a stop to d for
// the test.
func shortResultPosts(t *testing.T, d time.Duration) {
	t.Helper()
	prev := resultPostTimeout
	resultPostTimeout = d
	t.Cleanup(func() { resultPostTimeout = prev })
}

// While the loop runs, a parent that takes longer than resultPostTimeout to
// take an answer still gets it, and the agent does not take the slow post
// for a lost parent.
func TestSlowAnswerPostWhileRunning(t *testing.T) {
	shortResultPosts(t, 100*time.Millisecond)
	h := newFakeHub(t)
	b := h.binding()
	a, _ := reconcileAgent(t, b, bound(t, b))
	h.set(func(h *fakeHub) {
		h.resultDelay = 600 * time.Millisecond
		h.jobs = []string{`{"id":"%ID%","op":"list"}`}
	})
	if err := a.once(context.Background()); err != nil {
		t.Fatalf("a slow post while the loop runs: %v", err)
	}
	h.mu.Lock()
	n := len(h.results)
	h.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d answers reached the parent", n)
	}
}

// Once the loop's context ended, before or during the post, the post has
// resultPostTimeout left from that moment: a stop never waits long for a
// parent that does not take the answer.
func TestAnswerPostBoundAfterStop(t *testing.T) {
	shortResultPosts(t, 200*time.Millisecond)
	h := newFakeHub(t)
	b := h.binding()
	a, _ := reconcileAgent(t, b, bound(t, b))
	h.set(func(h *fakeHub) { h.resultDelay = 5 * time.Second })
	id := randomID(16)

	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := a.postResult(stopped, id, Result{OK: true}); err == nil {
		t.Fatal("a post the parent never took after the stop returned nil")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("a post after the stop took %v", took)
	}

	live, stop := context.WithCancel(context.Background())
	defer stop()
	time.AfterFunc(300*time.Millisecond, stop)
	start = time.Now()
	if err := a.postResult(live, id, Result{OK: true}); err == nil {
		t.Fatal("a post the parent never took returned nil")
	}
	// the bound counts from the stop (300 ms), not from the post's start
	if took := time.Since(start); took < 450*time.Millisecond || took > 2500*time.Millisecond {
		t.Fatalf("a post the loop stopped after 300 ms ended after %v", took)
	}
	if _, n := h.posts(); n != 0 {
		t.Fatalf("the parent took %d answers it was never given in time", n)
	}
}

func TestStoppedAnswerReachesTheParent(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
	w.approveAll(t)
	h := newFakeHub(t)
	a, _ := dotfilesAgent(t, h, w)
	res := ExecuteJobContext(context.Background(), a.target(), Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}})
	if !res.OK {
		t.Fatalf("plan: %+v", res)
	}
	id := res.Dotfiles.PlanID

	// The loop's context ends (a stop signal to `agent run`) while the link
	// places its first entry: the two dry-run passes of two entries each
	// (the executor's check, Link's plan id) ask for the time first.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	svc := *a.dotfiles
	svc.Now = func() time.Time {
		if calls++; calls == 5 {
			cancel()
		}
		return time.Now()
	}
	a.dotfiles = &svc
	h.set(func(h *fakeHub) {
		h.jobs = append(h.jobs, `{"id":"%ID%","op":"dotfiles.link","args":{"planId":"`+id+`","copy":true}}`)
	})
	err := a.once(ctx)
	if ctx.Err() == nil {
		t.Fatal("the loop's context did not end during the link")
	}
	h.mu.Lock()
	results := append([]json.RawMessage(nil), h.results...)
	h.mu.Unlock()
	if len(results) != 1 {
		t.Fatalf("the answer did not reach the parent (once: %v)", err)
	}
	var got Result
	if err := json.Unmarshal(results[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.Code != CodeStopped || got.Dotfiles == nil || len(got.Dotfiles.Entries) != 1 || got.Dotfiles.Entries[0].Op != "copied" {
		t.Fatalf("answer: %s", results[0])
	}
	if err != nil {
		t.Fatalf("once after a posted answer: %v", err)
	}
	rec, err := w.svc.Store.LoadApplied()
	if err != nil || len(rec.Links) != 1 {
		t.Fatalf("record after the stop: %+v %v", rec, err)
	}
}
