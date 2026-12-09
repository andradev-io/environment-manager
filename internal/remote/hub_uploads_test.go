package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// TestInventoryUploadBudget walks one machine's upload budget with a fake
// clock: the burst at once, then one upload per inventoryUploadEvery, one
// more for every write it applied (capped), a refill never above the burst,
// and a fresh budget for a machine enrolled again under the name.
func TestInventoryUploadBudget(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, clock)
	take := func(name string) time.Duration {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.takeUploadLocked(name)
	}
	credit := func(name string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.creditUploadLocked(name)
	}
	drain := func(name string) int {
		n := 0
		for take(name) == 0 {
			if n++; n > 100 {
				t.Fatal("the budget never ran out")
			}
		}
		return n
	}

	if got := drain("m"); got != inventoryUploadBurst {
		t.Fatalf("burst of %d uploads, want %d", got, inventoryUploadBurst)
	}
	if w := take("m"); w <= 0 || w > inventoryUploadEvery {
		t.Fatalf("upload over the burst: wait %v", w)
	}
	if w := take("other"); w != 0 {
		t.Fatalf("another machine was refused (wait %v)", w)
	}

	clock.add(inventoryUploadEvery)
	if got := drain("m"); got != 1 {
		t.Fatalf("%d uploads earned in one period, want 1", got)
	}

	credit("m")
	if got := drain("m"); got != 1 {
		t.Fatalf("%d uploads for one applied write, want 1", got)
	}
	for range 3 * inventoryUploadMax {
		credit("m")
	}
	if got := drain("m"); got != inventoryUploadMax {
		t.Fatalf("%d uploads saved up, want the cap of %d", got, inventoryUploadMax)
	}

	clock.add(24 * time.Hour)
	if got := drain("m"); got != inventoryUploadBurst {
		t.Fatalf("%d uploads after a quiet day, want the burst of %d", got, inventoryUploadBurst)
	}

	h.forgetMachine("m")
	if got := drain("m"); got != inventoryUploadBurst {
		t.Fatalf("machine enrolled again: %d uploads, want a fresh burst", got)
	}
	h.machineLeft("m")
	if got := drain("m"); got != inventoryUploadBurst {
		t.Fatalf("machine that left and came back: %d uploads, want a fresh burst", got)
	}
}

// TestInventoryUploadsLimited: over the network, a child posting uploads in
// a row is refused with 429 and Retry-After once its burst is spent, and the
// refused upload stores nothing; a write it applied pays for the next one,
// a read does not.
func TestInventoryUploadsLimited(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.inviteCaps(t, "chatty", RoleReadWrite, CapInventory), "")
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(profileName string) *http.Response {
		t.Helper()
		body, err := json.Marshal(InventoryResult{Profiles: []InventoryProfile{{Name: profileName}}})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, a.url("/v1/agent/inventory"), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+c.binding.Credential)
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	stored := func() string {
		t.Helper()
		all, err := e.st.LoadInventory()
		if err != nil {
			t.Fatal(err)
		}
		if p := all["chatty"].Profiles; len(p) == 1 {
			return p[0].Name
		}
		return ""
	}
	answer := func(job Job) {
		t.Helper()
		pj := &pendingJob{job: job, agent: "chatty", done: make(chan Result, 1)}
		pj.job.ID = randomID(16)
		e.rh.Hub.mu.Lock()
		e.rh.Hub.jobs[pj.job.ID] = pj
		e.rh.Hub.mu.Unlock()
		if _, err := doJSON(context.Background(), a.http, http.MethodPost, a.url("/v1/agent/result/"+pj.job.ID), c.binding.Credential, Result{OK: true}, nil); err != nil {
			t.Fatal(err)
		}
	}

	for i := range inventoryUploadBurst {
		if resp := upload("burst"); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("upload %d of the burst: %d", i, resp.StatusCode)
		}
	}
	resp := upload("flood")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("upload over the burst: %d, want 429", resp.StatusCode)
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || s < 1 || s > int(inventoryUploadEvery/time.Second)+1 {
		t.Fatalf("Retry-After %q", resp.Header.Get("Retry-After"))
	}
	if got := stored(); got != "burst" {
		t.Fatalf("stored inventory %q after a refused upload, want the last accepted one", got)
	}

	answer(Job{Op: OpList}) // a read earns nothing
	if resp := upload("after-read"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("upload after a read: %d, want 429", resp.StatusCode)
	}
	answer(Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "K", Value: ptr("v")}})
	if resp := upload("after-write"); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("upload after an applied write: %d, want 204", resp.StatusCode)
	}
	if got := stored(); got != "after-write" {
		t.Fatalf("stored inventory %q, want the upload after the write", got)
	}
}
