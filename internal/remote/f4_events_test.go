package remote

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The packages.* events (phase F, section 8; test group 8): exact sequences,
// once per record, payload keys, and the records and ops that fire nothing.

// f4Step is one report of a sequence: state, reason, approved; the plan and
// result follow from them.
type f4Step struct {
	state, reason string
	approved      bool
}

func (s f4Step) report(id string, rev int64) pkgrequest.Report {
	r := rep(id, rev, s.state, s.reason, s.approved, nil, nil)
	// A record keeps its plan once stored, and the hub refuses a later
	// report without it but for an expiry or a cancel; a rejected or
	// plan_changed report carries it (a reject while planning has none to
	// keep, and carries one the hub has not seen, which it takes).
	if s.state == pkgrequest.StateAwaitingApproval || s.state == pkgrequest.StateRunning || s.approved ||
		s.state == pkgrequest.StateRejected || s.state == pkgrequest.StatePlanChanged {
		r.Plan = f4Plan()
	}
	if s.approved && pkgrequest.IsFinal(s.state) && s.reason != pkgrequest.ReasonStoppedUnknown {
		code := 0
		switch {
		case s.reason == pkgrequest.ReasonNeedsPerson:
			code = 3
		case s.reason == pkgrequest.ReasonInstallFailed:
			code = 1
		case s.reason == pkgrequest.ReasonInterrupted:
			code = 130
		}
		r.Result = f4Result(code)
	}
	return r
}

func TestF4EventSequences(t *testing.T) {
	aa := f4Step{pkgrequest.StateAwaitingApproval, "", false}
	run := f4Step{pkgrequest.StateRunning, "", true}
	for _, c := range []struct {
		name  string
		steps []f4Step
		want  []string
	}{
		{"approve and finish", []f4Step{aa, run, {pkgrequest.StateFinished, "", true}},
			[]string{"packages.requested:awaiting_approval", "packages.approved:running", "packages.finished:finished"}},
		{"approve and fail", []f4Step{aa, run, {pkgrequest.StateFailed, pkgrequest.ReasonInstallFailed, true}},
			[]string{"packages.requested:awaiting_approval", "packages.approved:running", "packages.failed:failed"}},
		{"reject", []f4Step{aa, {pkgrequest.StateRejected, "", false}},
			[]string{"packages.requested:awaiting_approval", "packages.failed:rejected"}},
		{"reject while planning", []f4Step{{pkgrequest.StateRejected, "", false}},
			[]string{"packages.failed:rejected"}},
		{"expire", []f4Step{aa, {pkgrequest.StateExpired, "", false}},
			[]string{"packages.requested:awaiting_approval", "packages.failed:expired"}},
		{"cancel", []f4Step{aa, {pkgrequest.StateCancelled, pkgrequest.ReasonByParent, false}},
			[]string{"packages.requested:awaiting_approval", "packages.failed:cancelled"}},
		{"plan_changed", []f4Step{aa, {pkgrequest.StatePlanChanged, "", false}},
			[]string{"packages.requested:awaiting_approval", "packages.failed:plan_changed"}},
		{"nothing_to_install", []f4Step{{pkgrequest.StateFinished, pkgrequest.ReasonNothingToInstall, false}},
			[]string{"packages.finished:finished"}},
		{"no-step needs_person", []f4Step{{pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, false}},
			[]string{"packages.finished:finished"}},
		{"planning failed", []f4Step{{pkgrequest.StateFailed, pkgrequest.ReasonPlanFailed, false}},
			[]string{"packages.failed:failed"}},
		{"jump to finished", []f4Step{aa, {pkgrequest.StateFinished, "", true}},
			[]string{"packages.requested:awaiting_approval", "packages.approved:finished", "packages.finished:finished"}},
		{"stopped_unknown", []f4Step{aa, run, {pkgrequest.StateFailed, pkgrequest.ReasonStoppedUnknown, true}},
			[]string{"packages.requested:awaiting_approval", "packages.approved:running", "packages.failed:failed"}},
		{"approved needs_person", []f4Step{aa, run, {pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, true}},
			[]string{"packages.requested:awaiting_approval", "packages.approved:running", "packages.finished:finished"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newPkgHub(t, dfOpts{})
			id := d.sendPlanning(t, groups("base"))
			wantPkgEvents(t, d.n)
			for i, s := range c.steps {
				r := s.report(id, int64(i+1))
				d.mustReport(t, r, http.StatusNoContent)
				// a duplicate emits nothing twice
				d.mustReport(t, r, http.StatusNoContent)
			}
			wantPkgEvents(t, d.n, c.want...)
			f4CheckPayloads(t, d, id)
			// a report after the end is refused and fires nothing
			last := c.steps[len(c.steps)-1].report(id, int64(len(c.steps)+1))
			d.mustReport(t, last, http.StatusConflict)
			wantPkgEvents(t, d.n, c.want...)
			f4OnlyPackagesEvents(t, d.n)
		})
	}
}

