package pkgrequest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
)

// Every test here works in t.TempDir() with a fake clock and a fake binding
// source: no real agent folder, binding or envmgr home is touched. Failure
// messages never print a path.

var (
	t0    = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	bindA = BindingIDOf("credential of parent A")
	bindB = BindingIDOf("credential of parent B")
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// env is a store in a temp agent folder, its clock and the binding id its
// BindingID answers ("" is no binding; err makes BindingID fail).
type env struct {
	t     *testing.T
	dir   string
	clock *fakeClock
	mu    sync.Mutex
	bid   string
	err   error
	s     *Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), clock: &fakeClock{now: t0}, bid: bindA}
	e.s = &Store{Dir: e.dir, Now: e.clock.Now, BindingID: e.bindingID}
	return e
}

func (e *env) bindingID() (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bid, e.err
}

func (e *env) setBinding(id string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.bid, e.err = id, err
}

func (e *env) file() string { return filepath.Join(e.dir, StoreFile) }

// raw is the store file's content (nil when there is none).
func (e *env) raw() []byte {
	e.t.Helper()
	b, err := os.ReadFile(e.file())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		e.t.Fatal("cannot read the store file")
	}
	return b
}

func (e *env) writeRaw(s string) {
	e.t.Helper()
	if err := os.WriteFile(e.file(), []byte(s), 0o600); err != nil {
		e.t.Fatal("cannot write the store file")
	}
}

// seed adds recs to the store through Update.
func (e *env) seed(recs ...Record) {
	e.t.Helper()
	if err := e.s.Update(func(old []Record, _ time.Time) ([]Record, error) { return append(old, recs...), nil }); err != nil {
		e.t.Fatalf("seed: %v", err)
	}
}

func (e *env) list() []Record {
	e.t.Helper()
	recs, err := e.s.List()
	if err != nil {
		e.t.Fatalf("List: %v", err)
	}
	return recs
}

func (e *env) get(n int) Record {
	e.t.Helper()
	r, err := e.s.Get(reqID(n))
	if err != nil {
		e.t.Fatalf("Get %d: %v", n, err)
	}
	return r
}

// noop runs a writer that changes nothing: only the sweep acts.
func (e *env) noop() error {
	return e.s.Update(func(recs []Record, _ time.Time) ([]Record, error) { return recs, nil })
}

// holdRunLock takes the run lock as `pending approve` does, until the
// returned release.
func (e *env) holdRunLock() func() {
	e.t.Helper()
	unlock, err := filelock.TryLock(filepath.Join(e.dir, RunLockFile))
	if err != nil {
		e.t.Fatal("cannot take the run lock") // its error names the path
	}
	e.t.Cleanup(unlock)
	return unlock
}

func reqID(n int) string { return fmt.Sprintf("%032x", n) }

func storePlan() *Plan {
	return &Plan{
		PlanID: strings.Repeat("c", 64),
		Items:  []PlanItem{{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Elevated: true, Sudo: true}},
		Steps:  PlanSteps{Install: 1, SudoValidate: true, SudoDrop: true},
	}
}

// The records of each stage, as their writers leave them.
func planningRec(n int, at time.Time) Record {
	return Record{
		ID: reqID(n), BindingID: bindA, Rev: 1, State: StatePlanning,
		Spec: Spec{Groups: []string{"base"}}, RequestedBy: RequestedByAdmin,
		ReceivedAt: at, ExpiresAt: at.Add(Expiry),
	}
}

func awaitingRec(n int, at time.Time) Record {
	r := planningRec(n, at)
	r.State, r.Rev, r.Plan, r.PlannedRev, r.PlannedAt = StateAwaitingApproval, 2, storePlan(), 2, at
	return r
}

func runningRec(n int, at time.Time) Record {
	r := awaitingRec(n, at)
	r.State, r.Rev, r.ReportedRev, r.ApprovedAt = StateRunning, 3, 2, at
	return r
}

func finalRec(n int, at time.Time, state, reason string) Record {
	r := planningRec(n, at)
	r.State, r.Reason, r.Rev, r.FinishedAt = state, reason, 2, at
	return r
}

func ofBinding(r Record, bid string) Record {
	r.BindingID = bid
	return r
}

func states(recs []Record) []string {
	var out []string
	for _, r := range recs {
		out = append(out, r.State+"/"+r.Reason)
	}
	return out
}

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, ".*.tmp"))
	if err != nil {
		t.Fatal("glob")
	}
	return m
}

// A store without a file is empty; reading it writes nothing, and a writer
// that adds nothing creates no store file. Without an agent folder nothing is
// created unless a record is written.
func TestStoreEmpty(t *testing.T) {
	e := newEnv(t)
	if recs := e.list(); len(recs) != 0 {
		t.Fatalf("a new store lists %d records", len(recs))
	}
	if _, err := e.s.Get(reqID(1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on an empty store: %v", err)
	}
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if n, err := e.s.CancelOpen(ReasonGrantRemoved); n != 0 || err != nil {
		t.Fatalf("CancelOpen on an empty store: %d %v", n, err)
	}
	if e.raw() != nil {
		t.Fatal("a writer that added nothing created the store file")
	}

	missing := filepath.Join(t.TempDir(), "agent")
	s := &Store{Dir: missing, Now: e.clock.Now, BindingID: e.bindingID}
	if recs, err := s.List(); err != nil || len(recs) != 0 {
		t.Fatalf("List without a folder: %d %v", len(recs), err)
	}
	if err := s.Update(func(r []Record, _ time.Time) ([]Record, error) { return r, nil }); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CancelOpen(ReasonLeft); n != 0 || err != nil {
		t.Fatalf("CancelOpen without a folder: %d %v", n, err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reading a store without a folder created the folder")
	}
	if err := s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, planningRec(1, t0)), nil }); err != nil {
		t.Fatal(err)
	}
	if recs, err := s.List(); err != nil || len(recs) != 1 || recs[0].ID != reqID(1) {
		t.Fatalf("after the first record: %d %v", len(recs), err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(missing); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatal("the agent folder Update made is not 0700")
		}
	}
}

