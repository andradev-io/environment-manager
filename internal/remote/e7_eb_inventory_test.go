package remote

// Gate E7, package eb: the inventory's dotfiles detail (findings 8 and 22).
// It never plans a manifest over the entries a dotfiles answer may carry,
// one deadline (detailTimeout) bounds all of it, and when the entries not in
// place were not counted it leaves notInPlace out; a registered folder that
// is not a git work tree says so (notGit) instead of sending git facts at
// their zero values.

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

func allowedYes() (bool, error) { return true, nil }

// detailJSON is the dotfiles detail of inv as JSON, "" when there is none.
func detailJSON(t *testing.T, inv *InventoryResult) string {
	t.Helper()
	if inv.Dotfiles == nil || inv.Dotfiles.Detail == nil {
		return ""
	}
	raw, err := json.Marshal(inv.Dotfiles.Detail)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A plain folder: notGit, no git facts beyond their zero values, the count.
// A clone: no notGit, its branch.
func TestInventoryDetailNotGit(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	raw := detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if !strings.Contains(raw, `"notGit":true`) || !strings.Contains(raw, `"notInPlace":1`) || !strings.Contains(raw, `"branch":""`) || !strings.Contains(raw, `"head":""`) {
		t.Fatalf("detail of a plain folder: %s", raw)
	}
	g, _ := gitDotWorld(t)
	raw = detailJSON(t, inventoryOf(t, g.inventoryTarget(allowedYes)))
	if raw == "" || strings.Contains(raw, "notGit") || !strings.Contains(raw, `"branch":"main"`) || !strings.Contains(raw, `"upstream":"origin/main"`) {
		t.Fatalf("detail of a clone: %s", raw)
	}
}

// Over dotfilesMaxEntries the manifest is not planned at all: the detail
// comes with its git facts and without notInPlace.
func TestInventoryDetailEntriesCap(t *testing.T) {
	var links []string
	for i := 0; i < dotfilesMaxEntries+1; i++ {
		links = append(links, fmt.Sprintf(`{"src": ".zshrc", "dest": "~/many/f%03d"}`, i))
	}
	w := newDotWorld(t, strings.Join(links, ","))
	rb := recordBackend(t)
	raw := detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if raw == "" || strings.Contains(raw, "notInPlace") || !strings.Contains(raw, `"notGit":true`) {
		t.Fatalf("detail over the entries cap: %s", raw)
	}
	if rb.has("plan") {
		t.Fatalf("a manifest over the cap was planned: %v", rb.took())
	}
}

// One deadline bounds the detail: a plan that outlasts it leaves notInPlace
// out (the git facts stay); while that plan still runs, later collections
// start no other one; once it ended the count comes back.
func TestInventoryDetailDeadline(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	rb := recordBackend(t)
	prev := detailTimeout
	detailTimeout = 200 * time.Millisecond
	t.Cleanup(func() { detailTimeout = prev })
	release := make(chan struct{})
	var planned atomic.Int32
	rb.planHook = func(*dotfiles.Plan) {
		planned.Add(1)
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		waitFor(t, func() bool { return !detailCounting.Load() })
	})

	start := time.Now()
	raw := detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the detail took %v", took)
	}
	if raw == "" || strings.Contains(raw, "notInPlace") || !strings.Contains(raw, `"notGit":true`) {
		t.Fatalf("detail past its deadline: %s", raw)
	}
	raw = detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if raw == "" || strings.Contains(raw, "notInPlace") || planned.Load() != 1 {
		t.Fatalf("while a plan still runs: %s (%d plans)", raw, planned.Load())
	}
	close(release)
	waitFor(t, func() bool { return !detailCounting.Load() })
	rb.planHook = nil
	raw = detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if !strings.Contains(raw, `"notInPlace":1`) {
		t.Fatalf("after the slow plan ended: %s", raw)
	}
}
