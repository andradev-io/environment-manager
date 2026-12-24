package remote

// Phase F, work package F-3: the agent's report loop and the record rules
// around it (section 8 of the design note; section 12 groups 5, 7 and 13 on
// the child side). The parent is an httptest fake on 127.0.0.1:0 over pinned
// TLS that answers the report route as section 8 says (204, 400, 404, 409,
// 401 for a revoked child, 503); nothing plans for real or installs.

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// f3Hub is a fake parent: ping (with caps), poll (queued jobs), results,
// inventories and the packages report route.
type f3Hub struct {
	srv *httptest.Server

	mu        sync.Mutex
	caps      []string
	pingCode  int // 0: 200
	jobs      []Job
	results   []Result
	reports   []pkgrequest.Report
	raw       [][]byte // every report body as sent
	status    func(r pkgrequest.Report) int
	onReport  func(r pkgrequest.Report)
	inventory int
}

func newF3Hub(t *testing.T) *f3Hub {
	t.Helper()
	h := &f3Hub{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/ping", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		code, caps := h.pingCode, slices.Clone(h.caps)
		h.mu.Unlock()
		if code != 0 {
			writeJSON(w, code, errorResponse{Error: "no"})
			return
		}
		writeJSON(w, http.StatusOK, AgentInfo{Name: "kid", Role: RoleReadWrite, Caps: caps, Parent: "fake"})
	})
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		if len(h.jobs) == 0 {
			h.mu.Unlock()
			select {
			case <-r.Context().Done():
			case <-time.After(30 * time.Millisecond):
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		j := h.jobs[0]
		h.jobs = h.jobs[1:]
		h.mu.Unlock()
		j.ID = randomID(16)
		writeJSON(w, http.StatusOK, j)
	})
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		var res Result
		_ = json.NewDecoder(r.Body).Decode(&res)
		h.mu.Lock()
		h.results = append(h.results, res)
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/agent/inventory", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		h.mu.Lock()
		h.inventory++
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+PathPackagesReport, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, pkgrequest.MaxReportBytes+1))
		var rep pkgrequest.Report
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rep); err != nil || len(raw) > pkgrequest.MaxReportBytes {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		h.raw = append(h.raw, raw)
		h.reports = append(h.reports, rep)
		status, on := h.status, h.onReport
		h.mu.Unlock()
		if on != nil {
			on(rep)
		}
		code := http.StatusNoContent
		if status != nil {
			code = status(rep)
		}
		if code == http.StatusNoContent {
			w.WriteHeader(code)
			return
		}
		writeJSON(w, code, errorResponse{Error: "refused"})
	})
	h.srv = httptest.NewTLSServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *f3Hub) set(f func(h *f3Hub)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f(h)
}

func (h *f3Hub) got() ([]pkgrequest.Report, [][]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.reports), slices.Clone(h.raw)
}

func (h *f3Hub) gotResults() []Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.results)
}

// binding is a binding to this hub with a fresh credential.
func (h *f3Hub) binding(caps ...string) *Binding {
	sum := sha256.Sum256(h.srv.Certificate().Raw)
	return &Binding{Parent: "fake", Addr: h.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: randomID(SecretBytes), Name: "kid", Role: RoleReadWrite, Caps: caps, EnrolledAt: time.Now().UTC()}
}

// f3Agent is an agent of b over its hub with the agent folder dir, a fake
// planner and a short report scan.
type f3Agent struct {
	a       *Agent
	dir     string
	b       *Binding
	planner *f3Planner
	st      *PackagesState
	log     *syncBuf
}

