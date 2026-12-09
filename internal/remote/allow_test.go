package remote

// Phase E, section 2 of the design note and section 11 groups 2, 4 and 5:
// the child-local allowance in agent/parent.json. It is announced to the
// parent first and written only after a 204, under the binding lock, from
// the file read again and only for the credential the announce used; deny
// removes it locally first; the running agent only ever narrows it to what
// its parent lists; join and leave write parent.json under the same lock.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// fakeHub is a parent over pinned TLS for the child side of phase E: ping,
// the local-cap announce, poll (raw job bodies), results and inventories. With
// strictOld it decodes results and inventories as a parent older than phase
// E does (unknown fields refused with 400).
type fakeHub struct {
	srv *httptest.Server

	mu          sync.Mutex
	caps        []string // what ping says the parent lists
	capsStatus  int      // the answer to POST /v1/agent/caps (0: 204)
	capsError   string   // when set, the error text of that answer ({"error": ...})
	onAnnounce  func()   // runs while the announce is in flight
	announces   []capAnnouncement
	auths       []string
	jobs        []string // raw job bodies, %ID% replaced per poll
	results     []json.RawMessage
	resultPosts int
	resultDelay time.Duration // how long the hub takes before it reads a result
	inventories []json.RawMessage
	invPosts    int
	strictOld   bool
	pings       int
}

func newFakeHub(t *testing.T) *fakeHub {
	t.Helper()
	h := &fakeHub{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.pings++
		info := AgentInfo{Name: "kid", Role: RoleReadWrite, Caps: append([]string(nil), h.caps...), Parent: "fake"}
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, info)
	})
	mux.HandleFunc("POST /v1/agent/caps", func(w http.ResponseWriter, r *http.Request) {
		var body capAnnouncement
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		h.announces = append(h.announces, body)
		h.auths = append(h.auths, r.Header.Get("Authorization"))
		if h.onAnnounce != nil {
			h.onAnnounce() // under the hub's lock: the test reads what it saw with set
		}
		status, text := h.capsStatus, h.capsError
		h.mu.Unlock()
		if status == 0 {
			status = http.StatusNoContent
		}
		if text != "" {
			writeJSON(w, status, errorResponse{Error: text})
			return
		}
		w.WriteHeader(status)
	})
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		if len(h.jobs) == 0 {
			h.mu.Unlock()
			select { // a short long-poll, so a running agent does not spin
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body := strings.ReplaceAll(h.jobs[0], "%ID%", randomID(16))
		h.jobs = h.jobs[1:]
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body) // read first, so a post given up ends the wait below
		h.mu.Lock()
		delay := h.resultDelay
		h.mu.Unlock()
		if delay > 0 {
			select { // a slow parent (or uplink): a post given up meanwhile is not taken
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.resultPosts++
		if h.strictOld && !decodesAs[olderResult](raw) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.results = append(h.results, raw)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/agent/inventory", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.invPosts++
		if h.strictOld && !decodesAs[olderInventory](raw) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.inventories = append(h.inventories, raw)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/agent/leave", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	h.srv = httptest.NewTLSServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

// decodesAs reports whether raw decodes strictly into T.
func decodesAs[T any](raw []byte) bool {
	var v T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(&v) == nil
}

// The inventory and result as a parent older than phase E decodes them: the
// dotfiles summary has no detail and a result no dotfiles block.
type olderInventoryDotfiles struct {
	Registered  bool `json:"registered"`
	LinksOK     int  `json:"linksOk"`
	LinksBroken int  `json:"linksBroken"`
}

type olderInventory struct {
	System      InventorySystem         `json:"system"`
	Profiles    []InventoryProfile      `json:"profiles"`
	Hosts       *InventoryHosts         `json:"hosts,omitempty"`
	Dotfiles    *olderInventoryDotfiles `json:"dotfiles,omitempty"`
	Packages    *InventoryPackages      `json:"packages,omitempty"`
	Hash        string                  `json:"hash"`
	CollectedAt time.Time               `json:"collectedAt"`
}

type olderResult struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Code      string          `json:"code,omitempty"`
	NotFound  bool            `json:"notFound,omitempty"`
	Profiles  []string        `json:"profiles,omitempty"`
	Inventory *olderInventory `json:"inventory,omitempty"`
}

// announced is a copy of the announces and their Authorization headers.
func (h *fakeHub) announced() ([]capAnnouncement, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]capAnnouncement(nil), h.announces...), append([]string(nil), h.auths...)
}

