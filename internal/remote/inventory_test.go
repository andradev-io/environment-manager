package remote

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// TestCollectInventoryNoValues ensures CollectInventory never exposes variable
// values or secret references in its JSON output, while still reporting var names
// and the HasReferences flag.
func TestCollectInventoryNoValues(t *testing.T) {
	home := t.TempDir()
	store := &profile.Store{Dir: home}
	_ = store.Save(profile.Profile{
		Name: "dev",
		Vars: map[string]string{"API_URL": "https://secret.example.com/v1", "TOKEN": "s3cr3t-value"},
	})
	_ = store.Save(profile.Profile{
		Name: "staging",
		Vars: map[string]string{"DB_HOST": "db.internal"},
		Secrets: map[string]profile.SecretRef{
			"DB_PASS": {Provider: profile.ProviderGopass, Path: "work/db/staging"},
		},
	})

	inv, err := CollectInventory(context.Background(), store, "", home)
	if err != nil {
		t.Fatalf("CollectInventory: %v", err)
	}

	b, err := json.Marshal(inv)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)

	// Var names must appear.
	for _, want := range []string{"API_URL", "TOKEN", "DB_HOST", "DB_PASS"} {
		if !strings.Contains(s, want) {
			t.Errorf("var name %q missing from inventory JSON", want)
		}
	}
	// Values must NOT appear.
	for _, bad := range []string{"s3cr3t-value", "https://secret.example.com/v1", "db.internal", "work/db/staging"} {
		if strings.Contains(s, bad) {
			t.Errorf("value %q leaked into inventory JSON", bad)
		}
	}

	// HasReferences must be true for staging, false for dev.
	var foundDev, foundStaging bool
	for _, p := range inv.Profiles {
		switch p.Name {
		case "dev":
			foundDev = true
			if p.HasReferences {
				t.Error("dev should not have HasReferences=true")
			}
		case "staging":
			foundStaging = true
			if !p.HasReferences {
				t.Error("staging should have HasReferences=true")
			}
		}
	}
	if !foundDev || !foundStaging {
		t.Fatalf("profiles missing: dev=%v staging=%v (got %+v)", foundDev, foundStaging, inv.Profiles)
	}
}

// TestInventoryGrantEnforcementChild verifies that executeInventory refuses
// when the target lacks CapInventory.
func TestInventoryGrantEnforcementChild(t *testing.T) {
	store := &profile.Store{Dir: t.TempDir()}
	res := executeInventory(context.Background(), Target{Store: store, Caps: []string{}}, "")
	if res.OK {
		t.Fatal("expected refusal without CapInventory")
	}
	if res.Code != CodeNotGranted {
		t.Fatalf("want code %q, got %q (error=%q)", CodeNotGranted, res.Code, res.Error)
	}
}

// TestInventoryGrantEnforcementHub sets up a real hub, enrolls an agent
// WITHOUT CapInventory, relays an inventory op, and asserts the hub refuses
// with ErrAgentNoInventory before the job ever reaches the child.
func TestInventoryGrantEnforcementHub(t *testing.T) {
	e := startHub(t, nil)
	// Invite without CapInventory (no caps at all).
	code, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "noinv", RoleReadWrite, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c := joinChild(t, code, "")
	c.run(t, e)

	_, err = e.admin.Relay("noinv", Job{Op: OpInventory})
	if err == nil {
		t.Fatal("expected error relaying inventory to agent without grant")
	}
	if !strings.Contains(err.Error(), "inventory") {
		t.Fatalf("error should mention inventory: %v", err)
	}
	// The hub itself refuses; the child's store is untouched.
	if names, _ := c.store.List(); len(names) != 0 {
		t.Fatalf("child store should be empty, got %v", names)
	}
}