func newF3Agent(t *testing.T, b *Binding, dir string) *f3Agent {
	t.Helper()
	buf := &syncBuf{}
	a, err := NewAgent(b, &profile.Store{Dir: t.TempDir()}, log.New(buf, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	a.BindingDir = dir
	a.MaxBackoff = 200 * time.Millisecond
	a.packagesReportEvery = 20 * time.Millisecond
	a.Privileged = false
	pl := &f3Planner{}
	a.packages = NewPackagesState(pl, nil)
	st := a.packagesState()
	t.Cleanup(st.stop)
	return &f3Agent{a: a, dir: dir, b: b, planner: pl, st: st, log: buf}
}

// run starts the agent; the returned func stops it and gives Run's error.
func (x *f3Agent) run(t *testing.T) func() error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- x.a.Run(ctx) }()
	var once sync.Once
	var err error
	stop := func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Error("the agent did not stop")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func (x *f3Agent) pass(t *testing.T) reportPass {
	t.Helper()
	return x.a.packagesReportPass(context.Background(), x.st)
}

func (x *f3Agent) records(t *testing.T) []pkgrequest.Record {
	t.Helper()
	recs, err := x.st.store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return recs
}

func (x *f3Agent) rec(t *testing.T, id string) pkgrequest.Record {
	t.Helper()
	recs := x.records(t)
	i := recordIndex(recs, id)
	if i < 0 {
		t.Fatalf("no record %s", id[:8])
	}
	return recs[i]
}

func (x *f3Agent) add(t *testing.T, recs ...pkgrequest.Record) {
	t.Helper()
	if err := x.st.store.Update(func(have []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(have, recs...), nil
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
}

func (x *f3Agent) bid() string { return pkgrequest.BindingIDOf(x.b.Credential) }

// f3Bound is a hub (whose mirror lists the packages allowance), a binding
// to it with a packages allowance and the agent.
func f3Bound(t *testing.T, caps ...string) (*f3Hub, *f3Agent) {
	t.Helper()
	h := newF3Hub(t)
	h.caps = []string{CapPackages}
	b := h.binding(caps...)
	dir := fiAgentDir(t, b)
	writeAllowance(t, dir, CapPackages, time.Now())
	return h, newF3Agent(t, b, dir)
}

// A pass sends each record of this binding above its reportedRev, oldest
// first, one per POST, as Record.Report (no time, binding id, spec or
// requester); a 204 raises reportedRev to the sent rev, and a second pass
// sends nothing. A record that changes is sent again with its new rev.
func TestF3ReportsAndReportedRev(t *testing.T) {
	h, x := f3Bound(t)
	now := time.Now()
	old, newer := f3NewID(), f3NewID()
	x.add(t, f3Rec(newer, x.bid(), pkgrequest.StateAwaitingApproval, "", now), f3Rec(old, x.bid(), pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, now.Add(-time.Hour)))
	if p := x.pass(t); p.pending || p.retry || p.running {
		t.Fatalf("pass: %+v", p)
	}
	reps, raw := h.got()
	if len(reps) != 2 || reps[0].RequestID != old || reps[1].RequestID != newer {
		t.Fatalf("reports %+v", reps)
	}
	if reps[1].Rev != 2 || reps[1].State != pkgrequest.StateAwaitingApproval || reps[1].Plan == nil || reps[1].Approved || reps[0].Rev != 3 {
		t.Fatalf("report bodies %+v", reps)
	}
	for _, b := range raw {
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(b, &keys)
		for k := range keys {
			if !slices.Contains([]string{"requestId", "rev", "state", "reason", "approved", "plan", "result"}, k) {
				t.Fatalf("a report carries %q: %s", k, b)
			}
		}
		if strings.Contains(string(b), x.bid()) || strings.Contains(string(b), "base") || strings.Contains(string(b), "admin") {
			t.Fatalf("a report carries the binding id, spec or requester: %s", b)
		}
	}
	if r := x.rec(t, newer); r.ReportedRev != 2 {
		t.Fatalf("reportedRev %d", r.ReportedRev)
	}
	x.pass(t)
	if reps, _ := h.got(); len(reps) != 2 {
		t.Fatalf("a second pass sent %d reports", len(reps)-2)
	}
	// a cancel raises the rev: sent again, with the new state
	if err := x.st.store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		i := recordIndex(recs, newer)
		recs[i].Rev++
		recs[i].State, recs[i].Reason, recs[i].FinishedAt = pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	x.pass(t)
	reps, _ = h.got()
	if len(reps) != 3 || reps[2].Rev != 3 || reps[2].State != pkgrequest.StateCancelled || reps[2].Plan == nil {
		t.Fatalf("after the cancel: %+v", reps)
	}
	if r := x.rec(t, newer); r.ReportedRev != 3 || r.PlannedRev != 2 {
		t.Fatalf("reportedRev %d plannedRev %d", r.ReportedRev, r.PlannedRev)
	}
}

// reportedRev advances only on a 204, to the rev that was sent (never past
// a rev that rose meanwhile); a 503, a 401 or a network error leaves it and
// the report is sent again later; a 400, 404 or 409 marks the record
// reportRefused and it is never sent again, even when it changes.
func TestF3ReportAnswers(t *testing.T) {
	for _, code := range []int{http.StatusServiceUnavailable, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		h, x := f3Bound(t)
		id := f3NewID()
		x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
		h.set(func(h *f3Hub) { h.status = func(pkgrequest.Report) int { return code } })
		if p := x.pass(t); !p.pending || !p.retry {
			t.Fatalf("%d: pass %+v", code, p)
		}
		if r := x.rec(t, id); r.ReportedRev != 0 || r.ReportRefused {
			t.Fatalf("%d: reportedRev %d refused %v", code, r.ReportedRev, r.ReportRefused)
		}
		h.set(func(h *f3Hub) { h.status = nil })
		x.pass(t)
		if r := x.rec(t, id); r.ReportedRev != 2 {
			t.Fatalf("%d then 204: reportedRev %d", code, r.ReportedRev)
		}
	}
	for _, code := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusConflict} {
		h, x := f3Bound(t)
		id := f3NewID()
		x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
		h.set(func(h *f3Hub) { h.status = func(pkgrequest.Report) int { return code } })
		if p := x.pass(t); p.pending || p.retry {
			t.Fatalf("%d: pass %+v", code, p)
		}
		r := x.rec(t, id)
		if !r.ReportRefused || r.ReportedRev != 0 {
			t.Fatalf("%d: refused %v reportedRev %d", code, r.ReportRefused, r.ReportedRev)
		}
		if !strings.Contains(x.log.String(), "report refused") || !strings.Contains(x.log.String(), id[:8]) {
			t.Fatalf("%d: log %q", code, x.log.String())
		}
		h.set(func(h *f3Hub) { h.status = nil })
		_ = x.a.packagesCancelOpen(pkgrequest.ReasonGrantRemoved) // a later change
		x.pass(t)
		if reps, _ := h.got(); len(reps) != 1 {
			t.Fatalf("%d: a refused record was sent again (%d reports)", code, len(reps))
		}
	}
	// a network error
	h, x := f3Bound(t)
	id := f3NewID()
	x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	h.srv.Close()
	if p := x.pass(t); !p.pending || !p.retry {
		t.Fatalf("network error: pass %+v", p)
	}
	if r := x.rec(t, id); r.ReportedRev != 0 || r.ReportRefused {
		t.Fatalf("network error: %+v", r)
	}

	// the rev rose while the report was on its way: reportedRev is the sent rev
	h, x = f3Bound(t)
	id = f3NewID()
	x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	h.set(func(h *f3Hub) {
		h.onReport = func(r pkgrequest.Report) {
			if r.Rev == 2 {
				_, _ = x.st.store.CancelOpen(pkgrequest.ReasonGrantRemoved)
			}
		}
	})
	x.pass(t)
	if r := x.rec(t, id); r.Rev != 3 || r.ReportedRev != 2 {
		t.Fatalf("rev %d reportedRev %d", r.Rev, r.ReportedRev)
	}
	x.pass(t)
	if r := x.rec(t, id); r.ReportedRev != 3 {
		t.Fatalf("the newer rev was not sent: reportedRev %d", r.ReportedRev)
	}
}

// Decision 41 and group 7's binding filter: after `join --force` to a second
// parent, the first binding's records become cancelled (binding_changed) and
// reportRefused locally, and the second parent receives no report of them;
// its own records are reported.
func TestF3ReportsOnlyTheRunningBinding(t *testing.T) {
	h1, x1 := f3Bound(t)
	now := time.Now()
	waiting, done := f3NewID(), f3NewID()
	x1.add(t, f3Rec(waiting, x1.bid(), pkgrequest.StateAwaitingApproval, "", now), f3Rec(done, x1.bid(), pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, now))
	// join --force to another parent: a new parent.json in the same folder
	h2 := newF3Hub(t)
	b2 := h2.binding()
	fiSaveBinding(t, x1.dir, b2)
	writeAllowance(t, x1.dir, CapPackages, time.Now())
	x2 := newF3Agent(t, b2, x1.dir)
	mine := f3NewID()
	x2.add(t, f3Rec(mine, x2.bid(), pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, now))
	x2.pass(t)
	reps, _ := h2.got()
	if len(reps) != 1 || reps[0].RequestID != mine {
		t.Fatalf("the new parent received %+v", reps)
	}
	for _, id := range []string{waiting, done} {
		r := x2.rec(t, id)
		if !r.ReportRefused {
			t.Fatalf("%s: not marked refused", r.State)
		}
	}
	if r := x2.rec(t, waiting); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonBindingChanged {
		t.Fatalf("the old binding's open request: %s/%s", r.State, r.Reason)
	}
	x2.pass(t)
	if reps, _ := h2.got(); len(reps) != 1 {
		t.Fatalf("a later pass sent %d", len(reps))
	}
	if reps, _ := h1.got(); len(reps) != 0 {
		t.Fatalf("the old parent received %d reports from the new agent", len(reps))
	}
}

// Group 5, agent start: a planning record becomes failed (plan_interrupted);
// a running record with a free run lock becomes failed (stopped_unknown);
// one whose run lock is held stays running; the others are untouched.
func TestF3AgentStart(t *testing.T) {
	_, x := f3Bound(t)
	now := time.Now()
	planning, waiting := f3NewID(), f3NewID()
	x.add(t, f3Rec(planning, x.bid(), pkgrequest.StatePlanning, "", now), f3Rec(waiting, x.bid(), pkgrequest.StateAwaitingApproval, "", now.Add(time.Second)))
	x.a.packagesAtStart(x.st)
	if r := x.rec(t, planning); r.State != pkgrequest.StateFailed || r.Reason != pkgrequest.ReasonPlanInterrupted || r.Rev != 2 || r.FinishedAt.IsZero() {
		t.Fatalf("planning at start: %+v", r)
	}
	if r := x.rec(t, waiting); r.State != pkgrequest.StateAwaitingApproval || r.Rev != 2 {
		t.Fatalf("awaiting at start: %s rev %d", r.State, r.Rev)
	}

	// running: with the run lock held it stays; with it free it stops
	_, y := f3Bound(t)
	held, free := f3NewID(), f3NewID()
	y.add(t, f3Rec(held, y.bid(), pkgrequest.StateRunning, "", now))
	release := holdRunLock(t, y.dir)
	stop := y.run(t)
	waitFor(t, y.st.startDone.Load)
	if r := y.rec(t, held); r.State != pkgrequest.StateRunning {
		t.Fatalf("running with a held run lock: %s/%s", r.State, r.Reason)
	}
	_ = stop()
	release()
	_, z := f3Bound(t)
	z.add(t, f3Rec(free, z.bid(), pkgrequest.StateRunning, "", now))
	z.a.packagesAtStart(z.st)
	if r := z.rec(t, free); r.State != pkgrequest.StateFailed || r.Reason != pkgrequest.ReasonStoppedUnknown {
		t.Fatalf("running with a free run lock: %s/%s", r.State, r.Reason)
	}
	// a store that does not exist is not created at start
	_, w := f3Bound(t)
	w.a.packagesAtStart(w.st)
	if _, err := os.Stat(filepath.Join(w.dir, pkgrequest.StoreLockFile)); err == nil {
		t.Fatal("the agent start made the store lock without a store")
	}
}

// Group 5, a stuck running record while the agent keeps running: the
// approving process dies after step 10 (the run lock is released without a
// result); within one scan the record becomes failed (stopped_unknown,
// approved) and the parent hears it. While the lock is held the scan's
// sweep writes nothing.
func TestF3StuckRunningStopsWithinOneScan(t *testing.T) {
	h, x := f3Bound(t)
	id := f3NewID()
	r := f3Rec(id, x.bid(), pkgrequest.StateRunning, "", time.Now())
	r.ReportedRev = r.Rev // the parent heard running already
	x.add(t, r)
	release := holdRunLock(t, x.dir)
	path := filepath.Join(x.dir, pkgrequest.StoreFile)
	before, _ := os.ReadFile(path)
	fi1, _ := os.Stat(path)
	x.run(t)
	time.Sleep(10 * x.a.packagesReportEvery) // several scans with the lock held
	after, _ := os.ReadFile(path)
	fi2, _ := os.Stat(path)
	if !bytes.Equal(before, after) || !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatal("a scan wrote the store although nothing changed")
	}
	if reps, _ := h.got(); len(reps) != 0 {
		t.Fatalf("reports while running and reported: %+v", reps)
	}
	release()
	waitFor(t, func() bool {
		reps, _ := h.got()
		return len(reps) == 1
	})
	reps, _ := h.got()
	if rep := reps[0]; rep.State != pkgrequest.StateFailed || rep.Reason != pkgrequest.ReasonStoppedUnknown || !rep.Approved || rep.Result != nil || rep.Rev != r.Rev+1 {
		t.Fatalf("stopped report %+v", rep)
	}
	waitFor(t, func() bool { return x.rec(t, id).ReportedRev == r.Rev+1 })
}

// Revocation and leave (section 3): on ErrRevoked the agent cancels open
// records (revoked); `agent leave` (RemoveBinding) cancels them (left) once
// it removed the binding and released the binding lock, and a leave that
// could not take the lock removes and cancels nothing; a running record is
// left in both cases.
func TestF3RevokedAndLeft(t *testing.T) {
	h, x := f3Bound(t)
	now := time.Now()
	waiting, running := f3NewID(), f3NewID()
	x.add(t, f3Rec(waiting, x.bid(), pkgrequest.StateAwaitingApproval, "", now), f3Rec(running, x.bid(), pkgrequest.StateRunning, "", now))
	holdRunLock(t, x.dir)
	h.set(func(h *f3Hub) { h.pingCode = http.StatusUnauthorized })
	stop := x.run(t)
	waitFor(t, func() bool { return x.rec(t, waiting).State != pkgrequest.StateAwaitingApproval })
	if err := stop(); err != ErrRevoked {
		t.Fatalf("Run: %v", err)
	}
	if r := x.rec(t, waiting); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonRevoked {
		t.Fatalf("revoked: %s/%s", r.State, r.Reason)
	}
	if r := x.rec(t, running); r.State != pkgrequest.StateRunning {
		t.Fatalf("a running record was stopped: %s", r.State)
	}

	_, y := f3Bound(t)
	waiting2, running2 := f3NewID(), f3NewID()
	y.add(t, f3Rec(waiting2, y.bid(), pkgrequest.StateAwaitingApproval, "", now), f3Rec(running2, y.bid(), pkgrequest.StateRunning, "", now))
	holdRunLock(t, y.dir)
	// with the binding lock held elsewhere, the binding stays and so do its
	// requests: a machine still bound keeps what its parent asked
	shortLockWaits(t)
	unlock := holdBindingLock(t, y.dir)
	before := fiStoreBytes(t, y.dir)
	if err := RemoveBinding(y.dir); !errors.Is(err, ErrBindingBusy) {
		t.Fatalf("RemoveBinding with the lock held: %v", err)
	}
	if !bytes.Equal(fiStoreBytes(t, y.dir), before) {
		t.Fatal("a leave that removed nothing changed the requests")
	}
	unlock()
	if err := RemoveBinding(y.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBinding(y.dir); err != ErrNotBound {
		t.Fatalf("the binding stayed: %v", err)
	}
	recs := y.records(t)
	if r := recs[recordIndex(recs, waiting2)]; r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonLeft {
		t.Fatalf("left: %s/%s", r.State, r.Reason)
	}
	if r := recs[recordIndex(recs, running2)]; r.State != pkgrequest.StateRunning {
		t.Fatalf("leave stopped a running record: %s", r.State)
	}

	// a join right after the leave, before its cancel: the new binding's
	// request is not touched, the old one ends binding_changed
	_, v := f3Bound(t)
	oldWaiting := f3NewID()
	v.add(t, f3Rec(oldWaiting, v.bid(), pkgrequest.StateAwaitingApproval, "", now))
	nb := fiBinding()
	fiSaveBinding(t, v.dir, nb)
	newWaiting := f3NewID()
	v.add(t, f3Rec(newWaiting, pkgrequest.BindingIDOf(nb.Credential), pkgrequest.StateAwaitingApproval, "", now))
	if _, err := cancelLeft(v.dir, v.bid()); err != nil {
		t.Fatal(err)
	}
	if r := v.rec(t, newWaiting); r.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("a leave's cancel closed the new binding's request: %s/%s", r.State, r.Reason)
	}
	if r := v.rec(t, oldWaiting); r.State != pkgrequest.StateCancelled || r.Reason != pkgrequest.ReasonBindingChanged {
		t.Fatalf("the old binding's request: %s/%s", r.State, r.Reason)
	}
	// a leave without a store makes none
	_, z := f3Bound(t)
	if err := RemoveBinding(z.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(z.dir, pkgrequest.StoreLockFile)); err == nil {
		t.Fatal("leave made a request store")
	}
}

// Group 13: the inventory is marked dirty only when the parent took a final
// state after a run (approved: finished, failed install_failed, interrupted
// or stopped_unknown), never after a reject, an expiry, a cancel, a changed
// plan or a plan with no step, never without the inventory grant, and never
// for a packages job's answer.
func TestF3InventoryDirtyAfterReportedRuns(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		state, reason string
		dirty         bool
	}{
		"finished after a run":  {pkgrequest.StateFinished, "", true},
		"install failed":        {pkgrequest.StateFailed, pkgrequest.ReasonInstallFailed, true},
		"interrupted":           {pkgrequest.StateFailed, pkgrequest.ReasonInterrupted, true},
		"stopped unknown":       {pkgrequest.StateFailed, pkgrequest.ReasonStoppedUnknown, true},
		"rejected":              {pkgrequest.StateRejected, "", false},
		"expired":               {pkgrequest.StateExpired, "", false},
		"cancelled":             {pkgrequest.StateCancelled, pkgrequest.ReasonByParent, false},
		"plan changed":          {pkgrequest.StatePlanChanged, "", false},
		"nothing to install":    {pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, false},
		"no-step needs person":  {pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, false},
		"no-step check failed":  {pkgrequest.StateFailed, pkgrequest.ReasonCheckFailed, false},
		"running (not final)":   {pkgrequest.StateRunning, "", false},
		"waiting (not final)":   {pkgrequest.StateAwaitingApproval, "", false},
		"plan failed (no plan)": {pkgrequest.StateFailed, pkgrequest.ReasonPlanFailed, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, x := f3Bound(t, CapInventory)
			if c.state == pkgrequest.StateRunning {
				holdRunLock(t, x.dir)
			}
			x.add(t, f3Rec(f3NewID(), x.bid(), c.state, c.reason, now))
			x.pass(t)
			if got := len(x.a.InventoryDirtyCh) == 1; got != c.dirty {
				t.Fatalf("dirty %v, want %v", got, c.dirty)
			}
		})
	}
	// a refused report marks nothing; without the inventory grant nothing
	h, x := f3Bound(t, CapInventory)
	h.set(func(h *f3Hub) { h.status = func(pkgrequest.Report) int { return http.StatusConflict } })
	x.add(t, f3Rec(f3NewID(), x.bid(), pkgrequest.StateFinished, "", now))
	x.pass(t)
	if len(x.a.InventoryDirtyCh) != 0 {
		t.Fatal("a refused report marked the inventory dirty")
	}
	_, y := f3Bound(t)
	y.add(t, f3Rec(f3NewID(), y.bid(), pkgrequest.StateFinished, "", now))
	y.pass(t)
	if len(y.a.InventoryDirtyCh) != 0 {
		t.Fatal("marked dirty without the inventory grant")
	}
	// no packages job answer marks it (markDirtyAfter)
	_, z := f3Bound(t, CapInventory)
	id := f3NewID()
	tg := z.a.target()
	for _, j := range []Job{{Op: OpPackagesOptions}, f3Request(id), f3Cancel(id)} {
		res := ExecuteJobContext(context.Background(), tg, j)
		if !res.OK {
			t.Fatalf("%s: %+v", j.Op, res)
		}
		z.a.markDirtyAfter(j, res)
	}
	if len(z.a.InventoryDirtyCh) != 0 {
		t.Fatal("a packages job's answer marked the inventory dirty")
	}
}