// posts counts the inventory uploads and result posts the hub was sent
// (refused ones included).
func (h *fakeHub) posts() (inventories, results int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.invPosts, h.resultPosts
}

func (h *fakeHub) set(f func(h *fakeHub)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(h)
}

// binding is a binding to this hub with a fresh credential.
func (h *fakeHub) binding(caps ...string) *Binding {
	sum := sha256.Sum256(h.srv.Certificate().Raw)
	return &Binding{Parent: "fake", Addr: h.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: randomID(SecretBytes), Name: "kid", Role: RoleReadWrite, Caps: caps, EnrolledAt: time.Now().UTC()}
}

// bound saves b as this machine's binding in a new agent folder and returns
// the folder.
func bound(t *testing.T, b *Binding) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadBound(t *testing.T, dir string) *Binding {
	t.Helper()
	b, err := LoadBinding(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// shortLockWaits makes the binding lock waits short for the test.
func shortLockWaits(t *testing.T) {
	t.Helper()
	w, wl := bindingLockWait, bindingLockWaitLong
	bindingLockWait, bindingLockWaitLong = 100*time.Millisecond, 150*time.Millisecond
	t.Cleanup(func() { bindingLockWait, bindingLockWaitLong = w, wl })
}

// holdBindingLock takes the binding lock of dir as another process would.
func holdBindingLock(t *testing.T, dir string) func() {
	t.Helper()
	unlock, err := lockBinding(dir, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	return unlock
}

// A binding written before phase E (no "allowed") loads; allowances for a
// capability this envmgr does not know are ignored, not refused, and only
// the first entry per capability counts.
func TestLoadBindingAllowances(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	got := loadBound(t, dir)
	if got.Allowed != nil || got.Allows(CapDotfiles) {
		t.Fatalf("an older binding has allowances: %+v", got.Allowed)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, bindingFile)); strings.Contains(string(raw), "allowed") {
		t.Fatalf("a binding without allowances writes the field: %s", raw)
	}
	var m map[string]any
	raw, _ := os.ReadFile(filepath.Join(dir, bindingFile))
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	m["allowed"] = []map[string]any{
		{"cap": "teleport", "since": t0},
		{"cap": CapDotfiles, "since": t0},
		{"cap": CapDotfiles, "since": t0.Add(time.Hour)},
		{"cap": CapHosts, "since": t0}, // a hub cap is never a local allowance
	}
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, bindingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got = loadBound(t, dir)
	if len(got.Allowed) != 1 || got.Allowed[0].Cap != CapDotfiles || !got.Allowed[0].Since.Equal(t0) {
		t.Fatalf("allowances: %+v", got.Allowed)
	}
	if !got.Allows(CapDotfiles) || got.Allows(CapHosts) || got.Allows("teleport") {
		t.Fatalf("Allows: %+v", got.Allowed)
	}
	// A dotfiles cap in the hub's grants is still a malformed binding.
	m["caps"] = []string{CapDotfiles}
	raw, _ = json.Marshal(m)
	_ = os.WriteFile(filepath.Join(dir, bindingFile), raw, 0o600)
	if _, err := LoadBinding(dir); err == nil {
		t.Fatal("a binding whose hub grants carry the local cap loaded")
	}
}

// allow announces first and writes only after the parent's 204, with Since
// the time after it; the announce carries the binding's credential and the
// fixed body.
func TestAllowLocalCapAnnouncesThenWrites(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	var during *Binding
	h.set(func(h *fakeHub) {
		h.onAnnounce = func() { during, _ = LoadBinding(dir) }
	})
	before := time.Now().UTC()
	al, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles)
	if err != nil {
		t.Fatal(err)
	}
	var seen *Binding
	h.set(func(*fakeHub) { seen = during })
	if seen == nil || seen.Allows(CapDotfiles) {
		t.Fatalf("the allowance was written before the parent answered: %+v", seen)
	}
	if al.Cap != CapDotfiles || al.Since.Before(before) || al.Since.After(time.Now().UTC()) {
		t.Fatalf("allowance %+v", al)
	}
	got := loadBound(t, dir)
	if !got.Allows(CapDotfiles) || got.Credential != b.Credential {
		t.Fatalf("not recorded: %+v", got)
	}
	if ann, auths := h.announced(); len(ann) != 1 || ann[0] != (capAnnouncement{Cap: CapDotfiles, Allowed: true}) || auths[0] != "Bearer "+b.Credential {
		t.Fatalf("announce %+v %v", ann, auths)
	}
	// Allowing again replaces the entry (one per capability).
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	if got := loadBound(t, dir); len(got.Allowed) != 1 {
		t.Fatalf("allowances %+v", got.Allowed)
	}
}

// Nothing is written when the parent does not answer 204: an older parent
// (404), a revoked credential (401), any other answer, or a parent that is
// gone. A capability that is not a local one is refused before any request.
func TestAllowLocalCapWritesNothingWithoutTheParentsYes(t *testing.T) {
	h := newFakeHub(t)
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusNotFound, ErrParentTooOld},
		{http.StatusUnauthorized, ErrRevoked},
		{http.StatusInternalServerError, nil},
		{http.StatusOK, nil},
		{http.StatusForbidden, nil},
	} {
		b := h.binding()
		dir := bound(t, b)
		h.set(func(h *fakeHub) { h.capsStatus = tc.status })
		_, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles)
		if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Fatalf("HTTP %d: %v", tc.status, err)
		}
		if loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatalf("HTTP %d: the allowance was written", tc.status)
		}
	}
	h.set(func(h *fakeHub) { h.capsStatus = 0 })
	before, _ := h.announced()
	b := h.binding()
	dir := bound(t, b)
	for _, c := range []string{CapHosts, CapInventory, "teleport", ""} {
		if _, err := AllowLocalCap(context.Background(), dir, b, c); err == nil {
			t.Fatalf("cap %q allowed", c)
		}
	}
	if after, _ := h.announced(); len(after) != len(before) {
		t.Fatal("a non-local cap was announced")
	}
	// A parent that is gone.
	h.srv.Close()
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err == nil {
		t.Fatal("allowed with the parent gone")
	}
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("written with the parent gone")
	}
}

