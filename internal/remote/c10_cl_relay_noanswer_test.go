package remote

import (
	"errors"
	"testing"
	"time"
)

// TestC10clTimedOutTellsAHandedOverChange (C10 #7): a change the child was
// handed and did not answer in time may have been applied, so the relay's
// timeout says so (ErrRelayNoAnswer, which is still an ErrRelayTimeout). A
// job no poll took, a dry run and a read changed nothing on the child and
// keep the plain ErrRelayTimeout. A stopped hub reports no event, but the
// caller still learns that the change may have landed.
func TestC10clTimedOutTellsAHandedOverChange(t *testing.T) {
	n := &captureNotifier{}
	h := newTestHub(t, n, &fakeTimers{}, nil)
	pending := func(job Job, delivered bool) *pendingJob {
		job.ID = randomID(16)
		pj := &pendingJob{job: job, agent: "kid", done: make(chan Result, 1), delivered: delivered}
		h.mu.Lock()
		h.jobs[pj.job.ID] = pj
		h.mu.Unlock()
		return pj
	}
	set := Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr("v")}}
	group := Job{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false)}}
	groupDry := Job{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false), DryRun: true}}
	for _, c := range []struct {
		name      string
		job       Job
		delivered bool
		noAnswer  bool
	}{
		{"handed-over set", set, true, true},
		{"handed-over delete", Job{Op: OpDelete, Args: JobArgs{Profile: "dev"}}, true, true},
		{"handed-over hosts group", group, true, true},
		{"queued set", set, false, false},
		{"queued hosts group", group, false, false},
		{"handed-over dry run", groupDry, true, false},
		{"handed-over read", Job{Op: OpList}, true, false},
	} {
		pj := pending(c.job, c.delivered)
		_, err := pj.answer(h.timedOut(pj))
		if !errors.Is(err, ErrRelayTimeout) {
			t.Fatalf("%s: %v, want an ErrRelayTimeout", c.name, err)
		}
		if got := errors.Is(err, ErrRelayNoAnswer); got != c.noAnswer {
			t.Fatalf("%s: ErrRelayNoAnswer %v, want %v (%v)", c.name, got, c.noAnswer, err)
		}
	}
	if want := "agent did not answer in time; the child was handed the job, so the change may have been applied"; ErrRelayNoAnswer.Error() != want {
		t.Fatalf("ErrRelayNoAnswer text %q, want %q", ErrRelayNoAnswer, want)
	}

	// A stopped hub fires nothing, and the caller is still told.
	before := len(n.of("operation.failed", "kid"))
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	pj := pending(set, true)
	if _, err := pj.answer(h.timedOut(pj)); !errors.Is(err, ErrRelayNoAnswer) {
		t.Fatalf("stopped hub: %v, want ErrRelayNoAnswer", err)
	}
	if got := len(n.of("operation.failed", "kid")); got != before {
		t.Fatalf("a stopped hub fired %d operation.failed events", got-before)
	}
}

// TestC10clRelayOfAHandedOverWriteSaysItMayHaveLanded (C10 #7), end to end:
// a child that takes a write and never answers makes the relay return
// ErrRelayNoAnswer; a read it never answers returns the plain timeout.
func TestC10clRelayOfAHandedOverWriteSaysItMayHaveLanded(t *testing.T) {
	e := startHub(t, func(cfg *HubConfig) {
		cfg.RelayTimeout = 500 * time.Millisecond
		cfg.OfflineAfter = 5 * time.Second
	})
	c := joinChild(t, e.invite(t, "mute", RoleReadWrite), "")
	taken, _ := muteChild(t, e, c)

	_, err := e.admin.Relay("mute", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr("v")}})
	if err == nil || err.Error() != ErrRelayNoAnswer.Error() {
		t.Fatalf("relay of a handed-over write: %v, want %q", err, ErrRelayNoAnswer)
	}
	<-taken
	_, err = e.admin.Relay("mute", Job{Op: OpList})
	if err == nil || err.Error() != ErrRelayTimeout.Error() {
		t.Fatalf("relay of a handed-over read: %v, want %q", err, ErrRelayTimeout)
	}
	<-taken
}