// A store with no folder, no binding source or no function refuses at once
// and touches nothing.
func TestStoreMisuse(t *testing.T) {
	e := newEnv(t)
	noop := func(r []Record, _ time.Time) ([]Record, error) { return r, nil }
	if _, err := (&Store{BindingID: e.bindingID}).List(); err == nil {
		t.Fatal("List without a folder name")
	}
	if err := (&Store{BindingID: e.bindingID}).Update(noop); err == nil {
		t.Fatal("Update without a folder name")
	}
	if err := (&Store{Dir: e.dir}).Update(noop); err == nil {
		t.Fatal("Update without a binding source")
	}
	if err := e.s.Update(nil); err == nil {
		t.Fatal("Update without a function")
	}
	if _, err := (&Store{Dir: e.dir}).CancelOpen(ReasonLeft); err == nil {
		t.Fatal("CancelOpen without a binding source")
	}
	if entries, _ := os.ReadDir(e.dir); len(entries) != 0 {
		t.Fatalf("a refused call wrote %d files", len(entries))
	}
}

// Update writes the whole file atomically, 0600 (checked on Unix only), as
// version 1, oldest first, and leaves no temp file; List reads back what was
// written.
func TestStoreWritesAtomically(t *testing.T) {
	e := newEnv(t)
	later, earlier := awaitingRec(2, t0), planningRec(1, t0.Add(-time.Hour))
	e.seed(later, earlier)
	recs := e.list()
	if len(recs) != 2 || recs[0].ID != reqID(1) || recs[1].ID != reqID(2) {
		t.Fatalf("records not oldest first: %v", states(recs))
	}
	for i, want := range []Record{earlier, later} {
		got, _ := json.Marshal(recs[i])
		exp, _ := json.Marshal(want)
		if !bytes.Equal(got, exp) {
			t.Fatalf("record %d does not read back as written", i)
		}
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(e.raw(), &doc); err != nil || string(doc["version"]) != "1" || len(doc) != 2 || doc["requests"] == nil {
		t.Fatalf("the store file is not {version: 1, requests} (%d keys)", len(doc))
	}
	if left := tempFiles(t, e.dir); len(left) != 0 {
		t.Fatalf("%d temp files left", len(left))
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(e.file())
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatal("the store file is not 0600")
		}
	}
}

// A write that fails at the rename leaves the old file as it was and no
// temp file, and says so without a path.
func TestStoreFailedWriteKeepsTheOldFile(t *testing.T) {
	e := newEnv(t)
	e.seed(planningRec(1, t0))
	before := e.raw()
	broken := errors.New("simulated rename failure")
	renames := 0
	e.s.hooks = &storeHooks{rename: func(string, string) error { renames++; return broken }}
	err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, planningRec(2, t0)), nil })
	if !errors.Is(err, broken) || renames == 0 {
		t.Fatalf("Update with a failing rename: %v (%d renames)", err, renames)
	}
	if strings.Contains(err.Error(), e.dir) {
		t.Fatal("the write error names the agent folder")
	}
	if !bytes.Equal(e.raw(), before) {
		t.Fatal("a failed write changed the store file")
	}
	if left := tempFiles(t, e.dir); len(left) != 0 {
		t.Fatalf("%d temp files left after a failed write", len(left))
	}
	e.s.hooks = nil
	if recs := e.list(); len(recs) != 1 {
		t.Fatalf("%d records after a failed write", len(recs))
	}
}

// Nothing changed, nothing written: the file keeps its bytes and is not
// replaced, so a watcher of its time and size sees no change (the report
// loop's scan). A bookkeeping change is written.
func TestStoreWritesOnlyChanges(t *testing.T) {
	e := newEnv(t)
	e.seed(awaitingRec(1, t0))
	before := e.raw()
	renames := 0
	e.s.hooks = &storeHooks{rename: func(o, n string) error { renames++; return os.Rename(o, n) }}
	for range 3 {
		if err := e.noop(); err != nil {
			t.Fatal(err)
		}
	}
	if renames != 0 || !bytes.Equal(e.raw(), before) {
		t.Fatalf("an Update that changed nothing wrote the file (%d renames)", renames)
	}
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { r[0].ReportedRev = 2; return r, nil }); err != nil {
		t.Fatal(err)
	}
	if renames != 1 || e.get(1).ReportedRev != 2 {
		t.Fatalf("a bookkeeping change: %d renames", renames)
	}
}

// fn gets copies: what it changes and then refuses (an error) is not
// written, and Update returns fn's error as is.
func TestStoreFnErrorWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.seed(awaitingRec(1, t0))
	before := e.raw()
	mine := errors.New("writer refuses")
	err := e.s.Update(func(r []Record, now time.Time) ([]Record, error) {
		r[0].State, r[0].Rev, r[0].ApprovedAt = StateRunning, 3, now
		r[0].Plan.Items[0].Name = "changed"
		return r, mine
	})
	if err != mine {
		t.Fatalf("Update returned %v, want fn's error itself", err)
	}
	if !bytes.Equal(e.raw(), before) || e.get(1).Plan.Items[0].Name != "git" {
		t.Fatal("a refused change reached the store")
	}
}