// A join --force or a leave between the announce and the write: the file no
// longer holds the credential the announce used, so nothing is written (and
// a removed binding is not brought back).
func TestAllowLocalCapBindingChangedMeanwhile(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	other := h.binding()
	h.set(func(h *fakeHub) { h.onAnnounce = func() { _ = SaveBinding(dir, other) } })
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("join meanwhile: %v", err)
	}
	if got := loadBound(t, dir); got.Credential != other.Credential || got.Allows(CapDotfiles) {
		t.Fatalf("the new binding got the allowance: %+v", got)
	}
	h.set(func(h *fakeHub) { h.onAnnounce = func() { _ = os.Remove(filepath.Join(dir, bindingFile)) } })
	if _, err := AllowLocalCap(context.Background(), dir, other, CapDotfiles); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("leave meanwhile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, bindingFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the removed binding came back: %v", err)
	}
}

// A busy binding lock fails allow and deny (nothing written) and is never
// held across the announce.
func TestAllowDenyLockBusy(t *testing.T) {
	shortLockWaits(t)
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	// The announce runs without the lock: another process may hold it then.
	var tookIt bool
	h.set(func(h *fakeHub) {
		h.onAnnounce = func() {
			if unlock, err := lockBinding(dir, 0, false); err == nil {
				tookIt = true
				unlock()
			}
		}
	})
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	var took bool
	h.set(func(h *fakeHub) { took, h.onAnnounce = tookIt, nil })
	if !took {
		t.Fatal("the binding lock was held across the announce")
	}
	unlock := holdBindingLock(t, dir)
	if _, err := DenyLocalCap(context.Background(), dir, CapDotfiles); !errors.Is(err, ErrBindingBusy) {
		t.Fatalf("deny with the lock held: %v", err)
	}
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("deny wrote with the lock held")
	}
	b2 := h.binding()
	dir2 := bound(t, b2)
	unlock2 := holdBindingLock(t, dir2)
	if _, err := AllowLocalCap(context.Background(), dir2, b2, CapDotfiles); !errors.Is(err, ErrBindingBusy) {
		t.Fatalf("allow with the lock held: %v", err)
	}
	if loadBound(t, dir2).Allows(CapDotfiles) {
		t.Fatal("allow wrote with the lock held")
	}
	unlock()
	unlock2()
	if res, err := DenyLocalCap(context.Background(), dir, CapDotfiles); err != nil || !res.Removed {
		t.Fatalf("deny after the lock: %+v %v", res, err)
	}
}

