package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Helpers of the F-4 tests (the hub side of package requests): a dfHub
// (hub_dotfiles_test.go) with fake timers and a fake clock, whose child is
// played by hand: the tests take its jobs off the queue (take), answer them
// (answer) and post its reports (pkgReport). Nothing plans or installs.

// f4Sentinel is child text that must never reach a log, an event, the API
// view or the mirror file.
const f4Sentinel = "F4-CHILD-TEXT /home/alice/secret.txt https://evil.invalid/x"

// f4PlanID is a valid plan id.
const f4PlanID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// newPkgHub is a dfHub whose machine kid has allowed packages (the hub's
// mirror holds CapPackages) and is connected.
func newPkgHub(t *testing.T, o dfOpts) *dfHub {
	t.Helper()
	d := newDotfilesHub(t, o)
	if err := d.st.SetLocalCap(d.rec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	d.connect()
	return d
}

// pkgQueued starts a relay of the packages job job through relayJob (the
// path Relay and the request methods share; packages.request is refused by
// Relay itself) and waits until its queue wait is armed.
func (d *dfHub) pkgQueued(t *testing.T, ctx context.Context, job Job) (<-chan dfRelayed, *fakeTimer, int) {
	t.Helper()
	n0 := d.timerCount()
	out := make(chan dfRelayed, 1)
	go func() {
		res, _, err := d.h.relayJob(ctx, "kid", job)
		out <- dfRelayed{res, err}
	}()
	tm, i := d.waitTimer(t, n0, dotfilesQueueWait)
	return out, tm, i
}

// f4Ctx bounds a call the test expects to return at once (a refusal, or an
// answer already given): if the code under test stopped refusing, the call
// fails after a few seconds instead of hanging until go test's timeout.
func f4Ctx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// pkgBusyNow fails unless a relay of the packages job job is refused at once
// as busy with a dotfiles job.
func (d *dfHub) pkgBusyNow(t *testing.T, job Job) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := d.h.relayJob(ctx, "kid", job); !errors.Is(err, ErrDotfilesBusy) || !errors.Is(err, ErrAgentBusy) {
		t.Fatalf("%s while a dotfiles job is in hand: %v, want ErrDotfilesBusy", job.Op, err)
	}
}

// pkgOKAnswer is a valid OK answer of kid to job.
func pkgOKAnswer(job Job) Result {
	switch job.Op {
	case OpPackagesOptions:
		return Result{OK: true, Packages: &pkgrequest.Answer{Options: &pkgrequest.Options{
			File:    pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 2}}},
			Catalog: pkgrequest.OptionsCatalog{ID: "builtin", Revision: 3, Names: []string{"git", "ripgrep"}},
		}}}
	case OpPackagesCancel:
		return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: job.Args.RequestID, State: pkgrequest.StateCancelled}}
	}
	return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: job.Args.RequestID, State: pkgrequest.StatePlanning}}
}

// sendAsync runs SendPackagesRequest for kid in the background.
type sentRequest struct {
	view PackagesRequest
	res  Result
	err  error
}

func (d *dfHub) sendAsync(ctx context.Context, spec pkgrequest.Spec) <-chan sentRequest {
	out := make(chan sentRequest, 1)
	go func() {
		v, res, err := d.h.SendPackagesRequest(ctx, "kid", spec, nil)
		out <- sentRequest{v, res, err}
	}()
	return out
}

func gotSent(t *testing.T, ch <-chan sentRequest) sentRequest {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("the send did not return")
	}
	return sentRequest{}
}

// groups is a spec of groups.
func groups(g ...string) pkgrequest.Spec { return pkgrequest.Spec{Groups: g} }

// sendAnswered sends a request of spec to kid, hands it over and answers it
// with the answer ans makes from the job; it returns the send's outcome and
// the job.
func (d *dfHub) sendAnswered(t *testing.T, spec pkgrequest.Spec, ans func(Job) Result) (sentRequest, Job) {
	t.Helper()
	n0 := d.timerCount()
	ch := d.sendAsync(context.Background(), spec)
	d.waitTimer(t, n0, dotfilesQueueWait)
	pj := d.take(t)
	if code := d.answer(pj.job.ID, ans(pj.job)); code != http.StatusNoContent {
		t.Fatalf("answer: HTTP %d", code)
	}
	return gotSent(t, ch), pj.job
}