// The running agent end to end with a fake parent: a request job is
// answered planning, the plan is reported (awaiting_approval with the plan),
// a cancel job is answered and reported; each job leaves one log line with
// ids, states and codes only. A parent that lists the packages cap without
// the local allowance gets not_granted (a hostile hub), and nothing is
// stored.
func TestF3AgentEndToEnd(t *testing.T) {
	h, x := f3Bound(t)
	id := f3NewID()
	h.set(func(h *f3Hub) { h.jobs = append(h.jobs, f3Names(id, "secretpkg")) })
	x.run(t)
	waitFor(t, func() bool {
		reps, _ := h.got()
		return slices.ContainsFunc(reps, func(r pkgrequest.Report) bool { return r.State == pkgrequest.StateAwaitingApproval })
	})
	res := h.gotResults()
	if len(res) != 1 || !res[0].OK || res[0].Packages == nil || res[0].Packages.State != pkgrequest.StatePlanning || res[0].Packages.RequestID != id {
		t.Fatalf("results %+v", res)
	}
	reps, _ := h.got()
	last := reps[len(reps)-1]
	if last.RequestID != id || last.Plan == nil || last.Plan.PlanID != f3PlanID {
		t.Fatalf("plan report %+v", last)
	}
	h.set(func(h *f3Hub) { h.jobs = append(h.jobs, f3Cancel(id)) })
	waitFor(t, func() bool {
		reps, _ := h.got()
		return slices.ContainsFunc(reps, func(r pkgrequest.Report) bool { return r.State == pkgrequest.StateCancelled })
	})
	logs := x.log.String()
	if !strings.Contains(logs, "packages request="+id[:8]+" op=packages.request ok=true state=planning code=-") ||
		!strings.Contains(logs, "packages request="+id[:8]+" op=packages.cancel ok=true state=cancelled code=-") {
		t.Fatalf("log %q", logs)
	}
	if strings.Contains(logs, "secretpkg") || strings.Contains(logs, id) || strings.Contains(logs, x.dir) {
		t.Fatalf("the log names a package, a full id or a path: %q", logs)
	}

	// a hostile parent: it lists packages, the person here never allowed it
	h2 := newF3Hub(t)
	b2 := h2.binding()
	dir2 := fiAgentDir(t, b2)
	y := newF3Agent(t, b2, dir2)
	h2.set(func(h *f3Hub) {
		h.caps = []string{CapInventory, CapPackages}
		h.jobs = append(h.jobs, f3Request(f3NewID()), Job{Op: OpPackagesOptions})
	})
	y.run(t)
	waitFor(t, func() bool { return len(h2.gotResults()) == 2 })
	for _, r := range h2.gotResults() {
		if r.OK || r.Code != CodeNotGranted {
			t.Fatalf("hostile parent: %+v", r)
		}
	}
	if len(y.planner.calls) != 0 || fiStoreBytes(t, dir2) != nil {
		t.Fatal("a job without the allowance reached the planner or the store")
	}
}