// Lazy expiry at 24 hours on the fake clock, by every writer's sweep (Update
// and CancelOpen); List and Get only read, so the TUI and the tray show a
// record past ExpiresAt without changing it; a running record never expires.
func TestStoreExpiry(t *testing.T) {
	e := newEnv(t)
	e.holdRunLock()
	e.seed(planningRec(1, t0), awaitingRec(2, t0), runningRec(3, t0.Add(-72*time.Hour)))
	e.clock.Set(t0.Add(Expiry - time.Nanosecond))
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if got := states(e.list()); !slices.Equal(got, []string{"running/", "planning/", "awaiting_approval/"}) {
		t.Fatalf("before 24 hours: %v", got)
	}
	e.clock.Set(t0.Add(Expiry))
	// readers do not expire
	before := e.raw()
	if e.get(2).State != StateAwaitingApproval || !bytes.Equal(e.raw(), before) {
		t.Fatal("a reader expired a record or wrote the store")
	}
	// CancelOpen sweeps first: the expired records are expired, not cancelled
	n, err := e.s.CancelOpen(ReasonGrantRemoved)
	if err != nil || n != 0 {
		t.Fatalf("CancelOpen after the expiry: %d %v", n, err)
	}
	recs := e.list()
	if got := states(recs); !slices.Equal(got, []string{"running/", "expired/", "expired/"}) {
		t.Fatalf("at 24 hours: %v", got)
	}
	for _, r := range recs[1:] {
		if r.Rev != map[string]int64{reqID(1): 2, reqID(2): 3}[r.ID] || !r.FinishedAt.Equal(t0.Add(Expiry)) || r.Reason != "" {
			t.Fatalf("expired record: rev %d, finished %v", r.Rev, r.FinishedAt)
		}
		if err := ValidateReport(r.Report(), nil); err != nil {
			t.Fatalf("an expired record does not report: %v", err)
		}
	}
	// a running record received three days ago is still running
	if r := e.get(3); r.State != StateRunning || r.Rev != 3 {
		t.Fatalf("a running record changed: %s rev %d", r.State, r.Rev)
	}
}

// An expiry or a cancel while the person reads the review wins: the
// approval's step 10 sees the record final, and a writer that would still
// set running is refused with nothing written (test group 5).
func TestStoreExpiryOrCancelDuringTheQuestionWins(t *testing.T) {
	approve := func(e *env) (string, error) {
		seen := ""
		err := e.s.Update(func(recs []Record, now time.Time) ([]Record, error) {
			seen = recs[0].State
			recs[0].State, recs[0].Reason, recs[0].ApprovedAt = StateRunning, "", now
			recs[0].Rev++
			return recs, nil
		})
		return seen, err
	}
	e := newEnv(t)
	e.seed(awaitingRec(1, t0))
	e.clock.Set(t0.Add(Expiry + time.Minute)) // the person read for too long
	before := e.raw()
	seen, err := approve(e)
	if seen != StateExpired || !errors.Is(err, ErrInvalidChange) || !bytes.Equal(e.raw(), before) {
		t.Fatalf("approval after the expiry: saw %s, %v", seen, err)
	}
	if err := e.noop(); err != nil || e.get(1).State != StateExpired {
		t.Fatalf("the expiry was not stored: %v", err)
	}

	e = newEnv(t)
	e.seed(awaitingRec(1, t0))
	if err := e.s.Update(func(recs []Record, now time.Time) ([]Record, error) {
		closeRecord(&recs[0], StateCancelled, ReasonByParent, now)
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	before = e.raw()
	seen, err = approve(e)
	if seen != StateCancelled || !errors.Is(err, ErrInvalidChange) || !bytes.Equal(e.raw(), before) {
		t.Fatalf("approval after a cancel: saw %s, %v", seen, err)
	}
}

// The binding check: a record of another binding, or every record when there
// is no binding, becomes cancelled (binding_changed) unless it is running;
// final records stay as they are. A binding source that fails, or answers a
// malformed id, makes the writer fail with nothing written.
func TestStoreBindingCheck(t *testing.T) {
	e := newEnv(t)
	e.holdRunLock()
	e.seed(
		planningRec(1, t0),
		ofBinding(awaitingRec(2, t0), bindB),
		ofBinding(runningRec(3, t0), bindB),
		ofBinding(finalRec(4, t0, StateRejected, ""), bindB),
	)
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if got := states(e.list()); !slices.Equal(got, []string{"planning/", "cancelled/binding_changed", "running/", "rejected/"}) {
		t.Fatalf("another binding: %v", got)
	}
	if r := e.get(2); r.Rev != 3 || !r.FinishedAt.Equal(t0) {
		t.Fatalf("binding_changed: rev %d", r.Rev)
	}
	// no binding: every waiting record
	e.setBinding("", nil)
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if got := states(e.list()); !slices.Equal(got, []string{"cancelled/binding_changed", "cancelled/binding_changed", "running/", "rejected/"}) {
		t.Fatalf("no binding: %v", got)
	}

	e = newEnv(t)
	e.seed(planningRec(1, t0))
	before := e.raw()
	for name, set := range map[string]func(){
		"a failing binding source": func() { e.setBinding("", errors.New("binding unreadable")) },
		"a malformed binding id":   func() { e.setBinding("NOT-HEX", nil) },
		"the credential itself":    func() { e.setBinding(strings.Repeat("c", 64), nil) },
	} {
		set()
		called := false
		err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return r, nil })
		if err == nil || called || !bytes.Equal(e.raw(), before) {
			t.Fatalf("%s: %v (fn called %v)", name, err, called)
		}
		if _, err := e.s.CancelOpen(ReasonRevoked); err == nil || !bytes.Equal(e.raw(), before) {
			t.Fatalf("%s: CancelOpen %v", name, err)
		}
	}
}

