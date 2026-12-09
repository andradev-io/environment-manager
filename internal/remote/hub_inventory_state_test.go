package remote

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTrailingInventoryEventWhenStateUnreadable: a pending trailing
// machine.inventory_changed still goes out when the hub cannot read its state
// files at the moment it fires (agents.json holds invalid JSON). The change
// was made while the machine was enrolled with the inventory grant, and a
// state the hub cannot read says nothing about a revoke or a grant removal.
// The hub keeps throttling the machine, and once the file reads again a
// revoke still drops the next trailing event.
func TestTrailingInventoryEventWhenStateUnreadable(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	const name = "unreadable"
	enrollNames(t, h.state, name)
	count := func() int { return n.count("machine.inventory_changed", name) }

	h.inventoryChanged(name) // at once
	clock.add(time.Second)
	h.inventoryChanged(name) // trailing
	trailing := wantPending(t, ft, 1)[0]

	// Invalid JSON reads at once (no retry), so the trailing event's state
	// check fails without waiting.
	path := filepath.Join(h.state.Dir(), agentsFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.state.Agent(name); err == nil || errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("state check with invalid JSON in %s: %v, want a read error that is not ErrAgentNotFound", agentsFile, err)
	}
	clock.add(inventoryEventEvery)
	ft.fire(trailing)
	if got := count(); got != 2 {
		t.Fatalf("state unreadable when the trailing event fired: %d events, want 2 (the trailing event goes out)", got)
	}

	// Still throttled from the trailing event on: a change right after it
	// schedules the next trailing event instead of emitting at once.
	clock.add(time.Second)
	h.inventoryChanged(name)
	if got := count(); got != 2 {
		t.Fatalf("a change right after the trailing event: %d events, want still 2", got)
	}
	trailing = wantPending(t, ft, 1)[0]

	// Readable again and revoked: that trailing event is dropped.
	if err := writeFileAtomic(path, good); err != nil {
		t.Fatal(err)
	}
	if err := h.state.Revoke(name); err != nil {
		t.Fatal(err)
	}
	clock.add(inventoryEventEvery)
	ft.fire(trailing)
	if got := count(); got != 2 {
		t.Fatalf("revoked once the state read again: %d events, want 2", got)
	}
	wantPending(t, ft, 0)
	assertNamesOnly(t, n)
}