// deny removes the allowance locally first and then tells the parent
// best-effort: a parent that refuses or is gone does not keep it.
func TestDenyLocalCap(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	var during *Binding
	h.set(func(h *fakeHub) { h.onAnnounce = func() { during, _ = LoadBinding(dir) } })
	res, err := DenyLocalCap(context.Background(), dir, CapDotfiles)
	if err != nil || !res.Removed || res.Notified != nil {
		t.Fatalf("deny: %+v %v", res, err)
	}
	var seen *Binding
	h.set(func(h *fakeHub) { seen, h.onAnnounce = during, nil })
	if seen == nil || seen.Allows(CapDotfiles) {
		t.Fatal("the allowance was still there while the parent was told")
	}
	ann, _ := h.announced()
	if last := ann[len(ann)-1]; last != (capAnnouncement{Cap: CapDotfiles, Allowed: false}) {
		t.Fatalf("announce %+v", last)
	}
	// Nothing to remove: still announced, so a stale mirror is corrected.
	res, err = DenyLocalCap(context.Background(), dir, CapDotfiles)
	if again, _ := h.announced(); err != nil || res.Removed || len(again) != len(ann)+1 {
		t.Fatalf("deny again: %+v %v (%d announces)", res, err, len(again)-len(ann))
	}
	// An older parent, a revoked credential, a parent that is gone.
	for status, want := range map[int]error{http.StatusNotFound: ErrParentTooOld, http.StatusUnauthorized: ErrRevoked} {
		if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
			t.Fatal(err)
		}
		h.set(func(h *fakeHub) { h.capsStatus = status })
		res, err := DenyLocalCap(context.Background(), dir, CapDotfiles)
		if err != nil || !res.Removed || !errors.Is(res.Notified, want) {
			t.Fatalf("HTTP %d: %+v %v", status, res, err)
		}
		if loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatalf("HTTP %d: the allowance stayed", status)
		}
		h.set(func(h *fakeHub) { h.capsStatus = 0 })
	}
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	h.srv.Close()
	if res, err := DenyLocalCap(context.Background(), dir, CapDotfiles); err != nil || !res.Removed || res.Notified == nil {
		t.Fatalf("parent gone: %+v %v", res, err)
	}
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("the allowance stayed with the parent gone")
	}
	// No binding.
	if _, err := DenyLocalCap(context.Background(), filepath.Join(t.TempDir(), "agent"), CapDotfiles); !errors.Is(err, ErrNotBound) {
		t.Fatalf("no binding: %v", err)
	}
	if _, err := DenyLocalCap(context.Background(), dir, CapHosts); err == nil {
		t.Fatal("denied a hub cap locally")
	}
}