// The run-lock probe: a running record whose run lock is free (the approving
// process ended without a result) becomes failed, stopped_unknown, approved
// still; a held lock, or a probe that cannot tell, leaves it running; no
// running record, no probe; one probe per sweep, released at once.
func TestStoreRunLockProbe(t *testing.T) {
	e := newEnv(t)
	e.seed(runningRec(1, t0), planningRec(2, t0))
	unlock := e.holdRunLock()
	before := e.raw()
	if err := e.noop(); err != nil || e.get(1).State != StateRunning || !bytes.Equal(e.raw(), before) {
		t.Fatalf("held run lock: %v, %s", err, e.get(1).State)
	}
	unlock() // the approving process died
	e.clock.Set(t0.Add(time.Minute))
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	r := e.get(1)
	if r.State != StateFailed || r.Reason != ReasonStoppedUnknown || r.Rev != 4 || !r.FinishedAt.Equal(t0.Add(time.Minute)) || !r.Report().Approved {
		t.Fatalf("free run lock: %s/%s rev %d approved %v", r.State, r.Reason, r.Rev, r.Report().Approved)
	}
	if err := ValidateReport(r.Report(), nil); err != nil {
		t.Fatalf("stopped_unknown does not report: %v", err)
	}
	if e.get(2).State != StatePlanning {
		t.Fatal("the probe changed a planning record")
	}
	// the probe released the lock at once
	if u, err := filelock.TryLock(filepath.Join(e.dir, RunLockFile)); err != nil {
		t.Fatal("the probe kept the run lock")
	} else {
		u()
	}

	// a probe that cannot tell leaves the record running; one probe for two
	// running records; no running record, no probe
	e = newEnv(t)
	probes := 0
	e.s.hooks = &storeHooks{probe: func(string) (func(), error) { probes++; return nil, errors.New("cannot open") }}
	e.seed(runningRec(1, t0), runningRec(2, t0))
	if err := e.noop(); err != nil || probes != 1 || !slices.Equal(states(e.list()), []string{"running/", "running/"}) {
		t.Fatalf("an unknown probe answer: %v, %d probes, %v", err, probes, states(e.list()))
	}
	e.s.hooks.probe = func(p string) (func(), error) { probes++; return filelock.TryLock(p) }
	if err := e.noop(); err != nil || probes != 2 || !slices.Equal(states(e.list()), []string{"failed/stopped_unknown", "failed/stopped_unknown"}) {
		t.Fatalf("two running records: %v, %d probes", err, probes)
	}
	if err := e.noop(); err != nil || probes != 2 {
		t.Fatalf("a store with no running record was probed (%d)", probes)
	}
}

// A sweep that finds a running record and a free run lock frees the
// machine's one open slot: a new request can be stored at once (test group
// 5, stuck running while the agent keeps running).
func TestStoreStoppedRunFreesTheMachine(t *testing.T) {
	e := newEnv(t)
	e.seed(runningRec(1, t0))
	open := -1
	err := e.s.Update(func(recs []Record, _ time.Time) ([]Record, error) {
		open = 0
		for _, r := range recs {
			if IsOpen(r.State) {
				open++
			}
		}
		return append(recs, planningRec(2, t0)), nil
	})
	if err != nil || open != 0 {
		t.Fatalf("the writer saw %d open records: %v", open, err)
	}
}

// The store lock: held elsewhere, a writer retries for StoreLockWait (2 s),
// then fails with ErrStoreBusy, its function never called and nothing
// written.
func TestStoreLockBusyFailsAfterTwoSeconds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seed(awaitingRec(1, t0))
	before := e.raw()
	unlock, err := filelock.TryLock(filepath.Join(e.dir, StoreLockFile))
	if err != nil {
		t.Fatal("store lock")
	}
	defer unlock()
	var wg sync.WaitGroup
	var updErr, cancelErr error
	var updTook time.Duration
	called := false
	wg.Add(2)
	go func() {
		defer wg.Done()
		start := time.Now()
		updErr = e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return nil, nil })
		updTook = time.Since(start)
	}()
	go func() {
		defer wg.Done()
		_, cancelErr = e.s.CancelOpen(ReasonGrantRemoved)
	}()
	wg.Wait()
	if !errors.Is(updErr, ErrStoreBusy) || !errors.Is(cancelErr, ErrStoreBusy) || called {
		t.Fatalf("busy store: Update %v, CancelOpen %v, fn called %v", updErr, cancelErr, called)
	}
	if updTook < StoreLockWait-100*time.Millisecond || updTook > StoreLockWait+5*time.Second {
		t.Fatalf("Update gave up after %v, want about %v", updTook, StoreLockWait)
	}
	if !bytes.Equal(e.raw(), before) {
		t.Fatal("a writer that met a busy store wrote it")
	}
	unlock()
	if err := e.noop(); err != nil {
		t.Fatalf("after the lock was released: %v", err)
	}
}

// The lock order (test group 5): BindingID runs before the store lock is
// taken, so the binding lock and the store lock are never held together;
// the store lock's holder only probes the run lock, once and without
// waiting, so it never waits for an approval that holds the run lock.
func TestStoreLockOrder(t *testing.T) {
	e := newEnv(t)
	// an approval holds the run lock for the whole test
	e.holdRunLock()
	bindingLock := filepath.Join(e.dir, "parent.lock") // the binding lock (remote's bindingLockFile)
	storeLock := filepath.Join(e.dir, StoreLockFile)
	// free reports whether nobody holds the lock at path (a lock file that
	// cannot even be opened is held by nobody)
	free := func(path string) bool {
		u, err := filelock.TryLock(path)
		if errors.Is(err, filelock.ErrBusy) {
			return false
		}
		if err == nil {
			u()
		}
		return true
	}
	var events []string
	e.s.BindingID = func() (string, error) {
		// as a real source may: read the binding under the binding lock
		unlock, err := filelock.TryLock(bindingLock)
		if err != nil {
			t.Error("the binding lock was busy")
			return "", err
		}
		defer unlock()
		if !free(storeLock) {
			t.Error("the store lock is held while the binding id is read")
		}
		events = append(events, "binding")
		return bindA, nil
	}
	probes := 0
	e.s.hooks = &storeHooks{
		locked: func() {
			if !free(bindingLock) {
				t.Error("the binding lock is held while the store lock is")
			}
			events = append(events, "locked")
		},
		probe: func(p string) (func(), error) {
			probes++
			if free(storeLock) {
				t.Error("the run lock was probed without the store lock")
			}
			if p != filepath.Join(e.dir, RunLockFile) {
				t.Error("the probe was not of the run lock")
			}
			return filelock.TryLock(p) // no wait: TryLock, never TryLockFor
		},
	}
	e.seed(runningRec(1, t0))
	if _, err := e.s.CancelOpen(ReasonGrantRemoved); err != nil {
		t.Fatal(err)
	}
	if want := []string{"binding", "locked", "binding", "locked"}; !slices.Equal(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}

	// the run lock is held: a writer's sweep does not wait for it, and the
	// running record stays
	start := time.Now()
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > StoreLockWait/2 {
		t.Fatalf("a sweep waited %v for the run lock", took)
	}
	if probes != 2 || e.get(1).State != StateRunning {
		t.Fatalf("%d probes, state %s", probes, e.get(1).State)
	}
	// the same with the store's own probe (no hook)
	e.s.hooks = nil
	start = time.Now()
	if err := e.noop(); err != nil || time.Since(start) > StoreLockWait/2 || e.get(1).State != StateRunning {
		t.Fatalf("the default probe: %v after %v", err, time.Since(start))
	}

	// a store without its folder reads the binding before its lock too
	events = nil
	e.s.Dir = filepath.Join(e.dir, "agent")
	bindingLock, storeLock = filepath.Join(e.dir, "parent.lock"), filepath.Join(e.s.Dir, StoreLockFile)
	e.s.hooks = &storeHooks{locked: func() { events = append(events, "locked") }}
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, planningRec(2, t0)), nil }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"binding", "locked"}; !slices.Equal(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
}

