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
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

func allowedYes(string) (bool, error) { return true, nil }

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
	detailTimeout = time.Second // room for the git facts on a slow machine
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
	if took := time.Since(start); took > 5*time.Second {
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
	// This count must end in time: past the deadline the last count would
	// stand in for it while it still runs.
	detailTimeout = 30 * time.Second
	raw = detailJSON(t, inventoryOf(t, w.inventoryTarget(allowedYes)))
	if !strings.Contains(raw, `"notInPlace":1`) {
		t.Fatalf("after the slow plan ended: %s", raw)
	}
	if detailCounting.Load() {
		t.Fatal("a count that answered in time still counts as running")
	}
}

// planGate holds up the plans of the recording backend while it is shut.
type planGate struct {
	mu   sync.Mutex
	shut chan struct{}
}

func (g *planGate) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.shut == nil {
		g.shut = make(chan struct{})
	}
}

func (g *planGate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.shut != nil {
		close(g.shut)
		g.shut = nil
	}
}

func (g *planGate) wait() {
	g.mu.Lock()
	c := g.shut
	g.mu.Unlock()
	if c != nil {
		<-c
	}
}

// A count that outlasted the deadline is not thrown away: a later
// collection whose own count does not finish in time reports it while the
// state it describes is unchanged (the registered folder, what ~ means, the
// manifest, envmgr's record of applied links, the repository's HEAD), so a
// manifest whose plan takes longer than the deadline is counted one
// collection late, and a count near the deadline does not come and go (which
// would change the inventory's hash). Once that state changed, an older
// count is never reported.
func TestInventoryDetailKeepsLastCount(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.second"}`)
	rb := recordBackend(t)
	prev := detailTimeout
	detailTimeout = 500 * time.Millisecond
	t.Cleanup(func() { detailTimeout = prev })
	gate := &planGate{}
	rb.planHook = func(*dotfiles.Plan) { gate.wait() }
	var head atomic.Value // the HEAD RepoState reports; a pull or a commit moves it
	head.Store("")
	rb.stateHook = func(st *dotfiles.RepoState, _ *error) { st.Head = head.Load().(string) }
	t.Cleanup(func() {
		gate.open()
		waitFor(t, func() bool { return !detailCounting.Load() })
	})
	// slowly is a collection whose own count does not finish in time; that
	// count then ends in the background.
	slowly := func() *InventoryResult {
		t.Helper()
		gate.hold()
		inv := inventoryOf(t, w.inventoryTarget(allowedYes))
		gate.open()
		waitFor(t, func() bool { return !detailCounting.Load() })
		return inv
	}
	counted := func(stage string, inv *InventoryResult, want string) {
		t.Helper()
		raw := detailJSON(t, inv)
		if raw == "" || !strings.Contains(raw, `"notGit":true`) {
			t.Fatalf("%s: no detail: %s", stage, raw)
		}
		if want == "" && strings.Contains(raw, "notInPlace") || want != "" && !strings.Contains(raw, `"notInPlace":`+want) {
			t.Fatalf("%s: %s, want notInPlace %q", stage, raw, want)
		}
	}

	counted("the first collection, its plan slow", slowly(), "")
	kept := slowly()
	counted("a slow plan after one that ended late", kept, "2")
	fresh := inventoryOf(t, w.inventoryTarget(allowedYes))
	counted("a plan in time", fresh, "2")
	if fresh.Hash != kept.Hash {
		t.Fatal("the inventory's hash changed with the same count")
	}

	// envmgr's record changed (a link or unlink, here or from the parent)
	rec := dotfiles.Applied{Links: []dotfiles.AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: filepath.Join(w.home, ".zshrc"), Mode: "copy"}}}
	if err := w.svc.Store.SaveApplied(rec); err != nil {
		t.Fatal(err)
	}
	counted("after the record changed", slowly(), "")
	// the manifest changed
	writeTestFile(t, filepath.Join(w.repo, dotfiles.ManifestFile), `{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}]}`)
	counted("after the manifest changed", slowly(), "")
	counted("the new state, kept in its turn", slowly(), "1")
	// HEAD moved
	head.Store("0123456789ab")
	counted("after HEAD moved", slowly(), "")
	counted("the new HEAD, kept in its turn", slowly(), "1")
}
