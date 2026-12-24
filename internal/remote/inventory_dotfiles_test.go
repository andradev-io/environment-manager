package remote

// Phase E, section 7 of the design note and section 11 group 13: the
// inventory's dotfiles detail. NewAgent sets HomeDir; the detail is sent only
// while the person at this machine allows dotfiles control, the agent is not
// privileged and the registered folder passes CheckRepoDir; a parent older
// than phase E refuses it, and the agent then sends the inventory without it
// (upload and relayed inventory alike) instead of failing or reconnecting.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestNewAgentHomeDirAndPrivilege(t *testing.T) {
	h := newFakeHub(t)
	st := &profile.Store{Dir: t.TempDir()}
	a, err := NewAgent(h.binding(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.HomeDir != st.Dir || a.BindingDir != "" || a.Privileged != DetectPrivileged() {
		t.Fatalf("agent: home %q binding %q privileged %v", a.HomeDir, a.BindingDir, a.Privileged)
	}
	if a, err := NewAgent(h.binding(), nil, nil); err != nil || a.HomeDir != "" {
		t.Fatalf("nil store: %v %v", a, err)
	}
}

// inventoryTarget is an inventory-granted target on w with the given
// allowance.
func (w dotWorld) inventoryTarget(allow func(string) (bool, error)) Target {
	tg := w.target(RoleReadOnly)
	tg.Caps, tg.Allowance = []string{CapInventory}, allow
	return tg
}

func inventoryOf(t *testing.T, tg Target) *InventoryResult {
	t.Helper()
	res := ExecuteJobContext(context.Background(), tg, Job{Op: OpInventory})
	if !res.OK || res.Inventory == nil {
		t.Fatalf("inventory: %+v", res)
	}
	return res.Inventory
}

// The detail comes only while allowed, unprivileged and with a folder that
// passes CheckRepoDir; it carries names and numbers, no path; it changes the
// hash.
func TestInventoryDetailOnlyWhileAllowed(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": ".zshrc", "dest": "~/.other", "os": ["plan9"]}`)
	yes := onlyAllows(CapDotfiles)

	inv := inventoryOf(t, w.inventoryTarget(yes))
	if inv.Dotfiles == nil || !inv.Dotfiles.Registered || inv.Dotfiles.Detail == nil {
		t.Fatalf("allowed: %+v", inv.Dotfiles)
	}
	d := *inv.Dotfiles.Detail
	if d.NotInPlace == nil || *d.NotInPlace != 1 || !d.NotGit || d.Branch != "" || d.Head != "" || d.Upstream != "" {
		t.Fatalf("detail of a plain folder: %+v", d)
	}
	raw, _ := json.Marshal(inv.Dotfiles)
	for _, k := range []string{`"detail"`, `"branch"`, `"head"`, `"upstream"`, `"ahead"`, `"behind"`, `"dirty"`, `"notInPlace"`} {
		if !strings.Contains(string(raw), k) {
			t.Fatalf("detail JSON lacks %s: %s", k, raw)
		}
	}
	if strings.Contains(string(raw), w.root) || strings.Contains(string(raw), ".zshrc") {
		t.Fatalf("detail leaks: %s", raw)
	}
	withHash := inv.Hash

	for name, tg := range map[string]Target{
		"no allowance check": w.inventoryTarget(nil),
		"not allowed":        w.inventoryTarget(func(string) (bool, error) { return false, nil }),
		"unreadable":         w.inventoryTarget(func(string) (bool, error) { return true, errors.New("bad parent.json") }),
		"packages only":      w.inventoryTarget(onlyAllows(CapPackages)),
		"privileged": func() Target {
			tg := w.inventoryTarget(yes)
			tg.Privileged = true
			return tg
		}(),
	} {
		inv := inventoryOf(t, tg)
		if inv.Dotfiles == nil || !inv.Dotfiles.Registered || inv.Dotfiles.Detail != nil {
			t.Fatalf("%s: %+v", name, inv.Dotfiles)
		}
		if inv.Hash == withHash {
			t.Fatalf("%s: the detail does not change the hash", name)
		}
	}
	// withoutDetail gives the inventory without it, hash included
	plain := inventoryOf(t, w.inventoryTarget(nil))
	inv = inventoryOf(t, w.inventoryTarget(yes))
	if !withoutDetail(inv) || inv.Dotfiles.Detail != nil || inv.Hash != plain.Hash || withoutDetail(inv) {
		t.Fatalf("withoutDetail: %+v %s %s", inv.Dotfiles, inv.Hash, plain.Hash)
	}
	// CollectInventory (the exported form) never adds it
	ci, err := CollectInventory(context.Background(), &profile.Store{Dir: w.envmgr}, tempHosts(t), w.envmgr)
	if err != nil || ci.Dotfiles == nil || ci.Dotfiles.Detail != nil {
		t.Fatalf("CollectInventory: %+v %v", ci.Dotfiles, err)
	}

	// a registered folder the checks refuse now
	if err := w.svc.Store.SaveConfig(dotfiles.Config{Dir: w.home}); err != nil {
		t.Fatal(err)
	}
	if inv := inventoryOf(t, w.inventoryTarget(yes)); inv.Dotfiles == nil || inv.Dotfiles.Detail != nil {
		t.Fatalf("refused folder: %+v", inv.Dotfiles)
	}
	// nothing registered
	empty := emptyDotWorld(t)
	if inv := inventoryOf(t, empty.inventoryTarget(yes)); inv.Dotfiles != nil {
		t.Fatalf("nothing registered: %+v", inv.Dotfiles)
	}
}

// With a git clone the detail names the branch, HEAD and upstream.
func TestInventoryDetailGit(t *testing.T) {
	w, _ := gitDotWorld(t)
	inv := inventoryOf(t, w.inventoryTarget(onlyAllows(CapDotfiles)))
	d := inv.Dotfiles.Detail
	if d == nil || d.NotGit || d.Branch != "main" || len(d.Head) != dotfilesShortHex || d.Upstream != "origin/main" || d.Ahead != 0 || d.Behind != 0 || d.Dirty != 0 || d.NotInPlace == nil || *d.NotInPlace != 1 {
		t.Fatalf("detail: %+v", d)
	}
	writeTestFile(t, w.repo+"/.zshrc", "# edited\n")
	if d := inventoryOf(t, w.inventoryTarget(onlyAllows(CapDotfiles))).Dotfiles.Detail; d == nil || d.Dirty != 1 {
		t.Fatalf("dirty detail: %+v", d)
	}
}

// inventoryAgent is an agent of h whose machine is w, with the dotfiles
// allowance recorded.
func inventoryAgent(t *testing.T, h *fakeHub, w dotWorld) (*Agent, *syncBuf) {
	t.Helper()
	b := h.binding(CapInventory)
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, time.Now())
	buf := &syncBuf{}
	a, err := NewAgent(b, &profile.Store{Dir: w.envmgr}, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir, a.HostsFile = &svc, false, dir, tempHosts(t)
	return a, buf
}

func hasDetail(raw json.RawMessage) bool { return strings.Contains(string(raw), `"detail"`) }

// A parent of this version takes the detail with an upload and a relayed
// inventory.
func TestInventoryDetailReachesTheParent(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newFakeHub(t)
	a, _ := inventoryAgent(t, h, w)
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("upload failed")
	}
	h.set(func(h *fakeHub) { h.jobs = []string{`{"id":"%ID%","op":"inventory"}`} })
	if err := a.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.invPosts != 1 || len(h.inventories) != 1 || !hasDetail(h.inventories[0]) {
		t.Fatalf("upload: %d posts %s", h.invPosts, h.inventories)
	}
	if h.resultPosts != 1 || len(h.results) != 1 || !hasDetail(h.results[0]) {
		t.Fatalf("result: %d posts %s", h.resultPosts, h.results)
	}
	if a.omitDetail.Load() {
		t.Fatal("the detail is switched off")
	}
}

