package remote

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// TestInventoryHashComputedByHub (D17): the hub stores the hash it computed
// over the uploaded content, never the child's, and decides from it whether
// the inventory changed. A child cannot hide a change behind the stored
// hash, and a new upload of the same content is no change.
func TestInventoryHashComputedByHub(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.inventoryEventEvery = 300 * time.Millisecond
	})
	c := joinChild(t, e.inviteCaps(t, "inv", RoleReadOnly, CapInventory), "")
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(inv InventoryResult) {
		t.Helper()
		status, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/inventory", c.binding.Credential, inv, nil)
		if err != nil || status != http.StatusNoContent {
			t.Fatalf("upload: %d %v", status, err)
		}
	}
	stored := func() InventoryResult {
		t.Helper()
		all, err := e.st.LoadInventory()
		if err != nil {
			t.Fatal(err)
		}
		return all["inv"]
	}

	inv := InventoryResult{
		System:      InventorySystem{OS: "linux", Hostname: "inv-host"},
		Profiles:    []InventoryProfile{{Name: "dev", VarNames: []string{"API_URL"}}},
		Hash:        "chosen-by-the-child",
		CollectedAt: time.Now().UTC().Truncate(time.Second),
	}
	upload(inv)
	got := stored()
	if got.Hash != computeInventoryHash(inv) {
		t.Fatalf("stored hash %q, want the hub's %q", got.Hash, computeInventoryHash(inv))
	}
	n.waitCount(t, "machine.inventory_changed", "inv", 1)

	// The same content with another hash and time: stored, but no change.
	same := inv
	same.Hash = "another-child-hash"
	same.CollectedAt = inv.CollectedAt.Add(time.Minute)
	upload(same)
	if got := stored(); got.Hash != computeInventoryHash(inv) || !got.CollectedAt.Equal(same.CollectedAt) {
		t.Fatalf("second upload stored %+v", got)
	}

	// New content sent with the stored hash: still a change.
	changed := inv
	changed.Profiles = append(changed.Profiles, InventoryProfile{Name: "prod"})
	changed.Hash = computeInventoryHash(inv)
	upload(changed)
	if got := stored(); got.Hash != computeInventoryHash(changed) {
		t.Fatalf("stored hash %q after a change", got.Hash)
	}
	n.waitCount(t, "machine.inventory_changed", "inv", 2)
	time.Sleep(500 * time.Millisecond) // past the window: no event for the unchanged upload
	if got := n.count("machine.inventory_changed", "inv"); got != 2 {
		t.Fatalf("%d inventory_changed events for two changes", got)
	}
	assertNamesOnly(t, n)
}

// TestInventoryEventThrottle (D17): machine.inventory_changed at most once per
// 60 s per machine; changes inside the window schedule one trailing event at
// its end; forgetting the machine or stopping the hub drops it.
func TestInventoryEventThrottle(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	count := func(machine string) int { return n.count("machine.inventory_changed", machine) }

	h.inventoryChanged("m") // first change: at once
	if count("m") != 1 {
		t.Fatalf("first change: %d events", count("m"))
	}
	wantPending(t, ft, 0)

	clock.add(10 * time.Second)
	h.inventoryChanged("m")
	trailing := wantPending(t, ft, 1)[0]
	if trailing.d != 50*time.Second {
		t.Fatalf("trailing event scheduled in %v, want at the window's end (50s)", trailing.d)
	}
	clock.add(20 * time.Second)
	h.inventoryChanged("m") // covered by the trailing event
	wantPending(t, ft, 1)
	if count("m") != 1 {
		t.Fatalf("changes inside the window: %d events", count("m"))
	}

	clock.add(30 * time.Second)
	ft.fire(trailing)
	ft.fire(trailing) // a late duplicate fire changes nothing
	if count("m") != 2 {
		t.Fatalf("after the window: %d events, want 2", count("m"))
	}

	// Another machine has its own window.
	h.inventoryChanged("other")
	if count("other") != 1 {
		t.Fatalf("other machine: %d events", count("other"))
	}

	// A change a full window after the trailing event: at once again.
	clock.add(61 * time.Second)
	h.inventoryChanged("m")
	if count("m") != 3 {
		t.Fatalf("change after a quiet window: %d events", count("m"))
	}
	wantPending(t, ft, 0)

	// A machine enrolled again under the name loses the scheduled event.
	clock.add(time.Second)
	h.inventoryChanged("m")
	stale := wantPending(t, ft, 1)[0]
	h.forgetMachine("m")
	wantPending(t, ft, 0)
	ft.fire(stale)
	if count("m") != 3 {
		t.Fatalf("forgotten machine got %d events", count("m"))
	}

	// A stopped hub drops the scheduled event and schedules none.
	h.inventoryChanged("late") // at once
	h.inventoryChanged("late") // scheduled
	last := wantPending(t, ft, 1)[0]
	h.stopTimers()
	wantPending(t, ft, 0)
	ft.fire(last)
	h.inventoryChanged("fresh")
	if count("late") != 1 || count("fresh") != 0 {
		t.Fatalf("stopped hub emitted: late %d, fresh %d", count("late"), count("fresh"))
	}
	wantPending(t, ft, 0)
}

// TestInventoryUploadAfterRevokeRefused: an upload authenticated just before
// a revoke never stores an inventory for the revoked machine.
func TestInventoryUploadAfterRevokeRefused(t *testing.T) {
	e := startHub(t, nil)
	joinChild(t, e.inviteCaps(t, "gone", RoleReadOnly, CapInventory), "")
	a, err := e.st.Agent("gone")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Revoke("gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.saveUploadedInventory(a, InventoryResult{Profiles: []InventoryProfile{{Name: "dev"}}}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("upload after revoke: %v", err)
	}
	all, err := e.st.readInventory()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := all["gone"]; ok {
		t.Fatal("a revoked machine's inventory was stored")
	}
}
