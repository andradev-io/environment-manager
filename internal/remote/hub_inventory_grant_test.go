package remote

import (
	"testing"
	"time"
)

// TestTrailingInventoryEventSkipsRemovedGrant: a trailing
// machine.inventory_changed is never emitted for a machine whose inventory
// grant was removed before it fired (the panel's grant removal, which the
// hub learns from the state files and which also drops the stored
// inventory), and the hub stops throttling that machine. A machine that
// loses another grant, and one that keeps every grant, still get theirs.
func TestTrailingInventoryEventSkipsRemovedGrant(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	for _, name := range []string{"ungranted", "no-hosts", "kept"} {
		enrollAgent(t, h.state, name, RoleReadOnly, CapInventory, CapHosts)
	}
	count := func(machine string) int { return n.count("machine.inventory_changed", machine) }
	changeTwice := func(machine string) *fakeTimer {
		t.Helper()
		h.inventoryChanged(machine) // at once
		clock.add(time.Second)
		h.inventoryChanged(machine) // trailing
		return wantPending(t, ft, 1)[0]
	}

	trailing := changeTwice("ungranted")
	if err := h.state.RemoveAgentCap("ungranted", CapInventory); err != nil {
		t.Fatal(err)
	}
	clock.add(inventoryEventEvery)
	ft.fire(trailing)
	if got := count("ungranted"); got != 1 {
		t.Fatalf("machine without the inventory grant: %d events, want only the one before the removal", got)
	}
	h.mu.Lock()
	_, throttled := h.invEvents["ungranted"]
	h.mu.Unlock()
	if throttled {
		t.Fatal("the hub kept throttling a machine whose inventory grant was removed")
	}

	trailing = changeTwice("no-hosts")
	if err := h.state.RemoveAgentCap("no-hosts", CapHosts); err != nil {
		t.Fatal(err)
	}
	clock.add(inventoryEventEvery)
	ft.fire(trailing)
	if got := count("no-hosts"); got != 2 {
		t.Fatalf("machine that lost the hosts grant only: %d events, want 2", got)
	}

	trailing = changeTwice("kept")
	clock.add(inventoryEventEvery)
	ft.fire(trailing)
	if got := count("kept"); got != 2 {
		t.Fatalf("machine that kept its grants: %d events, want 2", got)
	}
	wantPending(t, ft, 0)
	assertNamesOnly(t, n)
}