// A parent older than phase E refuses the detail (strict decoding, 400): the
// agent sends the same inventory once more without it, and leaves it out
// from then on; a relayed inventory gets the same fallback and the loop does
// not end (no reconnect).
func TestInventoryDetailOlderParentFallback(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)

	// upload
	h := newFakeHub(t)
	h.set(func(h *fakeHub) { h.strictOld = true })
	a, buf := inventoryAgent(t, h, w)
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("upload failed")
	}
	h.mu.Lock()
	posts, kept := h.invPosts, append([]json.RawMessage(nil), h.inventories...)
	h.mu.Unlock()
	if posts != 2 || len(kept) != 1 || hasDetail(kept[0]) || !a.omitDetail.Load() {
		t.Fatalf("fallback: %d posts, kept %s, omit %v", posts, kept, a.omitDetail.Load())
	}
	var inv InventoryResult
	if err := json.Unmarshal(kept[0], &inv); err != nil || inv.Hash != computeInventoryHash(inv) {
		t.Fatalf("the hash of the inventory without the detail: %v", err)
	}
	if !strings.Contains(buf.String(), "older envmgr") {
		t.Fatalf("log: %q", buf.String())
	}
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("second upload failed")
	}
	if n, _ := h.posts(); n != 3 {
		t.Fatalf("the detail was tried again: %d posts", n)
	}

	// relayed inventory
	h2 := newFakeHub(t)
	h2.set(func(h *fakeHub) {
		h.strictOld = true
		h.jobs = []string{`{"id":"%ID%","op":"inventory"}`, `{"id":"%ID%","op":"inventory"}`}
	})
	a2, _ := inventoryAgent(t, h2, w)
	if err := a2.once(context.Background()); err != nil {
		t.Fatalf("a refused detail ended the loop: %v", err)
	}
	h2.mu.Lock()
	posts, results := h2.resultPosts, append([]json.RawMessage(nil), h2.results...)
	h2.mu.Unlock()
	if posts != 2 || len(results) != 1 || hasDetail(results[0]) || !a2.omitDetail.Load() {
		t.Fatalf("relayed fallback: %d posts %s", posts, results)
	}
	var res Result
	if err := json.Unmarshal(results[0], &res); err != nil || !res.OK || res.Inventory == nil || res.Inventory.Hash != computeInventoryHash(*res.Inventory) {
		t.Fatalf("relayed result: %s %v", results[0], err)
	}
	if err := a2.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, n := h2.posts(); n != 3 {
		t.Fatalf("the detail was tried again: %d posts", n)
	}
	// an older parent with a privileged agent never sees a detail, so
	// nothing falls back
	h3 := newFakeHub(t)
	h3.set(func(h *fakeHub) { h.strictOld = true })
	a3, _ := inventoryAgent(t, h3, w)
	a3.Privileged = true
	ok := a3.uploadInventory(context.Background(), true)
	if n, _ := h3.posts(); !ok || n != 1 || a3.omitDetail.Load() {
		t.Fatalf("privileged upload: %v, %d posts", ok, n)
	}
}
