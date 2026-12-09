package remote

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// captureNotifier records every event the hub emits, in order. It never
// blocks (the hub emits presence events under its lock) and never consumes:
// assertions look at the whole record.
type captureNotifier struct {
	mu     sync.Mutex
	events []capturedEvent
}

type capturedEvent struct {
	event  string
	fields map[string]string
}

func (n *captureNotifier) Emit(event string, fields map[string]string) {
	cp := make(map[string]string, len(fields))
	for k, v := range fields {
		cp[k] = v
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, capturedEvent{event: event, fields: cp})
}

// all returns a copy of every event recorded so far.
func (n *captureNotifier) all() []capturedEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]capturedEvent(nil), n.events...)
}

// of returns the recorded events of one kind for one machine.
func (n *captureNotifier) of(event, machine string) []capturedEvent {
	var out []capturedEvent
	for _, ev := range n.all() {
		if ev.event == event && ev.fields["machine"] == machine {
			out = append(out, ev)
		}
	}
	return out
}

func (n *captureNotifier) count(event, machine string) int { return len(n.of(event, machine)) }

// waitCount waits until at least want events of one kind were recorded for
// the machine and returns them.
func (n *captureNotifier) waitCount(t *testing.T, event, machine string, want int) []capturedEvent {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := n.of(event, machine); len(got) >= want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d %s event(s) for %s not observed (got %d)", want, event, machine, n.count(event, machine))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// payloadKeys are the only keys a webhook payload may carry besides event
// and ts (D15); the hub never needs user or ip.
var payloadKeys = map[string]bool{"machine": true, "profile": true, "variable": true, "op": true, "error": true}

// assertNamesOnly fails when any recorded event has a key outside the
// payload keys or a field holding one of the forbidden strings.
func assertNamesOnly(t *testing.T, n *captureNotifier, forbidden ...string) {
	t.Helper()
	for _, ev := range n.all() {
		for k, v := range ev.fields {
			if !payloadKeys[k] {
				t.Fatalf("%s carries key %q", ev.event, k)
			}
			for _, bad := range forbidden {
				if strings.Contains(v, bad) {
					t.Fatalf("%s field %s holds %q", ev.event, k, bad)
				}
			}
		}
	}
}

// sentinelValue is a value the tests set on children; it must never appear
// in an event.
const sentinelValue = "s3cr3t-SENTINEL-value"

// TestHubWebhookEmits covers the hub emit points of relayed profile jobs
// (phase D): machine.online once on the first poll, profile.changed for each
// applied write (with the variable name for set and unset), nothing for a
// successful read, operation.failed with op, profile and error for a failed
// job, and one machine.offline after the child stops. No event carries a
// value or a key outside the payload keys.
func TestHubWebhookEmits(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n; cfg.OfflineAfter = time.Second })
	c := joinChild(t, e.invite(t, "wchild", RoleReadWrite), "")
	c.run(t, e)
	n.waitCount(t, "machine.online", "wchild", 1)

	if err := c.store.Save(profile.Profile{Name: "dev", Vars: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	relayOK(t, e, "wchild", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "API_URL", Value: ptr(sentinelValue)}})
	relayOK(t, e, "wchild", Job{Op: OpUnset, Args: JobArgs{Profile: "dev", Var: "API_URL"}})
	relayOK(t, e, "wchild", Job{Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{"TOKEN": sentinelValue}}})
	relayOK(t, e, "wchild", Job{Op: OpGet, Args: JobArgs{Profile: "dev"}})
	relayOK(t, e, "wchild", Job{Op: OpList})
	relayOK(t, e, "wchild", Job{Op: OpDelete, Args: JobArgs{Profile: "dev"}})

	// The hub fires a job's events before the relay gets the answer: every
	// event is recorded by now.
	changed := n.of("profile.changed", "wchild")
	want := []map[string]string{
		{"machine": "wchild", "profile": "dev", "variable": "API_URL"}, // set
		{"machine": "wchild", "profile": "dev", "variable": "API_URL"}, // unset
		{"machine": "wchild", "profile": "dev"},                        // put
		{"machine": "wchild", "profile": "dev"},                        // delete
	}
	if len(changed) != len(want) {
		t.Fatalf("profile.changed events: %+v", changed)
	}
	for i, ev := range changed {
		if !sameFields(ev.fields, want[i]) {
			t.Fatalf("profile.changed %d: %v, want %v", i, ev.fields, want[i])
		}
	}

	// A failed job (unknown profile): operation.failed names op and profile,
	// carries the child's error and no variable.
	res, err := e.admin.Relay("wchild", Job{Op: OpUnset, Args: JobArgs{Profile: "nope", Var: "K"}})
	if err != nil || res.OK {
		t.Fatalf("expected a child-side failure: %+v %v", res, err)
	}
	failed := n.of("operation.failed", "wchild")
	if len(failed) != 1 {
		t.Fatalf("operation.failed events: %+v", failed)
	}
	f := failed[0].fields
	if f["op"] != OpUnset || f["profile"] != "nope" || f["error"] != res.Error || f["error"] == "" {
		t.Fatalf("operation.failed fields %v (relay error %q)", f, res.Error)
	}
	if _, ok := f["variable"]; ok {
		t.Fatalf("operation.failed carries a variable: %v", f)
	}

	// One offline after the child stops, and still one a window later.
	c.cancel()
	n.waitCount(t, "machine.offline", "wchild", 1)
	time.Sleep(1500 * time.Millisecond)
	if got := n.count("machine.offline", "wchild"); got != 1 {
		t.Fatalf("%d machine.offline events for one disconnect", got)
	}
	if got := n.count("machine.online", "wchild"); got != 1 {
		t.Fatalf("%d machine.online events", got)
	}
	assertNamesOnly(t, n, sentinelValue)
}

// TestHubHostsWebhookEmits: an applied hosts edit emits hosts.changed; a dry
// run and a hosts listing emit nothing.
func TestHubHostsWebhookEmits(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })
	c := joinChild(t, e.inviteCaps(t, "hkid", RoleReadWrite, CapHosts), "")
	c.runHosts(t, e, tempHosts(t))
	n.waitCount(t, "machine.online", "hkid", 1)

	add := Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.0.0.5", Hostnames: []string{"api.dev.local"}, Group: "dev"}}
	dry := add
	dry.Args.DryRun = true
	relayOK(t, e, "hkid", dry)
	relayOK(t, e, "hkid", Job{Op: OpHostsList})
	if got := n.count("hosts.changed", "hkid"); got != 0 {
		t.Fatalf("dry run or listing emitted %d hosts.changed", got)
	}
	relayOK(t, e, "hkid", add)
	if got := n.of("hosts.changed", "hkid"); len(got) != 1 || !sameFields(got[0].fields, map[string]string{"machine": "hkid"}) {
		t.Fatalf("hosts.changed events %+v", got)
	}
	if got := n.count("profile.changed", "hkid") + n.count("operation.failed", "hkid"); got != 0 {
		t.Fatalf("%d unexpected events", got)
	}
	assertNamesOnly(t, n)
}

func sameFields(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}