// f4CheckPayloads checks every packages.* event: keys exactly machine,
// request and state (error on failed only), the request id the hub's, the
// error the hub's fixed text.
func f4CheckPayloads(t *testing.T, d *dfHub, id string) {
	t.Helper()
	for _, ev := range d.n.all() {
		if !strings.HasPrefix(ev.event, "packages.") {
			continue
		}
		keys := []string{}
		for k := range ev.fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		want := []string{"machine", "request", "state"}
		if ev.event == "packages.failed" {
			want = []string{"error", "machine", "request", "state"}
		}
		if !slices.Equal(keys, want) {
			t.Fatalf("%s keys %v, want %v", ev.event, keys, want)
		}
		if ev.fields["machine"] != "kid" || ev.fields["request"] != id || !pkgrequest.IsState(ev.fields["state"]) {
			t.Fatalf("%s fields %v", ev.event, ev.fields)
		}
		if ev.event == "packages.failed" {
			v := d.view(t, id)
			if ev.fields["error"] != pkgrequest.Message(v.State, v.Reason) {
				t.Fatalf("error %q, want the fixed text", ev.fields["error"])
			}
		}
	}
}

// f4OnlyPackagesEvents fails on any event but machine.online and packages.*.
func f4OnlyPackagesEvents(t *testing.T, n *captureNotifier) {
	t.Helper()
	for _, ev := range n.all() {
		if ev.event != "machine.online" && !strings.HasPrefix(ev.event, "packages.") {
			t.Fatalf("a packages request fired %s %v", ev.event, ev.fields)
		}
	}
}

// Held, requested and hub-final records fire nothing: a draft created,
// expired, cancelled and its token gone; a request in relay; a refusal; a
// not_at_machine closing.
func TestF4QuietRecords(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	a, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", a.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok2", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.h.PackagesRequests("kid", func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok3", nil); err != nil {
		t.Fatal(err)
	}
	d.clock.add(pkgrequest.Expiry)
	if _, err := d.h.PackagesRequests("kid", nil); err != nil {
		t.Fatal(err)
	}
	// a request in relay, then refused
	d.sendAnswered(t, groups("base"), func(Job) Result { return Result{Code: CodeNeedsReview} })
	// an answered request, then its not_at_machine closing
	id := d.sendPlanning(t, groups("base"))
	cch := make(chan sentRequest, 1)
	go func() {
		v, res, err := d.h.CancelPackagesRequest(f4Ctx(t), "kid", id, nil)
		cch <- sentRequest{v, res, err}
	}()
	pj := d.take(t)
	d.answer(pj.job.ID, Result{Code: CodeUnknownRequest})
	if c := gotSent(t, cch); c.view.Reason != pkgrequest.ReasonNotAtMachine {
		t.Fatalf("cancel: %+v", c.view)
	}
	wantPkgEvents(t, d.n)
	wantEvents(t, d.n, "kid", "machine.online")
}

// No packages op fires operation.failed, profile.changed, hosts.changed or
// dotfiles.changed: not on an OK answer, a refusal, an invalid answer or a
// timeout.
func TestF4PackagesOpsFireNoOtherEvent(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	for _, op := range []string{OpPackagesOptions, OpPackagesCancel} {
		job := pkgJob(op)
		d.roundTrip(t, job, pkgOKAnswer(job))
		d.roundTrip(t, job, Result{Code: CodePackagesUnavailable, Error: f4Sentinel})
		d.roundTrip(t, job, Result{OK: true, Error: f4Sentinel})
		ch, _, qi := d.pkgQueued(t, context.Background(), job)
		d.take(t)
		run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(op))
		d.ft.fire(run)
		got(t, ch)
	}
	// a refusal (the record goes), then an invalid answer (it stays,
	// unconfirmed)
	d.sendAnswered(t, groups("base"), func(Job) Result { return Result{Code: CodeRequestOpen, Error: f4Sentinel} })
	if s, _ := d.sendAnswered(t, groups("base"), func(Job) Result { return Result{OK: true} }); !errors.Is(s.err, ErrPackagesInvalidAnswer) {
		t.Fatalf("invalid answer: %v", s.err)
	}
	wantPkgEvents(t, d.n)
	wantEvents(t, d.n, "kid", "machine.online")
	d.noPkgChildText(t, f4Sentinel)
}