// Group 7 on the child: the planner's error texts, which name this
// machine's home folder and an installer's path, never reach a job's answer,
// a report or the agent's log. The plan's own command lines, environment and
// notes cannot reach this package at all: pkgrequest.Plan has no field for
// them (names, ids, statuses and counts only), so that half of group 7 is the
// type's and remoteplan's (F-2), not this test's.
func TestF3NoChildTextLeaves(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h, x := f3Bound(t)
	installer := filepath.Join(home, "bin", "winget.exe")
	x.planner.plan = func(context.Context, pkgrequest.Spec) (pkgrequest.Plan, error) {
		return f3Plan(), nil
	}
	okID, badID := f3NewID(), f3NewID()
	h.set(func(h *f3Hub) {
		h.jobs = append(h.jobs, f3Request(okID), Job{Op: OpPackagesOptions})
	})
	x.planner.options = func(context.Context) (pkgrequest.Options, error) {
		return pkgrequest.Options{}, &os.PathError{Op: "open", Path: filepath.Join(home, ".envmgr.packages.yaml"), Err: os.ErrPermission}
	}
	stop := x.run(t)
	waitFor(t, func() bool {
		reps, _ := h.got()
		return len(h.gotResults()) == 2 && slices.ContainsFunc(reps, func(r pkgrequest.Report) bool { return r.State == pkgrequest.StateAwaitingApproval })
	})
	// a cancel ends it; the next request fails with a planner error naming home
	h.set(func(h *f3Hub) { h.jobs = append(h.jobs, f3Cancel(okID)) })
	waitFor(t, func() bool {
		return x.rec(t, okID).ReportedRev == x.rec(t, okID).Rev && x.rec(t, okID).State == pkgrequest.StateCancelled
	})
	x.planner.check = nil
	x.planner.plan = func(context.Context, pkgrequest.Spec) (pkgrequest.Plan, error) {
		return pkgrequest.Plan{}, &os.PathError{Op: "exec", Path: installer, Err: os.ErrNotExist}
	}
	h.set(func(h *f3Hub) { h.jobs = append(h.jobs, f3Request(badID)) })
	waitFor(t, func() bool {
		reps, _ := h.got()
		return slices.ContainsFunc(reps, func(r pkgrequest.Report) bool { return r.RequestID == badID && r.State == pkgrequest.StateFailed })
	})
	_ = stop()
	_, raw := h.got()
	results, _ := json.Marshal(h.gotResults())
	for what, text := range map[string]string{"reports": string(bytes.Join(raw, nil)), "answers": string(results), "log": x.log.String()} {
		if strings.Contains(text, home) || strings.Contains(text, filepath.ToSlash(home)) || strings.Contains(text, "AppData") || strings.Contains(text, "winget.exe") {
			t.Fatalf("the %s carry this machine's paths or command lines", what)
		}
	}
	if r := x.rec(t, badID); r.Reason != pkgrequest.ReasonPlanFailed {
		t.Fatalf("planner error: %s/%s", r.State, r.Reason)
	}
}