// Strict decode: anything but a version-1 document of the store's own keys,
// with valid records, is refused by every reader and writer, which then
// write nothing; the error carries no path and no value of the file.
func TestStoreStrictDecode(t *testing.T) {
	good := func(mut func(m map[string]any)) string {
		rec := runningRec(1, t0)
		b, _ := json.Marshal(rec)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mut(m)
		doc, _ := json.Marshal(map[string]any{"version": 1, "requests": []any{m}})
		return string(doc)
	}
	if err := json.Unmarshal([]byte(good(func(map[string]any) {})), &storeDoc{}); err != nil {
		t.Fatal("the base document is not valid")
	}
	for name, content := range map[string]string{
		"empty file":         "",
		"not JSON":           "plantedvalue",
		"an array":           "[]",
		"null":               "null",
		"a string":           `"x"`,
		"no version":         `{"requests":[]}`,
		"version 0":          `{"version":0,"requests":[]}`,
		"a string version":   `{"version":"1","requests":[]}`,
		"a fraction version": `{"version":1.5,"requests":[]}`,
		"an unknown key":     `{"version":1,"requests":[],"plantedvalue":1}`,
		"trailing data":      `{"version":1,"requests":[]} {}`,
		"trailing garbage":   `{"version":1,"requests":[]}x`,
		"requests an object": `{"version":1,"requests":{}}`,
		"a record key":       good(func(m map[string]any) { m["plantedvalue"] = true }),
		"a hub-only state":   good(func(m map[string]any) { m["state"] = StateHeld }),
		"an unknown state":   good(func(m map[string]any) { m["state"] = "plantedvalue" }),
		"a hub-only reason": good(func(m map[string]any) {
			m["state"], m["reason"] = StateCancelled, ReasonTokenRevoked
			delete(m, "approvedAt")
		}),
		"a bad id":           good(func(m map[string]any) { m["id"] = "plantedvalue" }),
		"a bad binding id":   good(func(m map[string]any) { m["bindingId"] = "plantedvalue" }),
		"no binding id":      good(func(m map[string]any) { delete(m, "bindingId") }),
		"running unapproved": good(func(m map[string]any) { delete(m, "approvedAt") }),
		"a plan, no rev":     good(func(m map[string]any) { m["plannedRev"] = 0 }),
		"a bad spec":         good(func(m map[string]any) { m["spec"] = map[string]any{"packageGroups": []string{"PLANTEDVALUE"}} }),
		"a bad requester":    good(func(m map[string]any) { m["requestedBy"] = "plantedvalue" }),
		"no receivedAt":      good(func(m map[string]any) { delete(m, "receivedAt") }),
		"rev 0":              good(func(m map[string]any) { m["rev"] = 0 }),
		"reportedRev > rev":  good(func(m map[string]any) { m["reportedRev"] = 9 }),
		"a bad plan item": good(func(m map[string]any) {
			m["plan"].(map[string]any)["items"].([]any)[0].(map[string]any)["manager"] = "plantedvalue"
		}),
		"a repeated id": func() string {
			b, _ := json.Marshal(storeDoc{Version: 1, Requests: []Record{planningRec(1, t0), finalRec(1, t0, StateExpired, "")}})
			return string(b)
		}(),
	} {
		e := newEnv(t)
		e.writeRaw(content)
		check := func(what string, err error) {
			t.Helper()
			if !errors.Is(err, ErrStoreMalformed) {
				t.Errorf("%s: %s: %v, want ErrStoreMalformed", name, what, err)
				return
			}
			if strings.Contains(err.Error(), e.dir) || strings.Contains(strings.ToLower(err.Error()), "plantedvalue") {
				t.Errorf("%s: %s: the error names the path or a value of the file", name, what)
			}
		}
		_, err := e.s.List()
		check("List", err)
		_, err = e.s.Get(reqID(1))
		check("Get", err)
		called := false
		check("Update", e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return nil, nil }))
		_, err = e.s.CancelOpen(ReasonLeft)
		check("CancelOpen", err)
		if called || string(e.raw()) != content {
			t.Errorf("%s: a malformed store was changed (fn called %v)", name, called)
		}
	}
}

// A store a newer envmgr wrote is refused with its own error by readers and
// writers, whatever else the file holds, and never changed.
func TestStoreNewerVersionRefused(t *testing.T) {
	e := newEnv(t)
	const newer = `{"version":2,"requests":[{"newField":true}],"other":{}}`
	e.writeRaw(newer)
	if _, err := e.s.List(); !errors.Is(err, ErrNewerStore) {
		t.Fatalf("List: %v", err)
	}
	if _, err := e.s.Get(reqID(1)); !errors.Is(err, ErrNewerStore) {
		t.Fatalf("Get: %v", err)
	}
	called := false
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return r, nil }); !errors.Is(err, ErrNewerStore) || called {
		t.Fatalf("Update: %v (fn called %v)", err, called)
	}
	if _, err := e.s.CancelOpen(ReasonRevoked); !errors.Is(err, ErrNewerStore) {
		t.Fatalf("CancelOpen: %v", err)
	}
	if string(e.raw()) != newer {
		t.Fatal("a newer store was changed")
	}
	if ErrNewerStore.Error() != "this request store was written by a newer envmgr" {
		t.Fatal("the newer-store text changed")
	}
}

