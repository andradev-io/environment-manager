package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Phase F, decision 27 and section 6 "Not served" (test group 9): the
// loopback admin relay (POST /admin/v1/relay, no TOTP) takes no packages op,
// so a package request has no side door around the panel's TOTP re-check on
// send. Every packages op is refused with one fixed text before anything is
// queued or delivered, whatever the hub's mirror of the packages allowance
// says; the dotfiles refusal and every other op are unchanged. Every test runs
// on temp folders with fake children; nothing plans or installs.

// fiRelayRefusalText is the loopback admin relay's answer to a packages op.
const fiRelayRefusalText = "package requests are only available from the panel"

const fiRelayRequestID = "fedcba98765432100123456789abcdef"

// fiRelayJobs are packages jobs the loopback relay must refuse: the three ops
// with valid arguments, a request by a token, a malformed request (refused
// before it is validated, not by the validation) and ops no envmgr knows.
func fiRelayJobs() []Job {
	return []Job{
		{Op: OpPackagesOptions},
		{Op: OpPackagesRequest, Args: JobArgs{RequestID: fiRelayRequestID, PackageGroups: []string{"base"}, RequestedBy: pkgrequest.RequestedByAdmin}},
		{Op: OpPackagesRequest, Args: JobArgs{RequestID: fiRelayRequestID, PackageNames: []string{"git", "ripgrep"}, RequestedBy: pkgrequest.RequestedByToken("ci")}},
		{Op: OpPackagesCancel, Args: JobArgs{RequestID: fiRelayRequestID}},
		{Op: OpPackagesRequest},
		{Op: "packages.install"},
		{Op: "packages.approve", Args: JobArgs{RequestID: fiRelayRequestID}},
	}
}

// fiAdminRelay posts job for agent to d's loopback admin relay and returns the
// status and the error text. The request ends after 2 s, so a job the hub
// wrongly queues (its timers are fired by hand) fails the test at once
// instead of hanging it.
func fiAdminRelay(t *testing.T, d *dfHub, agent string, job Job) (int, string) {
	t.Helper()
	b, err := json.Marshal(relayRequest{Agent: agent, Job: job})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/v1/relay", bytes.NewReader(b))
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("Authorization", "Bearer admin-token")
	rr := httptest.NewRecorder()
	d.h.AdminHandler("admin-token").ServeHTTP(rr, req)
	var e errorResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	return rr.Code, e.Error
}

type fiRelayAnswer struct {
	code int
	body []byte
}

// fiAdminRelayAsync runs a loopback admin relay of job for agent in the
// background (it never stops the test, so it may run in another goroutine).
func fiAdminRelayAsync(d *dfHub, agent string, job Job) <-chan fiRelayAnswer {
	out := make(chan fiRelayAnswer, 1)
	go func() {
		b, _ := json.Marshal(relayRequest{Agent: agent, Job: job})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/v1/relay", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:5555"
		req.Header.Set("Authorization", "Bearer admin-token")
		rr := httptest.NewRecorder()
		d.h.AdminHandler("admin-token").ServeHTTP(rr, req)
		out <- fiRelayAnswer{rr.Code, rr.Body.Bytes()}
	}()
	return out
}

// fiPoll plays one poll by kid through the child listener, open for wait,
// and returns the job it was handed, if any.
func fiPoll(t *testing.T, d *dfHub, wait time.Duration) (Job, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/agent/poll", nil)
	req.RemoteAddr = "127.0.0.1:5556"
	req.Header.Set("Authorization", "Bearer "+d.cred)
	rr := httptest.NewRecorder()
	d.h.PublicHandler().ServeHTTP(rr, req)
	if rr.Body.Len() == 0 {
		return Job{}, false
	}
	var j Job
	if err := json.Unmarshal(rr.Body.Bytes(), &j); err != nil {
		t.Fatalf("the poll's answer is not a job (HTTP %d)", rr.Code)
	}
	return j, true
}

