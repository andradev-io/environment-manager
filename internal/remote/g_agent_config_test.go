package remote

// Admin panel phase G, section 4.3 "Older hub" and section 9 group 6: a hub
// before G decodes the inventory strictly and answers 400 to the config
// block. The agent then sends the inventory once more without any block and
// leaves them out until it reconnects; a hub before E then also refuses the
// dotfiles detail, which the agent drops as before (two retries at most).
// A part is left out only when the retry without it was taken. Relayed
// inventory answers get the same fallback. A config job gets its own log
// line.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// The inventory as a hub before phase G decodes it: profiles without config
// or configInvalid, and (preE) a dotfiles summary without detail.
type preGProfile struct {
	Name            string   `json:"name"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
}

type preGInventory struct {
	System      InventorySystem    `json:"system"`
	Profiles    []preGProfile      `json:"profiles"`
	Hosts       *InventoryHosts    `json:"hosts,omitempty"`
	Dotfiles    *InventoryDotfiles `json:"dotfiles,omitempty"`
	Packages    *InventoryPackages `json:"packages,omitempty"`
	Hash        string             `json:"hash"`
	CollectedAt time.Time          `json:"collectedAt"`
}

type preEGInventory struct {
	System      InventorySystem         `json:"system"`
	Profiles    []preGProfile           `json:"profiles"`
	Hosts       *InventoryHosts         `json:"hosts,omitempty"`
	Dotfiles    *olderInventoryDotfiles `json:"dotfiles,omitempty"`
	Packages    *InventoryPackages      `json:"packages,omitempty"`
	Hash        string                  `json:"hash"`
	CollectedAt time.Time               `json:"collectedAt"`
}

type preGResult struct {
	OK        bool           `json:"ok"`
	Error     string         `json:"error,omitempty"`
	Code      string         `json:"code,omitempty"`
	NotFound  bool           `json:"notFound,omitempty"`
	Inventory *preGInventory `json:"inventory,omitempty"`
}

type preEGResult struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Code      string          `json:"code,omitempty"`
	NotFound  bool            `json:"notFound,omitempty"`
	Inventory *preEGInventory `json:"inventory,omitempty"`
}

// olderHub is a parent that takes inventories and results as a hub of an
// older phase: "G" refuses config blocks, "E" refuses them and the dotfiles
// detail, "" takes everything; "all" refuses every inventory and result with
// 400, as a current hub does for a reason that is not a block (hosts groups
// that break the rules, a body it cannot read). pollFail polls fail (500)
// before the next one is answered; every poll waits pollDelay.
type olderHub struct {
	srv         *httptest.Server
	mu          sync.Mutex
	before      string
	pollFail    int
	pollDelay   time.Duration
	jobs        []string
	inventories []json.RawMessage
	invPosts    int
	results     []json.RawMessage
	resultPosts int
}

func newOlderHub(t *testing.T, before string) *olderHub {
	t.Helper()
	h := &olderHub{before: before}
	accepts := func(raw []byte, inv bool) bool {
		switch {
		case h.before == "all":
			return false
		case h.before == "G" && inv:
			return decodesAs[preGInventory](raw)
		case h.before == "G":
			return decodesAs[preGResult](raw)
		case h.before == "E" && inv:
			return decodesAs[preEGInventory](raw)
		case h.before == "E":
			return decodesAs[preEGResult](raw)
		}
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agent/inventory", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.invPosts++
		if !accepts(raw, true) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.inventories = append(h.inventories, raw)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(AgentInfo{Name: "kid", Role: RoleReadWrite, Caps: []string{CapInventory, CapDotfiles}, Parent: "older"})
	})
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		delay := h.pollDelay
		h.mu.Unlock()
		time.Sleep(delay)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.pollFail > 0 {
			h.pollFail--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if len(h.jobs) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body := strings.ReplaceAll(h.jobs[0], "%ID%", randomID(16))
		h.jobs = h.jobs[1:]
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.resultPosts++
		if !accepts(raw, false) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.results = append(h.results, raw)
		w.WriteHeader(http.StatusNoContent)
	})
	h.srv = httptest.NewTLSServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *olderHub) binding() *Binding {
	sum := sha256.Sum256(h.srv.Certificate().Raw)
	return &Binding{Parent: "older", Addr: h.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: randomID(SecretBytes), Name: "kid", Role: RoleReadWrite, Caps: []string{CapInventory}, EnrolledAt: time.Now().UTC()}
}

func (h *olderHub) counts() (invPosts, kept, resultPosts, results int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.invPosts, len(h.inventories), h.resultPosts, len(h.results)
}

func (h *olderHub) lastInventory(t *testing.T) InventoryResult {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	var inv InventoryResult
	if err := json.Unmarshal(h.inventories[len(h.inventories)-1], &inv); err != nil {
		t.Fatal(err)
	}
	return inv
}

// configAgent is an agent on store bound to h, its dotfiles from w (the
// detail is sent while allowed), with a profile holding a source.
func configAgent(t *testing.T, h *olderHub, w dotWorld) (*Agent, *syncBuf) {
	t.Helper()
	b := h.binding()
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, time.Now())
	st := &profile.Store{Dir: w.envmgr}
	src := srcOf(gServer, "billing", "dev")
	if err := st.Save(profile.Profile{Name: "dev", Source: &src}); err != nil {
		t.Fatal(err)
	}
	buf := &syncBuf{}
	a, err := NewAgent(b, st, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	svc := w.svc
	a.dotfiles, a.Privileged, a.BindingDir, a.HostsFile = &svc, false, dir, tempHosts(t)
	return a, buf
}

func hasConfig(raw json.RawMessage) bool { return strings.Contains(string(raw), `"config"`) }

// A hub before G: the upload is sent again without the config blocks (two
// posts), the hash is set again, the agent keeps them off (the next upload
// is one post) and keeps the dotfiles detail.
func TestInventoryConfigOlderHubUpload(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "G")
	a, buf := configAgent(t, h, w)
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("upload failed")
	}
	if posts, kept, _, _ := h.counts(); posts != 2 || kept != 1 {
		t.Fatalf("%d posts, %d kept", posts, kept)
	}
	inv := h.lastInventory(t)
	if inv.Hash != computeInventoryHash(inv) || inv.Dotfiles == nil || inv.Dotfiles.Detail == nil || len(inv.Profiles) != 1 || inv.Profiles[0].Config != nil {
		t.Fatalf("kept inventory: %+v", inv)
	}
	if !a.omitConfig.Load() || a.omitDetail.Load() {
		t.Fatalf("omit config %v, detail %v", a.omitConfig.Load(), a.omitDetail.Load())
	}
	if !strings.Contains(buf.String(), "the parent refused the config-server blocks of the inventory (an older envmgr)") {
		t.Fatalf("log %q", buf.String())
	}
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("second upload failed")
	}
	if posts, kept, _, _ := h.counts(); posts != 3 || kept != 2 {
		t.Fatalf("the blocks were tried again: %d posts", posts)
	}
	// The hash compared for an unforced upload is the one without blocks:
	// nothing changed, nothing is sent.
	if !a.uploadInventory(context.Background(), false) {
		t.Fatal("unforced upload")
	}
	if posts, _, _, _ := h.counts(); posts != 3 {
		t.Fatalf("an unchanged inventory was sent again: %d posts", posts)
	}
}

// A hub before E: the blocks go first, then the detail: three posts, both
// kept off; the next upload is one post.
func TestInventoryConfigOlderHubTwoSteps(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "E")
	a, _ := configAgent(t, h, w)
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("upload failed")
	}
	if posts, kept, _, _ := h.counts(); posts != 3 || kept != 1 {
		t.Fatalf("%d posts, %d kept", posts, kept)
	}
	if !a.omitConfig.Load() || !a.omitDetail.Load() {
		t.Fatal("not both omitted")
	}
	inv := h.lastInventory(t)
	if inv.Hash != computeInventoryHash(inv) || inv.Dotfiles == nil || inv.Dotfiles.Detail != nil || inv.Profiles[0].Config != nil {
		t.Fatalf("kept: %+v", inv)
	}
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("second upload")
	}
	if posts, _, _, _ := h.counts(); posts != 4 {
		t.Fatalf("%d posts", posts)
	}
}

// A hub of this version takes the blocks at once; a hub before G with an
// inventory that has no block (no source) takes it at once and the agent
// keeps sending blocks later.
func TestInventoryConfigCurrentHubAndNoBlocks(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "")
	a, _ := configAgent(t, h, w)
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("upload")
	}
	if posts, _, _, _ := h.counts(); posts != 1 || a.omitConfig.Load() || h.lastInventory(t).Profiles[0].Config == nil {
		t.Fatalf("current hub: %d posts, omit %v", posts, a.omitConfig.Load())
	}

	h2 := newOlderHub(t, "G")
	a2, _ := configAgent(t, h2, w)
	if err := a2.store.Delete("dev"); err != nil {
		t.Fatal(err)
	}
	if !a2.uploadInventory(context.Background(), true) {
		t.Fatal("upload without blocks")
	}
	if posts, _, _, _ := h2.counts(); posts != 1 || a2.omitConfig.Load() {
		t.Fatalf("no blocks: %d posts, omit %v", posts, a2.omitConfig.Load())
	}
}

// A relayed inventory answer gets the same fallback, and the loop goes on.
func TestInventoryConfigOlderHubRelayed(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	for _, tc := range []struct {
		before     string
		firstPosts int
	}{{"G", 2}, {"E", 3}} {
		h := newOlderHub(t, tc.before)
		h.jobs = []string{`{"id":"%ID%","op":"inventory"}`, `{"id":"%ID%","op":"inventory"}`}
		a, _ := configAgent(t, h, w)
		if err := a.once(context.Background()); err != nil {
			t.Fatalf("%s: a refused block ended the loop: %v", tc.before, err)
		}
		_, _, posts, kept := h.counts()
		if posts != tc.firstPosts || kept != 1 || !a.omitConfig.Load() {
			t.Fatalf("%s: %d posts, %d kept", tc.before, posts, kept)
		}
		h.mu.Lock()
		raw := h.results[0]
		h.mu.Unlock()
		var res Result
		if err := json.Unmarshal(raw, &res); err != nil || !res.OK || res.Inventory == nil || hasConfig(raw) || res.Inventory.Hash != computeInventoryHash(*res.Inventory) {
			t.Fatalf("%s: relayed result %s %v", tc.before, raw, err)
		}
		if err := a.once(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, _, posts, _ := h.counts(); posts != tc.firstPosts+1 {
			t.Fatalf("%s: the blocks were tried again: %d posts", tc.before, posts)
		}
	}
}

// A config job through the agent loop: its answer reaches the parent and the
// log line names the op, the profile, ok, changed and the code, never the
// server, the app or the env.
func TestConfigJobThroughTheAgent(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "")
	h.jobs = []string{`{"id":"%ID%","op":"config.attach","args":{"profile":"new","config":{"server":"` + gServer + `","app":"billing-app","env":"staging-env"}}}`}
	a, buf := configAgent(t, h, w)
	writeAllowance(t, a.BindingDir, CapConfig, time.Now())
	if err := a.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	raw := h.results[0]
	h.mu.Unlock()
	var res Result
	if err := json.Unmarshal(raw, &res); err != nil || !res.OK || res.Config == nil || !res.Config.Changed || res.Config.SetBy != ConfigSetByParent {
		t.Fatalf("answer %s %v", raw, err)
	}
	line := buf.String()
	if !strings.Contains(line, `parent op=config.attach profile="new" ok=true changed=true code=`) {
		t.Fatalf("log %q", line)
	}
	for _, s := range []string{"config.example.test", "billing-app", "staging-env"} {
		if strings.Contains(line, s) {
			t.Fatalf("log holds %q: %q", s, line)
		}
	}
	if p, err := a.store.Get("new"); err != nil || !p.SourceFromParent || !p.RemoteWritten {
		t.Fatalf("profile %+v %v", p, err)
	}
}

// A current hub that refuses one upload with 400 for a reason that is not a
// block: the retries without the config blocks and without the detail are
// refused as well (three posts, at most two retries), so nothing proves the
// blocks caused it and nothing is left out later. The next upload, taken,
// carries both. (Before the fix the first 400 left the blocks and the detail
// out until the agent restarted.)
func TestInventoryOtherRefusalKeepsConfig(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "all")
	a, buf := configAgent(t, h, w)
	if a.uploadInventory(context.Background(), true) {
		t.Fatal("a refused upload counted as done")
	}
	if posts, kept, _, _ := h.counts(); posts != 3 || kept != 0 {
		t.Fatalf("%d posts, %d kept", posts, kept)
	}
	if a.omitConfig.Load() || a.omitDetail.Load() {
		t.Fatalf("omit config %v, detail %v after a refusal the retries got too", a.omitConfig.Load(), a.omitDetail.Load())
	}
	if strings.Contains(buf.String(), "older envmgr") {
		t.Fatalf("log %q", buf.String())
	}
	h.mu.Lock()
	h.before = ""
	h.mu.Unlock()
	if !a.uploadInventory(context.Background(), true) {
		t.Fatal("second upload failed")
	}
	if posts, kept, _, _ := h.counts(); posts != 4 || kept != 1 {
		t.Fatalf("%d posts, %d kept", posts, kept)
	}
	inv := h.lastInventory(t)
	if inv.Profiles[0].Config == nil || inv.Dotfiles == nil || inv.Dotfiles.Detail == nil {
		t.Fatalf("the blocks or the detail stayed out on a hub that takes them: %+v", inv)
	}
}

// The same for a relayed inventory answer: a refusal the retries get too
// leaves nothing out of the next answer.
func TestInventoryOtherRefusalKeepsConfigRelayed(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "all")
	h.jobs = []string{`{"id":"%ID%","op":"inventory"}`, `{"id":"%ID%","op":"inventory"}`}
	a, _ := configAgent(t, h, w)
	if err := a.once(context.Background()); StatusOf(err) != http.StatusBadRequest {
		t.Fatalf("refused answer: %v", err)
	}
	if _, _, posts, kept := h.counts(); posts != 3 || kept != 0 || a.omitConfig.Load() || a.omitDetail.Load() {
		t.Fatalf("%d posts, %d kept, omit config %v, detail %v", posts, kept, a.omitConfig.Load(), a.omitDetail.Load())
	}
	h.mu.Lock()
	h.before = ""
	h.mu.Unlock()
	if err := a.once(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	raw := h.results[0]
	h.mu.Unlock()
	if _, _, posts, _ := h.counts(); posts != 4 || !hasConfig(raw) || !hasDetail(raw) {
		t.Fatalf("%d posts, answer %s", posts, raw)
	}
}

// The marks hold until the agent reconnects: a hub before G makes the agent
// leave the blocks out; after a reconnect (the hub may run a newer envmgr
// now) the upload on connect carries them again.
func TestInventoryConfigTriedAgainAfterReconnect(t *testing.T) {
	installFakeStatus(t)
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	h := newOlderHub(t, "G")
	h.pollDelay = 20 * time.Millisecond
	a, _ := configAgent(t, h, w)
	a.MaxBackoff = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("the upload without blocks", func() bool {
		_, kept, _, _ := h.counts()
		return kept == 1 && a.omitConfig.Load()
	})
	if h.lastInventory(t).Profiles[0].Config != nil {
		t.Fatal("an older hub kept the blocks")
	}
	h.mu.Lock()
	h.before = ""
	h.pollFail = 1
	h.mu.Unlock()
	waitFor("the upload with blocks after the reconnect", func() bool {
		_, kept, _, _ := h.counts()
		return kept >= 2
	})
	if h.lastInventory(t).Profiles[0].Config == nil || a.omitConfig.Load() {
		t.Fatalf("the blocks stayed out after a reconnect, omit %v", a.omitConfig.Load())
	}
}