// Retention: every open record, however old; final records that ended at
// most 30 days ago, the newest 50 of them; a final record without FinishedAt
// counts from ReceivedAt.
func TestStoreRetention(t *testing.T) {
	e := newEnv(t)
	e.holdRunLock()
	old := t0.Add(-40 * 24 * time.Hour)
	recs := []Record{runningRec(1000, old)} // a run of 40 days ago stays
	for i := range 55 {
		recs = append(recs, finalRec(i, t0.Add(-time.Duration(55-i)*time.Hour), StateCancelled, ReasonByParent))
	}
	for i := range 5 {
		recs = append(recs, finalRec(100+i, old, StateExpired, ""))
	}
	e.seed(recs...)
	got := e.list()
	if len(got) != 51 || got[0].ID != reqID(1000) {
		t.Fatalf("%d records kept, first %s", len(got), got[0].State)
	}
	for i, r := range got[1:] {
		if r.ID != reqID(i+5) { // the 5 oldest of the 55 recent ones went
			t.Fatalf("record %d is not the expected one", i+1)
		}
	}
	// 30 days later: exactly 30 days is kept, a nanosecond more is not
	e = newEnv(t)
	noFinish := finalRec(2, t0, StateRejected, "")
	noFinish.FinishedAt = time.Time{}
	e.seed(finalRec(1, t0, StateRejected, ""), noFinish, finalRec(3, t0.Add(time.Nanosecond), StateRejected, ""))
	e.clock.Set(t0.Add(FinalRetention + time.Nanosecond))
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if got := e.list(); len(got) != 1 || got[0].ID != reqID(3) {
		t.Fatalf("after 30 days: %d records", len(got))
	}
}

// CancelOpen cancels the open records that are not running with its reason
// and counts them; it never touches a running or a final record; the sweep
// runs first (another binding's record is binding_changed and not counted);
// any reason but grant_removed, revoked and left is refused, nothing written.
func TestStoreCancelOpen(t *testing.T) {
	for _, reason := range []string{ReasonGrantRemoved, ReasonRevoked, ReasonLeft} {
		e := newEnv(t)
		e.holdRunLock()
		e.seed(planningRec(1, t0), awaitingRec(2, t0), runningRec(3, t0), finalRec(4, t0, StateRejected, ""), ofBinding(planningRec(5, t0), bindB))
		e.clock.Set(t0.Add(time.Hour))
		n, err := e.s.CancelOpen(reason)
		if err != nil || n != 2 {
			t.Fatalf("%s: %d %v", reason, n, err)
		}
		want := []string{"cancelled/" + reason, "cancelled/" + reason, "running/", "rejected/", "cancelled/binding_changed"}
		if got := states(e.list()); !slices.Equal(got, want) {
			t.Fatalf("%s: %v", reason, got)
		}
		for _, id := range []int{1, 2} {
			r := e.get(id)
			if !r.FinishedAt.Equal(t0.Add(time.Hour)) || r.Rev < 2 {
				t.Fatalf("%s: record %d rev %d", reason, id, r.Rev)
			}
			if err := ValidateReport(r.Report(), nil); err != nil {
				t.Fatalf("%s: a cancelled record does not report: %v", reason, err)
			}
		}
	}
	e := newEnv(t)
	e.seed(planningRec(1, t0))
	before := e.raw()
	for _, reason := range []string{ReasonByParent, ReasonBindingChanged, "", ReasonTokenRevoked, ReasonNotAtMachine, "plantedvalue"} {
		n, err := e.s.CancelOpen(reason)
		if err == nil || n != 0 || !bytes.Equal(e.raw(), before) {
			t.Fatalf("CancelOpen(%q): %d %v", reason, n, err)
		}
		if strings.Contains(err.Error(), "plantedvalue") {
			t.Fatal("CancelOpen's error repeats its argument")
		}
	}
}