// sendPlanning sends a request of spec that kid takes (planning) and returns
// its id.
func (d *dfHub) sendPlanning(t *testing.T, spec pkgrequest.Spec) string {
	t.Helper()
	s, job := d.sendAnswered(t, spec, pkgOKAnswer)
	if s.err != nil || s.view.State != pkgrequest.StatePlanning {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	return job.Args.RequestID
}

// pkgReport posts rep as kid's report and returns the HTTP status.
func (d *dfHub) pkgReport(rep any) int {
	return d.pkgReportWith(d.cred, rep).Code
}

func (d *dfHub) pkgReportWith(cred string, rep any) *httptest.ResponseRecorder {
	var body []byte
	switch v := rep.(type) {
	case []byte:
		body = v
	case string:
		body = []byte(v)
	default:
		body, _ = json.Marshal(v)
	}
	req := httptest.NewRequest(http.MethodPost, PathPackagesReport, bytes.NewReader(body))
	req.RemoteAddr = "192.0.2.77:4444"
	if cred != "" {
		req.Header.Set("Authorization", "Bearer "+cred)
	}
	rr := httptest.NewRecorder()
	d.h.PublicHandler().ServeHTTP(rr, req)
	return rr
}

// f4Plan is a valid plan summary with one install item.
func f4Plan() *pkgrequest.Plan {
	return &pkgrequest.Plan{
		PlanID: f4PlanID,
		Items:  []pkgrequest.PlanItem{{Name: "git", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "git"}},
		Steps:  pkgrequest.PlanSteps{Install: 1},
	}
}

// f4Result is a valid run result of exit code code.
func f4Result(code int) *pkgrequest.RunResult {
	outcome := pkgrequest.OutcomeInstalled
	if code != 0 {
		outcome = pkgrequest.OutcomeFailed
	}
	return &pkgrequest.RunResult{ExitCode: code, Items: []pkgrequest.ResultItem{{Name: "git", Outcome: outcome, Manager: "apt"}}}
}

// rep builds a report of request id.
func rep(id string, rev int64, state, reason string, approved bool, plan *pkgrequest.Plan, res *pkgrequest.RunResult) pkgrequest.Report {
	return pkgrequest.Report{RequestID: id, Rev: rev, State: state, Reason: reason, Approved: approved, Plan: plan, Result: res}
}

// mustReport posts r and fails unless it is answered want.
func (d *dfHub) mustReport(t *testing.T, r pkgrequest.Report, want int) {
	t.Helper()
	if code := d.pkgReport(r); code != want {
		t.Fatalf("report rev %d %s/%s: HTTP %d, want %d", r.Rev, r.State, r.Reason, code, want)
	}
}

// view reads request id of kid from the mirror.
func (d *dfHub) view(t *testing.T, id string) PackagesRequest {
	t.Helper()
	v, err := d.h.PackagesRequest("kid", id, nil)
	if err != nil {
		t.Fatalf("PackagesRequest: %v", err)
	}
	return v
}

// mirrorRecords reads kid's records straight from the mirror file.
func (d *dfHub) mirrorRecords(t *testing.T) []*pkgRecord {
	t.Helper()
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	if pm := m.Machines["kid"]; pm != nil {
		return pm.Records
	}
	return nil
}

// mirrorSends counts kid's sends in the mirror file.
func (d *dfHub) mirrorSends(t *testing.T) int {
	t.Helper()
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	if pm := m.Machines["kid"]; pm != nil {
		return len(pm.Sends)
	}
	return 0
}

// pkgEventsOf lists kid's packages.* events as "event:state".
func pkgEventsOf(n *captureNotifier) []string {
	var out []string
	for _, ev := range n.all() {
		if strings.HasPrefix(ev.event, "packages.") {
			out = append(out, ev.event+":"+ev.fields["state"])
		}
	}
	return out
}

func wantPkgEvents(t *testing.T, n *captureNotifier, want ...string) {
	t.Helper()
	if got := pkgEventsOf(n); !slices.Equal(got, want) {
		t.Fatalf("packages events %v, want %v", got, want)
	}
}

// noPkgChildText fails when s reached the hub log, an event or the mirror
// file.
func (d *dfHub) noPkgChildText(t *testing.T, texts ...string) {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(d.st.Dir(), packagesMirrorFile))
	for _, s := range texts {
		if strings.Contains(d.logs.String(), s) {
			t.Fatalf("the hub log holds child text %q:\n%s", s, d.logs.String())
		}
		if bytes.Contains(b, []byte(s)) {
			t.Fatalf("the mirror holds child text %q", s)
		}
		for _, ev := range d.n.all() {
			for k, v := range ev.fields {
				if strings.Contains(v, s) {
					t.Fatalf("%s field %s holds child text", ev.event, k)
				}
			}
		}
	}
}
