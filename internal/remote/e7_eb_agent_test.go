package remote

// Gate E7, package eb: the running agent. A job's answer reaches the parent
// also when `agent run` stops during the job (finding 9): a link the stop cut
// short says which entries it applied.

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestStoppedAnswerReachesTheParent(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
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
