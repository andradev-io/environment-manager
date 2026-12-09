package remote

import "time"

// Inventory upload budget. Every accepted upload takes the state
// lock and rewrites inventory.json, so an enrolled child, compromised or
// broken, must not be able to post uploads in a loop and starve what waits
// for that lock: the parent CLI, enrollments, the panel's writes. An upload
// over the budget is refused (429) before the lock is taken.
const (
	// inventoryUploadBurst is how many uploads a machine may send at once.
	inventoryUploadBurst = 5
	// inventoryUploadEvery is how often a machine earns one more upload, up
	// to the burst.
	inventoryUploadEvery = 12 * time.Second
	// inventoryUploadMax caps what a machine can save up, credits for
	// applied writes included.
	inventoryUploadMax = 20
)

// uploadBudget is one machine's inventory upload allowance, a token bucket:
// inventoryUploadBurst at first, one more every inventoryUploadEvery up to
// the burst, and one more for every write the hub relayed and the child
// applied (creditUploadLocked). An honest child uploads on connect, after
// every write it applied (to report its new state) and on its periodic tick,
// so the writes are paid for and the rest stays far under the budget.
// Guarded by Hub.mu.
type uploadBudget struct {
	tokens float64   // uploads allowed now
	at     time.Time // when tokens was last brought up to date
}

// uploadBudgetLocked returns name's budget, brought up to date.
func (h *Hub) uploadBudgetLocked(name string) *uploadBudget {
	now := h.now()
	b := h.uploads[name]
	if b == nil {
		b = &uploadBudget{tokens: inventoryUploadBurst, at: now}
		h.uploads[name] = b
		return b
	}
	if elapsed := now.Sub(b.at); elapsed > 0 && b.tokens < inventoryUploadBurst {
		b.tokens = min(inventoryUploadBurst, b.tokens+float64(elapsed)/float64(inventoryUploadEvery))
	}
	b.at = now
	return b
}

// takeUploadLocked spends one upload of name's budget. It returns 0 when the
// upload may go ahead, otherwise how long until the next one may.
func (h *Hub) takeUploadLocked(name string) time.Duration {
	b := h.uploadBudgetLocked(name)
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	return time.Duration((1 - b.tokens) * float64(inventoryUploadEvery))
}

// creditUploadLocked gives name one more upload, for a write it applied: the
// child reports its new state right after it, and that upload is on the
// parent, so a burst of parent writes never leaves the stored inventory
// behind.
func (h *Hub) creditUploadLocked(name string) {
	b := h.uploadBudgetLocked(name)
	b.tokens = min(inventoryUploadMax, b.tokens+1)
}
