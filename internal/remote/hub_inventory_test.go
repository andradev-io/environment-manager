package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

	// The same content with another hash and time: stored, but no change, so
	// no event and no trailing event (a change would schedule one inside the
	// window, and fire one at once after it).
	same := inv
	same.Hash = "another-child-hash"
	same.CollectedAt = inv.CollectedAt.Add(time.Minute)
	upload(same)
	if got := stored(); got.Hash != computeInventoryHash(inv) || !got.CollectedAt.Equal(same.CollectedAt) {
		t.Fatalf("second upload stored %+v", got)
	}
	if got, trailing := n.count("machine.inventory_changed", "inv"), trailingScheduled(e.rh.Hub, "inv"); got != 1 || trailing {
		t.Fatalf("the same content again: %d events, trailing event scheduled %v", got, trailing)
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

// TestUnchangedInventoryFiresNothing (D17): an accepted upload whose content
// equals the stored inventory is no change, whenever it comes: after the
// throttle window it fires no machine.inventory_changed (a change fires one
// at once), and neither there nor inside the window does it schedule a
// trailing event (a change inside the window schedules one). A hub that took
// every upload for a change passed the other tests. The uploads go through
// the hub's handler, each with its own child hash and time, under a fake
// clock and fake timers.
func TestUnchangedInventoryFiresNothing(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	_, cred := enrollAgent(t, h.state, "same", RoleReadOnly, CapInventory)
	content := func(profiles ...string) InventoryResult {
		inv := InventoryResult{System: InventorySystem{OS: "linux", Hostname: "same-host"}}
		for _, p := range profiles {
			inv.Profiles = append(inv.Profiles, InventoryProfile{Name: p, VarNames: []string{"API_URL"}})
		}
		return inv
	}
	uploads := 0
	upload := func(inv InventoryResult) {
		t.Helper()
		uploads++
		inv.Hash = fmt.Sprintf("child-hash-%d", uploads)
		inv.CollectedAt = clock.Now()
		if w := agentRequest(t, h, http.MethodPost, "/v1/agent/inventory", cred, inv); w.Code != http.StatusNoContent {
			t.Fatalf("upload %d: %d %s", uploads, w.Code, w.Body)
		}
	}
	want := func(when string, events int) {
		t.Helper()
		if got, trailing := n.count("machine.inventory_changed", "same"), trailingScheduled(h, "same"); got != events || trailing {
			t.Fatalf("%s: %d events (want %d), trailing event scheduled %v", when, got, events, trailing)
		}
		wantPending(t, ft, 0)
	}

	upload(content("dev")) // nothing stored yet: a change, at once
	want("first upload", 1)

	clock.add(10 * time.Second)
	upload(content("dev"))
	want("the same content inside the window", 1)

	clock.add(inventoryEventEvery)
	upload(content("dev"))
	want("the same content after the window", 1)

	// A change after the window still fires at once.
	upload(content("dev", "prod"))
	want("a change after the window", 2)
	assertNamesOnly(t, n)
}

// trailingScheduled reports whether h has a trailing
// machine.inventory_changed scheduled for name.
func trailingScheduled(h *Hub, name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ev := h.invEvents[name]
	return ev != nil && ev.trailing != nil
}

// agentRequest sends one request to h's child-facing API with credential
// cred and body (JSON, when not nil), and returns the response.
func agentRequest(t *testing.T, h *Hub, method, path, cred string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Authorization", "Bearer "+cred)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.PublicHandler().ServeHTTP(w, req)
	return w
}

// TestInventoryEventThrottle (D17): machine.inventory_changed at most once per
// 60 s per machine; changes inside the window schedule one trailing event at
// its end; forgetting the machine or stopping the hub drops it.
func TestInventoryEventThrottle(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	// Inventories change only for enrolled machines, and a trailing event
	// checks that the machine still is.
	enrollNames(t, h.state, "m")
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

// enrollNames enrolls each name in st with the inventory grant.
func enrollNames(t *testing.T, st *HubState, names ...string) {
	t.Helper()
	for _, name := range names {
		enrollAgent(t, st, name, RoleReadOnly, CapInventory)
	}
}

// enrollAgent enrolls name in st with role and caps and returns its record
// and its credential.
func enrollAgent(t *testing.T, st *HubState, name string, role Role, caps ...string) (AgentRecord, string) {
	t.Helper()
	secret, _, err := st.CreateInvite(name, role, time.Hour, caps...)
	if err != nil {
		t.Fatal(err)
	}
	rec, cred, err := st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	return rec, cred
}

// TestTrailingInventoryEventSkipsRevoked: a trailing machine.inventory_changed
// is never emitted for a machine that is no longer enrolled: not after a
// revoke made by the CLI (which the hub learns from the state files), and
// not after the machine left (the hub drops it at once).
func TestTrailingInventoryEventSkipsRevoked(t *testing.T) {
	n := &captureNotifier{}
	ft := &fakeTimers{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, n, ft, clock)
	enrollNames(t, h.state, "cli-revoked", "left", "kept")
	count := func(machine string) int { return n.count("machine.inventory_changed", machine) }
	changeTwice := func(machine string) *fakeTimer {
		t.Helper()
		h.inventoryChanged(machine) // at once
		clock.add(time.Second)
		h.inventoryChanged(machine) // trailing
		p := ft.pending()
		return p[len(p)-1]
	}

	trailing := changeTwice("cli-revoked")
	if err := h.state.Revoke("cli-revoked"); err != nil {
		t.Fatal(err)
	}
	ft.fire(trailing)
	if got := count("cli-revoked"); got != 1 {
		t.Fatalf("revoked machine: %d events, want only the one before the revoke", got)
	}
	h.mu.Lock()
	_, kept := h.invEvents["cli-revoked"]
	h.mu.Unlock()
	if kept {
		t.Fatal("the hub kept throttling a revoked machine")
	}

	trailing = changeTwice("left")
	h.machineLeft("left")
	wantPending(t, ft, 0) // leaving cancelled the trailing event
	ft.fire(trailing)
	if got := count("left"); got != 1 {
		t.Fatalf("machine that left: %d events, want 1", got)
	}

	// An enrolled machine still gets its trailing event.
	trailing = changeTwice("kept")
	ft.fire(trailing)
	if got := count("kept"); got != 2 {
		t.Fatalf("enrolled machine: %d events, want 2", got)
	}
}

// TestLeaveDropsTrailingInventoryEvent: through the network, a child that
// changes its inventory twice and leaves gets no trailing event.
func TestLeaveDropsTrailingInventoryEvent(t *testing.T) {
	n := &captureNotifier{}
	window := 2 * time.Second
	e := startHub(t, func(cfg *HubConfig) {
		cfg.Notifier = n
		cfg.inventoryEventEvery = window
	})
	hub := e.rh.Hub
	c := joinChild(t, e.inviteCaps(t, "leaver", RoleReadOnly, CapInventory), "")
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"dev", "prod"} {
		inv := InventoryResult{Profiles: []InventoryProfile{{Name: name}}}
		if _, err := doJSON(context.Background(), a.http, http.MethodPost, a.url("/v1/agent/inventory"), c.binding.Credential, inv, nil); err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
	}
	scheduled := func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		ev := hub.invEvents["leaver"]
		return ev != nil && ev.trailing != nil
	}
	if n.count("machine.inventory_changed", "leaver") != 1 || !scheduled() {
		t.Fatalf("after two changes: %d events, trailing event scheduled %v", n.count("machine.inventory_changed", "leaver"), scheduled())
	}
	if err := a.Leave(context.Background()); err != nil {
		t.Fatal(err)
	}
	if scheduled() {
		t.Fatal("the trailing event survived the leave")
	}
	time.Sleep(window + 300*time.Millisecond)
	if got := n.count("machine.inventory_changed", "leaver"); got != 1 {
		t.Fatalf("%d inventory_changed events, want only the first", got)
	}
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