// TestInventoryUploadOnConnect verifies that an agent enrolled WITH
// CapInventory uploads its inventory on connect, and the hub stores it.
func TestInventoryUploadOnConnect(t *testing.T) {
	e := startHub(t, nil)
	// Invite WITH CapInventory.
	code, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "with-inventory", RoleReadWrite, 15*time.Minute, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	store := &profile.Store{Dir: home}
	_ = store.Save(profile.Profile{Name: "local", Vars: map[string]string{"K": "v"}})
	c := &child{home: home, dir: home + "/agent", store: store}
	b, err := Join(context.Background(), c.dir, code, "", false)
	if err != nil {
		t.Fatal(err)
	}
	c.binding = b
	c.run(t, e)

	// Wait for inventory to appear in the hub's stored inventory.
	waitFor(t, func() bool {
		inv, err := e.st.LoadInventory()
		if err != nil {
			return false
		}
		_, ok := inv["with-inventory"]
		return ok
	})

	inv, err := e.st.LoadInventory()
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	got, ok := inv["with-inventory"]
	if !ok {
		t.Fatal("inventory not stored for with-inventory")
	}
	if got.Hash == "" {
		t.Error("stored inventory has empty hash")
	}
	// The uploaded inventory should reflect the child's state.
	var foundLocal bool
	for _, p := range got.Profiles {
		if p.Name == "local" {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Errorf("uploaded inventory missing 'local' profile: %+v", got.Profiles)
	}
}

// TestInventoryHashExcludesTimestamp verifies that two calls to
// CollectInventory with identical state produce identical hashes despite
// different CollectedAt timestamps.
func TestInventoryHashExcludesTimestamp(t *testing.T) {
	home := t.TempDir()
	store := &profile.Store{Dir: home}
	_ = store.Save(profile.Profile{Name: "x", Vars: map[string]string{"A": "1"}})

	inv1, err := CollectInventory(context.Background(), store, "", home)
	if err != nil {
		t.Fatalf("first collect: %v", err)
	}
	// Ensure a different timestamp.
	time.Sleep(10 * time.Millisecond)
	inv2, err := CollectInventory(context.Background(), store, "", home)
	if err != nil {
		t.Fatalf("second collect: %v", err)
	}

	if inv1.CollectedAt.Equal(inv2.CollectedAt) {
		t.Skip("timestamps happened to match; retry")
	}
	if inv1.Hash != inv2.Hash {
		t.Fatalf("hashes differ despite identical state:\n  hash1=%s collectedAt1=%s\n  hash2=%s collectedAt2=%s",
			inv1.Hash, inv1.CollectedAt, inv2.Hash, inv2.CollectedAt)
	}
}

// TestCodeUnknownOperationMapping verifies that when a child returns an
// unstructured "unknown operation" error, the hub normalizes it to
// CodeUnknownOperation before delivering it to the waiting parent.
// We test this by directly invoking the hub's result handler with a crafted
// pending job, bypassing the need for a running agent loop.
func TestCodeUnknownOperationMapping(t *testing.T) {
	e := startHub(t, nil)
	hub := e.rh.Hub

	// Create a pending job directly in the hub (simulating a relay in progress).
	pj := &pendingJob{
		job:   Job{ID: randomID(16), Op: OpInventory},
		agent: "test-agent",
		done:  make(chan Result, 1),
	}
	hub.mu.Lock()
	hub.jobs[pj.job.ID] = pj
	hub.mu.Unlock()

	// Simulate the child posting a result with an unstructured "unknown operation" error.
	fakeRes := Result{OK: false, Error: `unknown operation "inventory"`}

	// Call finish directly, which is what the result handler does after normalization.
	// But first, apply the same normalization logic the result handler uses.
	normalized := fakeRes
	if !normalized.OK && normalized.Code == "" && strings.Contains(normalized.Error, "unknown operation") {
		normalized = Result{OK: false, Code: CodeUnknownOperation, Error: "this agent runs an older envmgr version that does not support this operation; update envmgr on that machine"}
	}
	hub.finish(pj, normalized)

	// Verify the parent receives the normalized code.
	select {
	case res := <-pj.done:
		if res.Code != CodeUnknownOperation {
			t.Fatalf("want code %q, got %q (error=%q)", CodeUnknownOperation, res.Code, res.Error)
		}
		if !strings.Contains(res.Error, "older envmgr version") {
			t.Errorf("normalized error should mention older version: %q", res.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not receive result in time")
	}

	// Also verify the normalization logic in the actual HTTP handler path by
	// testing that the hub.result handler applies the mapping. We do this by
	// creating another pending job and posting via HTTP.
	pj2 := &pendingJob{
		job:   Job{ID: randomID(16), Op: OpInventory},
		agent: "http-test-agent",
		done:  make(chan Result, 1),
	}
	hub.mu.Lock()
	hub.jobs[pj2.job.ID] = pj2
	hub.mu.Unlock()

	// Enroll an agent so the HTTP auth passes.
	code, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "http-test-agent", RoleReadWrite, 15*time.Minute, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	c := joinChild(t, code, "")
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Post the unstructured error via HTTP.
	unstructured := Result{OK: false, Error: `unknown operation "inventory"`}
	_, postErr := doJSON(context.Background(), a.http, "POST",
		a.url("/v1/agent/result/"+pj2.job.ID), c.binding.Credential, unstructured, nil)
	if postErr != nil {
		t.Fatalf("posting result via HTTP: %v", postErr)
	}

	select {
	case res := <-pj2.done:
		if res.Code != CodeUnknownOperation {
			t.Fatalf("HTTP path: want code %q, got %q (error=%q)", CodeUnknownOperation, res.Code, res.Error)
		}
		if !strings.Contains(res.Error, "older envmgr version") {
			t.Errorf("HTTP path: normalized error should mention older version: %q", res.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP path: did not receive result in time")
	}
}
