package remote

import (
	"context"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

// fakeTimers stands in for time.AfterFunc: a timer fires only when the test
// says so, so the presence and inventory state machines run step by step.
type fakeTimers struct {
	mu     sync.Mutex
	timers []*fakeTimer
}

type fakeTimer struct {
	owner   *fakeTimers
	d       time.Duration
	f       func()
	stopped bool
	fired   bool
}

func (ft *fakeTimers) afterFunc(d time.Duration, f func()) hubTimer {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	t := &fakeTimer{owner: ft, d: d, f: f}
	ft.timers = append(ft.timers, t)
	return t
}

func (t *fakeTimer) Stop() bool {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

// pending returns the timers neither stopped nor fired.
func (ft *fakeTimers) pending() []*fakeTimer {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	var out []*fakeTimer
	for _, t := range ft.timers {
		if !t.stopped && !t.fired {
			out = append(out, t)
		}
	}
	return out
}

// fire runs t's function, even when t was stopped or already fired: that is
// the race of a real timer whose function started just before Stop, which
// the hub must shrug off.
func (ft *fakeTimers) fire(t *fakeTimer) {
	ft.mu.Lock()
	t.fired = true
	f := t.f
	ft.mu.Unlock()
	f()
}

// fakeClock is a settable clock for HubConfig.now.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// newTestHub returns a hub, not listening, whose timers are ft and whose
// clock is clock (time.Now when nil).
func newTestHub(t *testing.T, n *captureNotifier, ft *fakeTimers, clock *fakeClock) *Hub {
	t.Helper()
	cfg := HubConfig{
		State:        NewHubState(filepath.Join(t.TempDir(), "parent")),
		Label:        "parent-test",
		Notifier:     n,
		OfflineAfter: 10 * time.Second,
		afterFunc:    ft.afterFunc,
	}
	if clock != nil {
		cfg.now = clock.Now
	}
	h, err := NewHub(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// eventNames lists the names of the events recorded for machine, in order.
func eventNames(n *captureNotifier, machine string) []string {
	var out []string
	for _, ev := range n.all() {
		if ev.fields["machine"] == machine {
			out = append(out, ev.event)
		}
	}
	return out
}

func wantEvents(t *testing.T, n *captureNotifier, machine string, want ...string) {
	t.Helper()
	if got := eventNames(n, machine); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
		t.Fatalf("events of %s: %v, want %v", machine, got, want)
	}
}

func wantPending(t *testing.T, ft *fakeTimers, want int) []*fakeTimer {
	t.Helper()
	p := ft.pending()
	if len(p) != want {
		t.Fatalf("%d pending timers, want %d", len(p), want)
	}
	return p
}

// TestPresenceStateMachine walks one machine through every transition of
// D16 with hand-fired timers: one machine.online per return, one
// machine.offline per disconnect, never one for a re-poll inside the grace
// window (even when the cancelled check's timer had already fired), and at
// most one pending offline check.
func TestPresenceStateMachine(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	h := newTestHub(t, n, ft, nil)

	// Unknown until the first poll: nothing emitted, nothing armed.
	wantEvents(t, n, "m")
	c := h.pollBegins("m")
	wantEvents(t, n, "m", "machine.online")
	wantPending(t, ft, 0) // no offline check while a poll is open
	h.pollEnds("m", c)
	first := wantPending(t, ft, 1)[0]
	if first.d != 10*time.Second {
		t.Fatalf("offline check armed for %v, want the grace window", first.d)
	}

	// A re-poll inside the window cancels the check. Its timer firing late
	// (the function had started before Stop) changes nothing.
	c = h.pollBegins("m")
	wantPending(t, ft, 0)
	ft.fire(first)
	h.pollEnds("m", c)
	wantEvents(t, n, "m", "machine.online")
	second := wantPending(t, ft, 1)[0]

	// The window passes with no poll: exactly one offline.
	ft.fire(second)
	ft.fire(second)
	wantEvents(t, n, "m", "machine.online", "machine.offline")
	wantPending(t, ft, 0)

	// Back: exactly one online, also with overlapping polls. The first poll
	// to end arms nothing while another one is open.
	c1 := h.pollBegins("m")
	c2 := h.pollBegins("m")
	wantEvents(t, n, "m", "machine.online", "machine.offline", "machine.online")
	h.pollEnds("m", c1)
	wantPending(t, ft, 0)
	h.pollEnds("m", c2)
	last := wantPending(t, ft, 1)[0]

	// A stopped hub has no pending check, arms none and emits nothing more.
	h.stopTimers()
	wantPending(t, ft, 0)
	ft.fire(last)
	c = h.pollBegins("m")
	h.pollEnds("m", c)
	wantPending(t, ft, 0)
	wantEvents(t, n, "m", "machine.online", "machine.offline", "machine.online")
}

// TestPresenceMachinesIndependent: one machine's polls never cancel or arm
// another's check, and each has at most one.
func TestPresenceMachinesIndependent(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	h := newTestHub(t, n, ft, nil)
	a := h.pollBegins("a")
	b := h.pollBegins("b")
	h.pollEnds("a", a)
	checkA := wantPending(t, ft, 1)[0]
	b2 := h.pollBegins("b")
	h.pollEnds("b", b)
	h.pollEnds("b", b2)
	wantPending(t, ft, 2)
	ft.fire(checkA)
	wantEvents(t, n, "a", "machine.online", "machine.offline")
	wantEvents(t, n, "b", "machine.online")
}

// TestPresenceForgetMachine: a machine enrolled under the name of a revoked
// one starts unknown. The old session ends with one offline, the poll the
// old machine still had open arms nothing when it ends, and the old check's
// timer is inert.
func TestPresenceForgetMachine(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	h := newTestHub(t, n, ft, nil)

	c := h.pollBegins("m")
	h.pollEnds("m", c)
	stale := wantPending(t, ft, 1)[0]
	old := h.pollBegins("m") // the revoked machine still polls
	h.forgetMachine("m")
	wantEvents(t, n, "m", "machine.online", "machine.offline")
	h.pollEnds("m", old)
	ft.fire(stale)
	wantPending(t, ft, 0)
	wantEvents(t, n, "m", "machine.online", "machine.offline")

	fresh := h.pollBegins("m")
	wantEvents(t, n, "m", "machine.online", "machine.offline", "machine.online")
	h.pollEnds("m", fresh)
	wantPending(t, ft, 1)

	// Forgetting a machine that is not online emits nothing.
	h.forgetMachine("never-seen")
	wantEvents(t, n, "never-seen")
}

// TestPresenceGappyChild runs the real hub with real timers against a child
// that polls with pauses shorter than the grace window: no offline while it
// polls, exactly one after it stops, exactly one online when it returns, and
// nothing for a return inside the window. The old hub checked "no open poll"
// one window after each poll ended; with a 0.6 s cycle those checks land in
// pauses and it emitted a false machine.offline for most polls.
func TestPresenceGappyChild(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.PollTimeout = 150 * time.Millisecond
		cfg.OfflineAfter = time.Second
	})
	c := joinChild(t, e.invite(t, "gappy", RoleReadOnly), "")
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		status, err := doJSON(context.Background(), cl, http.MethodGet, "https://"+e.rh.PublicAddr+"/v1/agent/poll", c.binding.Credential, nil, nil)
		if err != nil || status != http.StatusNoContent {
			t.Fatalf("poll: %d %v", status, err)
		}
	}

	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		poll()
		time.Sleep(450 * time.Millisecond)
	}
	wantEvents(t, n, "gappy", "machine.online")

	// Stopped: one offline once the window has passed, and only one.
	n.waitCount(t, "machine.offline", "gappy", 1)
	time.Sleep(1500 * time.Millisecond)
	wantEvents(t, n, "gappy", "machine.online", "machine.offline")

	// Back: one online. Away for less than the window, then back: nothing.
	poll()
	time.Sleep(300 * time.Millisecond)
	poll()
	wantEvents(t, n, "gappy", "machine.online", "machine.offline", "machine.online")
}