// allowedNow reads the file again: the running credential and an entry are
// both needed; a missing file is no, an unreadable one an error.
func TestAllowedNow(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	if ok, err := allowedNow(dir, b.Credential, CapDotfiles); ok || err != nil {
		t.Fatalf("no allowance: %v %v", ok, err)
	}
	if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
		t.Fatal(err)
	}
	if ok, err := allowedNow(dir, b.Credential, CapDotfiles); !ok || err != nil {
		t.Fatalf("allowed: %v %v", ok, err)
	}
	for _, tc := range []struct{ dir, cred, c string }{
		{"", b.Credential, CapDotfiles},
		{dir, "", CapDotfiles},
		{dir, randomID(SecretBytes), CapDotfiles}, // another credential
		{dir, b.Credential, CapHosts},
		{filepath.Join(t.TempDir(), "agent"), b.Credential, CapDotfiles},
	} {
		if ok, err := allowedNow(tc.dir, tc.cred, tc.c); ok || err != nil {
			t.Fatalf("%+v: %v %v", tc, ok, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, bindingFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := allowedNow(dir, b.Credential, CapDotfiles); ok || err == nil {
		t.Fatalf("unreadable file: %v %v", ok, err)
	}
}

// reconcileAgent is an agent of b over h with its binding folder dir.
func reconcileAgent(t *testing.T, b *Binding, dir string) (*Agent, *syncBuf) {
	t.Helper()
	buf := &syncBuf{}
	a, err := NewAgent(b, &profile.Store{Dir: t.TempDir()}, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	a.BindingDir = dir
	a.MaxBackoff = 100 * time.Millisecond
	return a, buf
}

// writeAllowance records an allowance of c with since in dir's binding (as a
// finished allow does).
func writeAllowance(t *testing.T, dir, c string, since time.Time) {
	t.Helper()
	b := loadBound(t, dir)
	b.setAllowance(c, since)
	if err := SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
}

// The reconcile narrows: an allowance recorded before the ping began is
// dropped when the parent no longer lists the cap, a fresh one (its 204 came
// after the ping began) stays, nothing is added when the parent lists a cap
// the file lacks, and the in-memory binding is never written.
func TestReconcileOnlyNarrows(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	a, buf := reconcileAgent(t, b, dir)
	start := time.Now()
	writeAllowance(t, dir, CapDotfiles, start.Add(-time.Minute))
	a.reconcileAllowances(start, AgentInfo{Caps: []string{CapDotfiles}})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("dropped although the parent lists it")
	}
	a.reconcileAllowances(start, AgentInfo{Caps: []string{CapHosts, CapInventory}})
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("kept although the parent no longer lists it")
	}
	if !strings.Contains(buf.String(), "no longer lists") || strings.Contains(buf.String(), dir) {
		t.Fatalf("log: %q", buf.String())
	}
	// fresh: allowed after the ping began
	writeAllowance(t, dir, CapDotfiles, start.Add(time.Second))
	a.reconcileAllowances(start, AgentInfo{})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("a fresh allowance was dropped")
	}
	// never widens
	b2 := loadBound(t, dir)
	b2.dropAllowance(CapDotfiles, nil)
	_ = SaveBinding(dir, b2)
	a.reconcileAllowances(time.Now(), AgentInfo{Caps: []string{CapDotfiles}})
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("the reconcile added an allowance")
	}
	if a.b.Allowed != nil {
		t.Fatalf("the in-memory binding was written: %+v", a.b.Allowed)
	}
	// without a binding folder there is nothing to narrow
	a.BindingDir = ""
	writeAllowance(t, dir, CapDotfiles, start.Add(-time.Minute))
	a.reconcileAllowances(time.Now(), AgentInfo{})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("narrowed without a binding folder")
	}
}

// What happens between the reconcile's first look and its write is
// respected: a join --force (another credential) or a leave is never undone
// or rewritten, an allow that finished meanwhile keeps its allowance, and a
// busy lock skips the round.
func TestReconcileRacesAndLock(t *testing.T) {
	h := newFakeHub(t)
	old := time.Now().Add(-time.Hour)

	// join --force meanwhile
	b := h.binding()
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, old)
	a, _ := reconcileAgent(t, b, dir)
	next := h.binding()
	next.setAllowance(CapDotfiles, old) // even an old-looking entry of the new binding is not touched
	a.reconcileHook = func(stage string) {
		if stage == "checked" {
			_ = SaveBinding(dir, next)
		}
	}
	a.reconcileAllowances(time.Now(), AgentInfo{})
	if got := loadBound(t, dir); got.Credential != next.Credential || !got.Allows(CapDotfiles) {
		t.Fatalf("join meanwhile: %+v", got)
	}

	// leave meanwhile
	b = h.binding()
	dir = bound(t, b)
	writeAllowance(t, dir, CapDotfiles, old)
	a, _ = reconcileAgent(t, b, dir)
	a.reconcileHook = func(stage string) {
		if stage == "checked" {
			_ = os.Remove(filepath.Join(dir, bindingFile))
		}
	}
	a.reconcileAllowances(time.Now(), AgentInfo{})
	if _, err := os.Stat(filepath.Join(dir, bindingFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leave meanwhile: the binding came back (%v)", err)
	}

	// allow meanwhile (its 204 after the ping began)
	b = h.binding()
	dir = bound(t, b)
	writeAllowance(t, dir, CapDotfiles, old)
	a, _ = reconcileAgent(t, b, dir)
	start := time.Now()
	a.reconcileHook = func(stage string) {
		if stage == "checked" {
			writeAllowance(t, dir, CapDotfiles, time.Now().Add(time.Second))
		}
	}
	a.reconcileAllowances(start, AgentInfo{})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("allow meanwhile: dropped")
	}

	// busy lock: the round is skipped
	shortLockWaits(t)
	b = h.binding()
	dir = bound(t, b)
	writeAllowance(t, dir, CapDotfiles, old)
	a, buf := reconcileAgent(t, b, dir)
	unlock := holdBindingLock(t, dir)
	a.reconcileAllowances(time.Now(), AgentInfo{})
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("narrowed through a busy lock")
	}
	if !strings.Contains(buf.String(), "not checked this round") {
		t.Fatalf("log: %q", buf.String())
	}
	unlock()
	a.reconcileAllowances(time.Now(), AgentInfo{})
	if loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("not narrowed after the lock was free")
	}
}

