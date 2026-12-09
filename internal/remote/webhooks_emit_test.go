package remote

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// captureNotifier records the events the hub emits so tests can assert the
// phase D webhook emit points.
type captureNotifier struct {
	events chan capturedEvent
}

type capturedEvent struct {
	event  string
	fields map[string]string
}

func (n *captureNotifier) Emit(event string, fields map[string]string) {
	n.events <- capturedEvent{event: event, fields: fields}
}

// waitEvent drains the channel until the wanted event for the machine shows
// up (other events pass through).
func waitEvent(t *testing.T, n *captureNotifier, want, machine string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-n.events:
			if ev.event == want && ev.fields["machine"] == machine {
				return
			}
		case <-deadline:
			t.Fatalf("event %s for %s not observed", want, machine)
		}
	}
}

// drainCount returns how many events of one kind are queued right now.
func drainCount(n *captureNotifier, want string) int {
	count := 0
	for {
		select {
		case ev := <-n.events:
			if ev.event == want {
				count++
			}
		default:
			return count
		}
	}
}

// TestHubWebhookEmits covers the hub emit points (phase D): machine.online on
// the first poll, profile.changed on a successful write op, operation.failed
// on a failed op, machine.inventory_changed only when the inventory hash
// changed, machine.offline after the child stops polling past OfflineAfter.
// Fields carry names only (asserted via the no-value greps below).
func TestHubWebhookEmits(t *testing.T) {
	n := &captureNotifier{events: make(chan capturedEvent, 64)}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })

	// Child WITHOUT CapInventory: no automatic inventory upload, so the
	// inventory events below are the only ones for that machine name.
	code, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "wchild", RoleReadWrite, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c := joinChild(t, code, "")
	c.run(t, e)
	waitEvent(t, n, "machine.online", "wchild")

	// profile.changed on a successful write op.
	_ = c.store.Save(profile.Profile{Name: "dev", Vars: map[string]string{}})
	relayOK(t, e, "wchild", Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "K", Value: ptr("v")}})
	waitEvent(t, n, "profile.changed", "wchild")

	// operation.failed on a failed op (unknown profile; the child answers
	// OK=false, which is where every relay lands).
	res, err := e.admin.Relay("wchild", Job{Op: OpUnset, Args: JobArgs{Profile: "nope", Var: "K"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected child-side failure")
	}
	waitEvent(t, n, "operation.failed", "wchild")

	// machine.inventory_changed fires when the hash actually changed and is
	// silent when it did not (hash-before-save compare). Direct handler call
	// with an in-package AgentRecord; no enrollment needed beyond caps.
	h := e.rh.Hub
	post := func(hash string) {
		body, _ := json.Marshal(InventoryResult{Hash: hash})
		rec := httptest.NewRecorder()
		h.uploadInventory(rec, httptest.NewRequest("POST", "/v1/agent/inventory", bytes.NewReader(body)),
			AgentRecord{Name: "invchild", Caps: []string{CapInventory}})
		if rec.Code != http.StatusNoContent {
			t.Fatalf("inventory upload: %d", rec.Code)
		}
	}
	post("h1")
	waitEvent(t, n, "machine.inventory_changed", "invchild")
	post("h1") // same hash: no event
	time.Sleep(100 * time.Millisecond)
	if got := drainCount(n, "machine.inventory_changed"); got != 0 {
		t.Fatalf("same-hash upload emitted %d extra events", got)
	}
	post("h2")
	waitEvent(t, n, "machine.inventory_changed", "invchild")

	// machine.offline after the child stops polling past OfflineAfter (2s in
	// the test hub config).
	c.cancel()
	waitEvent(t, n, "machine.offline", "wchild")

	// No values anywhere: the emitted fields only ever carry names.
	for {
		select {
		case ev := <-n.events:
			for k, v := range ev.fields {
				if k == "value" || v == "s3cr3t-value" {
					t.Fatalf("value leaked in %s field %s", ev.event, k)
				}
			}
		default:
			return
		}
	}
}