// Update refuses, with nothing written, what no writer may do (every writer
// goes through it): a move Transition refuses, a change of what a record
// reports without a higher rev, a rev going back, a changed binding, spec,
// requester or times, a changed stored plan or approval, a changed final
// record, a dropped open record, a repeated id, an invalid record.
func TestStoreRefusesInvalidChanges(t *testing.T) {
	for name, change := range map[string]func(recs []Record, now time.Time) []Record{
		"awaiting_approval to finished": func(r []Record, now time.Time) []Record {
			r[0].State, r[0].Rev, r[0].ApprovedAt = StateFinished, 3, now
			return r
		},
		"awaiting_approval back to planning": func(r []Record, _ time.Time) []Record {
			r[0].State, r[0].Rev, r[0].Plan, r[0].PlannedRev = StatePlanning, 3, nil, 0
			return r
		},
		"cancelled without a reason": func(r []Record, _ time.Time) []Record { r[0].State, r[0].Rev = StateCancelled, 3; return r },
		"a hub-only reason": func(r []Record, _ time.Time) []Record {
			r[0].State, r[0].Reason, r[0].Rev = StateCancelled, ReasonNotAtMachine, 3
			return r
		},
		"rejected, rev not raised": func(r []Record, _ time.Time) []Record { r[0].State = StateRejected; return r },
		"rev back":                 func(r []Record, _ time.Time) []Record { r[0].Rev = 1; return r },
		"reportedRev back":         func(r []Record, _ time.Time) []Record { r[0].ReportedRev = 0; return r },
		"another binding":          func(r []Record, _ time.Time) []Record { r[0].BindingID = bindB; return r },
		"another spec":             func(r []Record, _ time.Time) []Record { r[0].Spec = Spec{Names: []string{"base"}}; return r },
		"another group":            func(r []Record, _ time.Time) []Record { r[0].Spec.Groups[0] = "dev"; return r },
		"another requester":        func(r []Record, _ time.Time) []Record { r[0].RequestedBy = "token:ci"; return r },
		"a later expiry":           func(r []Record, _ time.Time) []Record { r[0].ExpiresAt = r[0].ExpiresAt.Add(time.Hour); return r },
		"another receipt time":     func(r []Record, _ time.Time) []Record { r[0].ReceivedAt = t0.Add(-time.Hour); return r },
		"another plan id": func(r []Record, _ time.Time) []Record {
			r[0].Plan.PlanID, r[0].Rev = strings.Repeat("d", 64), 3
			return r
		},
		"another plan item": func(r []Record, _ time.Time) []Record {
			r[0].Plan.Items[0].ID, r[0].Rev = "git-lfs", 3
			return r
		},
		"the plan dropped": func(r []Record, _ time.Time) []Record {
			r[0].State, r[0].Plan, r[0].PlannedRev, r[0].Rev = StateRejected, nil, 0, 3
			return r
		},
		"another plannedRev": func(r []Record, _ time.Time) []Record { r[0].PlannedRev = 1; return r },
		"another approval time": func(r []Record, _ time.Time) []Record {
			r[2].ApprovedAt, r[2].Rev = r[2].ApprovedAt.Add(time.Minute), 4
			return r
		},
		"the approval taken back": func(r []Record, _ time.Time) []Record {
			r[2].ApprovedAt, r[2].Rev = time.Time{}, 4
			return r
		},
		"running to cancelled": func(r []Record, now time.Time) []Record {
			closeRecord(&r[2], StateCancelled, ReasonByParent, now)
			return r
		},
		"a final record's rev alone": func(r []Record, _ time.Time) []Record { r[1].Rev = 9; return r },
		"a final record's end time": func(r []Record, _ time.Time) []Record {
			r[1].FinishedAt = r[1].FinishedAt.Add(time.Minute)
			return r
		},
		"the open record dropped":  func(r []Record, _ time.Time) []Record { return r[1:] },
		"every record dropped":     func([]Record, time.Time) []Record { return nil },
		"a repeated id":            func(r []Record, _ time.Time) []Record { return append(r, planningRec(1, t0)) },
		"a new record of a bad id": func(r []Record, _ time.Time) []Record { n := planningRec(9, t0); n.ID = "x"; return append(r, n) },
		"a new held record": func(r []Record, _ time.Time) []Record {
			n := planningRec(9, t0)
			n.State = StateHeld
			return append(r, n)
		},
		"a new running, unapproved": func(r []Record, _ time.Time) []Record {
			n := runningRec(9, t0)
			n.ApprovedAt = time.Time{}
			return append(r, n)
		},
		"a final record changed": func(r []Record, _ time.Time) []Record { r[1].Reason, r[1].Rev = ReasonGrantRemoved, 9; return r },
		"a final record re-opened": func(r []Record, _ time.Time) []Record {
			r[1].State, r[1].Reason, r[1].Rev = StatePlanning, "", 9
			return r
		},
	} {
		e := newEnv(t)
		e.holdRunLock() // record 3 runs throughout
		e.seed(awaitingRec(1, t0), finalRec(2, t0, StateCancelled, ReasonByParent), runningRec(3, t0))
		if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { r[0].ReportedRev = 2; return r, nil }); err != nil {
			t.Fatal(err)
		}
		before := e.raw()
		err := e.s.Update(func(recs []Record, now time.Time) ([]Record, error) { return change(recs, now), nil })
		if !errors.Is(err, ErrInvalidChange) {
			t.Errorf("%s: %v, want ErrInvalidChange", name, err)
		}
		if !bytes.Equal(e.raw(), before) {
			t.Errorf("%s: the store was written", name)
		}
	}
}