// A write by another process while a report is on its way (an approve, a
// reject, a deny) is not taken as seen: the store differs from the pass's
// stamp, so the next scan reports it.
func TestF3WriteDuringAReportIsSeen(t *testing.T) {
	h, x := f3Bound(t)
	id := f3NewID()
	x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	h.set(func(h *f3Hub) {
		h.onReport = func(r pkgrequest.Report) {
			if r.Rev == 2 {
				_, _ = x.st.store.CancelOpen(pkgrequest.ReasonGrantRemoved)
			}
		}
	})
	if p := x.pass(t); p.stamp == stampOf(x.st.store) {
		t.Fatal("a write made during the report was folded into the pass's stamp")
	}
	x.pass(t) // sends rev 3 and records it
	if p := x.pass(t); p.pending || p.stamp != stampOf(x.st.store) {
		t.Fatalf("an idle pass does not settle: %+v", p)
	}
}

// A 204 the store cannot record leaves the report to be sent again: an
// approval here waits for that record.
func TestF3UnrecordedAcknowledgementIsRetried(t *testing.T) {
	h, x := f3Bound(t)
	id := f3NewID()
	x.add(t, f3Rec(id, x.bid(), pkgrequest.StateAwaitingApproval, "", time.Now()))
	good, err := os.ReadFile(filepath.Join(x.st.store.Dir, pkgrequest.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	write := func(b []byte) {
		if err := os.WriteFile(filepath.Join(x.st.store.Dir, pkgrequest.StoreFile), b, 0o600); err != nil {
			t.Error(err)
		}
	}
	h.set(func(h *f3Hub) { h.onReport = func(pkgrequest.Report) { write([]byte("{not json")) } })
	if p := x.pass(t); !p.pending || !p.retry {
		t.Fatalf("pass %+v", p)
	}
	h.set(func(h *f3Hub) { h.onReport = nil })
	write(good)
	if p := x.pass(t); p.pending {
		t.Fatalf("second pass %+v", p)
	}
	if r := x.rec(t, id); r.ReportedRev != 2 {
		t.Fatalf("reportedRev %d", r.ReportedRev)
	}
}
