package remote

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// A full job queue (eight jobs no poll took) refuses the next relay as
// ErrAgentBusy alone, never as ErrDotfilesBusy: no dotfiles job is in hand,
// so no caller may be told that a dotfiles change runs there. A dotfiles job
// is refused the same way and does not become the machine's job in hand; the
// loopback admin relay answers 409 with the plain busy text.
func TestFullQueueIsNotADotfilesRefusal(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect() // online, but no poll takes a job
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var queued []<-chan dfRelayed
	for range cap(d.conn(t).queue) {
		queued = append(queued, d.relay(ctx, Job{Op: OpList}))
	}
	waitFor(t, func() bool { return len(d.conn(t).queue) == cap(d.conn(t).queue) })
	for _, job := range []Job{{Op: OpList}, dfJob(OpDotfilesStatus)} {
		rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := d.h.Relay(rctx, "kid", job)
		rcancel()
		if !errors.Is(err, ErrAgentBusy) || errors.Is(err, ErrDotfilesBusy) || err.Error() != ErrAgentBusy.Error() {
			t.Fatalf("%s on a full queue: %v, want ErrAgentBusy alone", job.Op, err)
		}
	}
	if d.inHand() != "" {
		t.Fatal("a refused dotfiles job became the machine's job in hand")
	}
	if code, msg := d.adminRelay(t, Job{Op: OpList}); code != http.StatusConflict || msg != ErrAgentBusy.Error() {
		t.Fatalf("admin relay on a full queue: %d %q", code, msg)
	}
	cancel()
	for _, ch := range queued {
		if r := got(t, ch); !errors.Is(r.err, context.Canceled) {
			t.Fatalf("a queued list ended with %v, want its caller's cancel", r.err)
		}
	}
}

// ErrDotfilesBusy is an ErrAgentBusy with a text of its own.
func TestDotfilesBusyIsAgentBusy(t *testing.T) {
	if !errors.Is(ErrDotfilesBusy, ErrAgentBusy) || errors.Is(ErrAgentBusy, ErrDotfilesBusy) {
		t.Fatal("ErrDotfilesBusy must match ErrAgentBusy, not the other way round")
	}
	if ErrDotfilesBusy.Error() == ErrAgentBusy.Error() {
		t.Fatal("the two refusals share a text")
	}
}