// The writers' own moves are accepted, each with its rev: the agent stores a
// request and its plan, the report loop marks what the hub took, the
// approval runs it (holding the run lock, as `pending approve` does from its
// step 3 to its end), the run ends; and every report on the way follows the
// one before as the hub checks it (ValidateReport with prev).
func TestStoreLifecycle(t *testing.T) {
	type step struct {
		name string
		fn   func(r *Record, now time.Time)
	}
	run := func(t *testing.T, steps []step, want []string) {
		t.Helper()
		e := newEnv(t)
		e.holdRunLock()
		e.seed(planningRec(1, t0))
		prev := Report{RequestID: reqID(1), State: StateRequested}
		hub := func() {
			t.Helper()
			r := e.get(1)
			if r.Rev == prev.Rev {
				return
			}
			if err := ValidateReport(r.Report(), &prev); err != nil {
				t.Fatalf("the hub refuses the report of %s: %v", r.State, err)
			}
			prev = r.Report()
		}
		hub()
		var got []string
		for _, s := range steps {
			if err := e.s.Update(func(recs []Record, now time.Time) ([]Record, error) {
				s.fn(&recs[0], now)
				return recs, nil
			}); err != nil {
				t.Fatalf("%s: %v", s.name, err)
			}
			hub()
			r := e.get(1)
			got = append(got, r.State+"/"+r.Reason)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("states %v, want %v", got, want)
		}
	}
	plan := step{"plan", func(r *Record, now time.Time) {
		r.Rev++
		r.State, r.Plan, r.PlannedRev, r.PlannedAt = StateAwaitingApproval, storePlan(), r.Rev, now
	}}
	acked := step{"reported", func(r *Record, _ time.Time) { r.ReportedRev = r.Rev }}
	approve := step{"approve", func(r *Record, now time.Time) {
		r.Rev++
		r.State, r.ApprovedAt = StateRunning, now
	}}
	end := func(state, reason string, code int) step {
		return step{"end", func(r *Record, now time.Time) {
			r.Rev++
			r.State, r.Reason, r.FinishedAt = state, reason, now
			r.Result = &RunResult{ExitCode: code, Items: []ResultItem{{Name: "git", Outcome: OutcomeInstalled, Manager: "apt", Elevated: true}}}
		}}
	}
	to := func(state, reason string) step {
		return step{state, func(r *Record, now time.Time) { closeRecord(r, state, reason, now) }}
	}
	run(t, []step{plan, acked, approve, end(StateFinished, "", 0)}, []string{"awaiting_approval/", "awaiting_approval/", "running/", "finished/"})
	run(t, []step{plan, approve, end(StateFinished, ReasonNeedsPerson, 3)}, []string{"awaiting_approval/", "running/", "finished/needs_person"})
	run(t, []step{plan, approve, end(StateFailed, ReasonInstallFailed, 1)}, []string{"awaiting_approval/", "running/", "failed/install_failed"})
	run(t, []step{plan, approve, end(StateFailed, ReasonInterrupted, 130)}, []string{"awaiting_approval/", "running/", "failed/interrupted"})
	run(t, []step{plan, to(StateRejected, "")}, []string{"awaiting_approval/", "rejected/"})
	run(t, []step{to(StateRejected, "")}, []string{"rejected/"})
	run(t, []step{plan, to(StatePlanChanged, "")}, []string{"awaiting_approval/", "plan_changed/"})
	run(t, []step{to(StateCancelled, ReasonByParent)}, []string{"cancelled/by_parent"})
	run(t, []step{plan, to(StateCancelled, ReasonByParent)}, []string{"awaiting_approval/", "cancelled/by_parent"})
	run(t, []step{to(StateFailed, ReasonPlanInterrupted)}, []string{"failed/plan_interrupted"}) // agent start
	run(t, []step{to(StateFailed, ReasonPlanTimeout)}, []string{"failed/plan_timeout"})
	run(t, []step{to(StateFailed, ReasonNeedsReview)}, []string{"failed/needs_review"})
	noStep := step{"no step", func(r *Record, now time.Time) {
		p := &Plan{PlanID: strings.Repeat("e", 64), Items: []PlanItem{{Name: "git", Status: StatusPresent}}}
		state, reason, ok := p.ZeroStepDecision()
		if !ok {
			t.Fatal("a plan with no step waits")
		}
		r.Rev++
		r.Plan, r.PlannedRev, r.PlannedAt = p, r.Rev, now
		r.State, r.Reason, r.FinishedAt = state, reason, now
	}}
	run(t, []step{noStep}, []string{"finished/nothing_to_install"})

	// The end of a run is written while the run lock is still held: once it
	// is released, the next writer's sweep finds the record running with a
	// free run lock (failed, stopped_unknown), and a later end is refused.
	e := newEnv(t)
	release := e.holdRunLock()
	e.seed(runningRec(1, t0))
	release()
	err := e.s.Update(func(recs []Record, now time.Time) ([]Record, error) {
		end(StateFinished, "", 0).fn(&recs[0], now)
		return recs, nil
	})
	if !errors.Is(err, ErrInvalidChange) {
		t.Fatalf("an end written after the run lock was released: %v", err)
	}
	if err := e.noop(); err != nil || e.get(1).Reason != ReasonStoppedUnknown {
		t.Fatalf("after the run lock was released: %v", err)
	}
}

// Get finds a record by its full id only; List returns the records as
// stored.
func TestStoreGet(t *testing.T) {
	e := newEnv(t)
	e.seed(planningRec(1, t0), awaitingRec(0xab, t0.Add(time.Second)))
	if r := e.get(0xab); r.State != StateAwaitingApproval || r.Plan == nil {
		t.Fatalf("Get: %s", r.State)
	}
	for _, id := range []string{reqID(3), reqID(0xab)[:8], reqID(0xab)[24:], "", strings.ToUpper(reqID(0xab))} {
		if _, err := e.s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get of an unknown id: %v", err)
		}
	}
}

// Writers in parallel (goroutines here, processes in use) are serialized by
// the store lock, readers in between see whole files only, and every write
// is kept.
func TestStoreConcurrentWriters(t *testing.T) {
	e := newEnv(t)
	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers+1)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				errs <- nil
				return
			default:
			}
			if _, err := e.s.List(); err != nil {
				errs <- err
				return
			}
		}
	}()
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) {
				return append(r, planningRec(i+1, t0.Add(time.Duration(i)*time.Second))), nil
			}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(done)
	if err := <-errs; err != nil {
		t.Fatalf("a writer or reader failed: %v", err)
	}
	recs := e.list()
	if len(recs) != writers {
		t.Fatalf("%d records after %d writers", len(recs), writers)
	}
	for i, r := range recs {
		if r.ID != reqID(i+1) {
			t.Fatal("the records are not oldest first")
		}
	}
}

// The store's errors are fixed texts: no path reaches a log through them.
func TestStoreErrorsCarryNoPath(t *testing.T) {
	e := newEnv(t)
	notDir := filepath.Join(e.dir, "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal("cannot write the test file")
	}
	s := &Store{Dir: notDir, BindingID: e.bindingID}
	err := s.Update(func(r []Record, _ time.Time) ([]Record, error) { return r, nil })
	if err == nil || strings.Contains(err.Error(), e.dir) {
		t.Fatal("a store in a file: no error, or an error with the path")
	}
	// (Windows reads a file below a file as missing, Unix as an error)
	if _, err := s.List(); err != nil && strings.Contains(err.Error(), e.dir) {
		t.Fatal("List of a store in a file: the error names the path")
	}
	held, lerr := filelock.TryLock(filepath.Join(e.dir, StoreLockFile))
	if lerr != nil {
		t.Fatal("store lock")
	}
	defer held()
	e.s.hooks = &storeHooks{lockWait: 10 * time.Millisecond}
	if err := e.noop(); !errors.Is(err, ErrStoreBusy) || strings.Contains(err.Error(), e.dir) {
		t.Fatal("a busy store: not ErrStoreBusy, or the error names the path")
	}
}

// The store's file names and version are the contract's (C0).
func TestStoreFileNames(t *testing.T) {
	if StoreFile != "package-requests.json" || StoreLockFile != "package-requests.lock" || RunLockFile != "package-run.lock" || StoreVersion != 1 {
		t.Fatal("store file names or version")
	}
}