// The running agent narrows on connect and on its timer, from the ping's
// answer.
func TestReconcileOnConnectAndTimer(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	writeAllowance(t, dir, CapDotfiles, time.Now().Add(-time.Hour))
	a, _ := reconcileAgent(t, b, dir)
	a.ReconcileInterval = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, func() bool {
		b, err := LoadBinding(dir)
		return err == nil && !b.Allows(CapDotfiles)
	})
	// on the timer: the parent lists it now, a later allow is kept; then
	// the parent drops it again and the timer narrows.
	h.set(func(h *fakeHub) { h.caps = []string{CapDotfiles} })
	writeAllowance(t, dir, CapDotfiles, time.Now())
	time.Sleep(300 * time.Millisecond)
	if !loadBound(t, dir).Allows(CapDotfiles) {
		t.Fatal("dropped although the parent lists it")
	}
	h.set(func(h *fakeHub) { h.caps = nil })
	waitFor(t, func() bool {
		b, err := LoadBinding(dir)
		return err == nil && !b.Allows(CapDotfiles)
	})
	h.mu.Lock()
	pings := h.pings
	h.mu.Unlock()
	if pings < 3 {
		t.Fatalf("%d pings: the timer did not ask the parent", pings)
	}
}

// join and leave write parent.json under the binding lock: a busy lock
// leaves the file as it was and says what to do; a new join starts without
// the old binding's allowances.
func TestJoinLeaveUnderBindingLock(t *testing.T) {
	shortLockWaits(t)
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	writeAllowance(t, c.dir, CapDotfiles, time.Now())

	// leave with the lock held: nothing removed; the error says to leave
	// again and nothing about the parent (the command says whether it was
	// told)
	unlock := holdBindingLock(t, c.dir)
	err := RemoveBinding(c.dir)
	if !errors.Is(err, ErrBindingBusy) || !strings.Contains(err.Error(), "leave") || strings.Contains(err.Error(), "parent was told") {
		t.Fatalf("leave with the lock held: %v", err)
	}
	if !loadBound(t, c.dir).Allows(CapDotfiles) {
		t.Fatal("the binding changed under a held lock")
	}
	// join --force with the lock held: the file stays the old binding
	err = func() error {
		_, err := Join(context.Background(), c.dir, e.invite(t, "kid2", RoleReadWrite), "", true)
		return err
	}()
	if !errors.Is(err, ErrBindingBusy) || !strings.Contains(err.Error(), "join") {
		t.Fatalf("join with the lock held: %v", err)
	}
	if got := loadBound(t, c.dir); got.Credential != c.binding.Credential {
		t.Fatal("join wrote under a held lock")
	}
	unlock()

	// join --force: the new binding has no allowances
	nb, err := Join(context.Background(), c.dir, e.invite(t, "kid3", RoleReadWrite), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if nb.Allowed != nil || loadBound(t, c.dir).Allows(CapDotfiles) {
		t.Fatalf("the new binding kept the old allowance: %+v", loadBound(t, c.dir))
	}
	if raw, _ := os.ReadFile(filepath.Join(c.dir, bindingFile)); strings.Contains(string(raw), "allowed") {
		t.Fatalf("parent.json: %s", raw)
	}
	// leave: the binding and its allowances are gone; the lock file stays
	writeAllowance(t, c.dir, CapDotfiles, time.Now())
	if err := RemoveBinding(c.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBinding(c.dir); !errors.Is(err, ErrNotBound) {
		t.Fatalf("after leave: %v", err)
	}
	if err := RemoveBinding(c.dir); !errors.Is(err, ErrNotBound) {
		t.Fatalf("second leave: %v", err)
	}
	if err := RemoveBinding(filepath.Join(t.TempDir(), "none")); !errors.Is(err, ErrNotBound) {
		t.Fatalf("leave without a folder: %v", err)
	}
}