// The loopback admin relay refuses every packages op with its fixed text,
// before anything is queued: no job, no timer, nothing for a poll to take,
// no event. The hub's mirror holds the packages allowance, so nothing but
// the relay's own rule refuses them.
func TestFiAdminRelayRefusesPackagesOps(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	if err := d.st.SetLocalCap(d.rec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	if caps := d.agentCaps(t); !HasCap(caps, CapPackages) || !HasCap(caps, CapDotfiles) {
		t.Fatalf("mirror: %v", caps)
	}
	d.connect()
	n0 := d.timerCount()
	for _, j := range fiRelayJobs() {
		if code, msg := fiAdminRelay(t, d, "kid", j); code != http.StatusBadRequest || msg != fiRelayRefusalText {
			t.Fatalf("%s through the admin relay: %d %q", j.Op, code, msg)
		}
	}
	// refused before any machine is looked up: an unknown or an invalid
	// machine name gets the same answer, not 404
	for _, agent := range []string{"nobody", "", "../kid"} {
		if code, msg := fiAdminRelay(t, d, agent, Job{Op: OpPackagesOptions}); code != http.StatusBadRequest || msg != fiRelayRefusalText {
			t.Fatalf("options for %q: %d %q", agent, code, msg)
		}
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 || d.timerCount() != n0 || d.inHand() != "" {
		t.Fatal("the admin relay queued a packages job")
	}
	if j, ok := fiPoll(t, d, 300*time.Millisecond); ok {
		t.Fatalf("a poll was handed %s", j.Op)
	}
	wantEvents(t, d.n, "kid", "machine.online")
	if strings.Contains(d.logs.String(), "packages") {
		t.Fatal("the hub logged a packages job")
	}
}

// Next to it the dotfiles refusal keeps its own text, and every other op is
// relayed through the loopback admin relay as before.
func TestFiAdminRelayOtherOpsUnchanged(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	if err := d.st.SetLocalCap(d.rec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	d.connect()
	for _, op := range append(slices.Clone(dotfilesOpsAll), "dotfiles.clone") {
		if code, msg := fiAdminRelay(t, d, "kid", dfJob(op)); code != http.StatusBadRequest || msg != "dotfiles operations are only available from the panel" {
			t.Fatalf("%s through the admin relay: %d %q", op, code, msg)
		}
	}
	if len(d.conn(t).queue) != 0 || d.pendingJobs() != 0 {
		t.Fatal("the admin relay queued a dotfiles job")
	}
	for _, c := range []struct {
		job Job
		ans Result
	}{
		{Job{Op: OpList}, Result{OK: true, Profiles: []string{"dev"}}},
		{Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "A", Value: ptr("1")}}, Result{OK: true}},
		{Job{Op: OpInventory}, Result{OK: true}},
	} {
		ch := fiAdminRelayAsync(d, "kid", c.job)
		pj := d.take(t)
		if pj.job.Op != c.job.Op {
			t.Fatalf("queued %s, want %s", pj.job.Op, c.job.Op)
		}
		if code := d.answer(pj.job.ID, c.ans); code != http.StatusNoContent {
			t.Fatalf("%s answer: HTTP %d", c.job.Op, code)
		}
		var a fiRelayAnswer
		select {
		case a = <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the admin relay did not return", c.job.Op)
		}
		var res Result
		if err := json.Unmarshal(a.body, &res); err != nil || a.code != http.StatusOK || !res.OK || !slices.Equal(res.Profiles, c.ans.Profiles) {
			t.Fatalf("%s through the admin relay: %d %s", c.job.Op, a.code, a.body)
		}
	}
}

// fiJobRecorder is a child that polls the hub over pinned TLS, records the op
// of every job it is handed and answers it.
type fiJobRecorder struct {
	mu  sync.Mutex
	got []string
}

func (r *fiJobRecorder) ops() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func fiRecordJobs(t *testing.T, e *hubEnv, c *child) *fiJobRecorder {
	t.Helper()
	rec := &fiJobRecorder{}
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			var job Job
			status, err := doJSON(ctx, cl, http.MethodGet, "https://"+e.rh.PublicAddr+"/v1/agent/poll", c.binding.Credential, nil, &job)
			if err != nil || status == http.StatusNoContent {
				continue
			}
			rec.mu.Lock()
			rec.got = append(rec.got, job.Op)
			rec.mu.Unlock()
			ans := Result{OK: true, Profiles: []string{}}
			if job.IsPackages() {
				ans = Result{OK: true, Packages: &pkgrequest.Answer{Options: &pkgrequest.Options{
					File:    pkgrequest.OptionsFile{Found: false},
					Catalog: pkgrequest.OptionsCatalog{ID: "builtin", Revision: 1, Names: []string{"git"}},
				}}}
			}
			_, _ = doJSON(ctx, cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+job.ID, c.binding.Credential, ans, nil)
		}
	}()
	waitFor(t, func() bool {
		st, _ := e.admin.Agents()
		return len(st) == 1 && st[0].Online
	})
	return rec
}

// Over the real listeners: with the packages allowance announced, the parent
// CLI's admin client is refused every packages op and the polling child is
// never handed one; a list still reaches it, the dotfiles text is unchanged,
// and the panel's path (Hub.Relay) still delivers a packages job, so the
// refusal is the loopback relay's own.
func TestFiAdminRelayRefusesPackagesEndToEnd(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"cap": CapPackages, "allowed": true}
	if status, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/caps", c.binding.Credential, body, nil); err != nil || status != http.StatusNoContent {
		t.Fatalf("announce: %d %v", status, err)
	}
	rec := fiRecordJobs(t, e, c)
	for _, j := range fiRelayJobs() {
		if res, err := e.admin.Relay("kid", j); err == nil || err.Error() != fiRelayRefusalText || res.OK {
			t.Fatalf("%s through the admin client: %+v %v", j.Op, res, err)
		}
	}
	if _, err := e.admin.Relay("kid", dfJob(OpDotfilesStatus)); err == nil || err.Error() != "dotfiles operations are only available from the panel" {
		t.Fatalf("dotfiles through the admin client: %v", err)
	}
	// a list is relayed as before; the queue is first in, first out, so a
	// packages job queued by a refusal would have reached the child first
	if res, err := e.admin.Relay("kid", Job{Op: OpList}); err != nil || !res.OK {
		t.Fatalf("list through the admin client: %+v %v", res, err)
	}
	if got := rec.ops(); !slices.Equal(got, []string{OpList}) {
		t.Fatalf("the child was handed %v, want only the list", got)
	}
	// the panel's path is not the loopback relay: it still delivers
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = e.rh.Hub.Relay(ctx, "kid", Job{Op: OpPackagesOptions})
	if got := rec.ops(); !slices.Equal(got, []string{OpList, OpPackagesOptions}) {
		t.Fatalf("after Hub.Relay the child was handed %v", got)
	}
}
