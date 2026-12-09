package remote

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The report route POST /v1/agent/packages/report (phase F, section 8; test
// groups 7 and 9, hub side, with the child played by hand).

// A report moves the record with the hub's own times; the child's are never
// read. lastHeardAt follows every accepted report.
func TestF4ReportMovesTheRecordWithHubTimes(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	sent := d.view(t, id)
	d.clock.add(time.Minute)
	body := map[string]any{
		"requestId": id, "rev": 1, "state": pkgrequest.StateAwaitingApproval,
		"approved": false, "plan": f4Plan(),
	}
	if code := d.pkgReport(body); code != http.StatusNoContent {
		t.Fatalf("report: %d", code)
	}
	v := d.view(t, id)
	now := d.clock.Now().UTC()
	if v.State != pkgrequest.StateAwaitingApproval || !v.LastHeardAt.Equal(now) || !v.UpdatedAt.Equal(now) || !v.CreatedAt.Equal(sent.CreatedAt) ||
		v.Plan == nil || v.Plan.PlanID != f4PlanID || v.Message != pkgrequest.Message(pkgrequest.StateAwaitingApproval, "") {
		t.Fatalf("view: %+v", v)
	}
	// a key the report does not have (a child time) is refused, not read
	bad := map[string]any{"requestId": id, "rev": 2, "state": pkgrequest.StateRunning, "approved": true, "plan": f4Plan(), "updatedAt": "2001-01-01T00:00:00Z"}
	if code := d.pkgReport(bad); code != http.StatusBadRequest {
		t.Fatalf("a report with a child time: %d", code)
	}
	if v := d.view(t, id); v.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("a refused report moved the record: %+v", v)
	}
}

// An exact repeat (same rev, same content) is answered 204 and changes
// nothing: no write, no event, no new lastHeardAt. The same rev with other
// content is a conflict (409).
func TestF4ReportExactRepeat(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	r1 := rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)
	d.mustReport(t, r1, http.StatusNoContent)
	mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
	before, _ := os.ReadFile(mirror)
	heard := d.view(t, id).LastHeardAt
	d.clock.add(time.Minute)
	d.mustReport(t, r1, http.StatusNoContent)
	after, _ := os.ReadFile(mirror)
	if !bytes.Equal(before, after) {
		t.Fatal("an exact repeat wrote the mirror")
	}
	if v := d.view(t, id); !v.LastHeardAt.Equal(heard) {
		t.Fatalf("an exact repeat moved lastHeardAt: %+v", v)
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")
	other := r1
	other.Plan = &pkgrequest.Plan{PlanID: strings.Repeat("e", 64), Items: f4Plan().Items, Steps: f4Plan().Steps}
	d.mustReport(t, other, http.StatusConflict)
	// an older rev is a conflict too
	d.mustReport(t, rep(id, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, r1, http.StatusConflict)
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval", "packages.approved:running")
}

// ValidateReport's refusals: an invalid report is 400, a move the state
// machine forbids is 409; neither is stored. The log names fields only.
func TestF4ReportValidation(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	// awaiting_approval without a plan: invalid
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, nil, nil), http.StatusBadRequest)
	// a reason of another state: invalid
	d.mustReport(t, rep(id, 1, pkgrequest.StatePlanning, pkgrequest.ReasonByParent, false, nil, nil), http.StatusBadRequest)
	// a hub-only state: invalid
	d.mustReport(t, rep(id, 1, pkgrequest.StateRequested, "", false, nil, nil), http.StatusBadRequest)
	if v := d.view(t, id); v.State != pkgrequest.StatePlanning {
		t.Fatalf("a refused report moved the record: %+v", v)
	}
	// a move back (awaiting_approval to planning) and a rev that does not
	// grow: conflicts
	d.mustReport(t, rep(id, 2, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 3, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusConflict)
	d.mustReport(t, rep(id, 1, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusConflict)
	if v := d.view(t, id); v.State != pkgrequest.StateAwaitingApproval {
		t.Fatalf("a refused report moved the record: %+v", v)
	}
	// bodies: not JSON, two values, a bad id
	for _, body := range []string{"nope", `{"requestId":"` + id + `","rev":1,"state":"planning"}{}`, `{"requestId":"XYZ","rev":1,"state":"planning"}`, `{}`} {
		if code := d.pkgReport(body); code != http.StatusBadRequest {
			t.Fatalf("body %q: %d", body, code)
		}
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")
	d.noPkgChildText(t, f4Sentinel)
}

// The hub hands ValidateReport what its mirror saw last, approved and plan
// included (test group 7): with a growing rev, approved going back to false
// after the mirror saw true is 400, and so is another plan id after the
// mirror stored a plan. Neither report changes the mirror or fires an event.
func TestF4ReportFollowsTheMirrorsApprovalAndPlan(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
	other := &pkgrequest.Plan{PlanID: strings.Repeat("e", 64), Items: f4Plan().Items, Steps: f4Plan().Steps}

	// a changed plan id after awaiting_approval
	id := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	before, _ := os.ReadFile(mirror)
	d.mustReport(t, rep(id, 2, pkgrequest.StateRunning, "", true, other, nil), http.StatusBadRequest)
	if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
		t.Fatal("a report with another plan id changed the mirror")
	}
	if v := d.view(t, id); v.State != pkgrequest.StateAwaitingApproval || v.Approved || v.Plan == nil || v.Plan.PlanID != f4PlanID {
		t.Fatalf("after the changed plan id: %+v", v)
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")

	// approved back to false after running (finished with needs_person may
	// be reported unapproved on its own; after an approval it may not)
	d.mustReport(t, rep(id, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusNoContent)
	before, _ = os.ReadFile(mirror)
	d.mustReport(t, rep(id, 3, pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson, false, f4Plan(), nil), http.StatusBadRequest)
	if after, _ := os.ReadFile(mirror); !bytes.Equal(before, after) {
		t.Fatal("an unapproving report changed the mirror")
	}
	if v := d.view(t, id); v.State != pkgrequest.StateRunning || !v.Approved {
		t.Fatalf("after approved went back: %+v", v)
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval", "packages.approved:running")
	if !strings.Contains(d.logs.String(), "report refused (400)") {
		t.Fatalf("log:\n%s", d.logs.String())
	}
}

// A body over pkgrequest.MaxReportBytes is refused (400) without being read
// further; one just under the limit is read.
func TestF4ReportBodyCap(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	r := rep(id, 1, pkgrequest.StatePlanning, "", false, nil, nil)
	b, _ := json.Marshal(r)
	pad := func(n int) []byte {
		out := append([]byte{}, b[:len(b)-1]...)
		out = append(out, bytes.Repeat([]byte(" "), n-len(b))...)
		return append(out, '}')
	}
	if code := d.pkgReport(pad(pkgrequest.MaxReportBytes + 1)); code != http.StatusBadRequest {
		t.Fatalf("over the cap: %d", code)
	}
	if v := d.view(t, id); v.State != pkgrequest.StatePlanning || !v.LastHeardAt.Equal(v.CreatedAt) {
		t.Fatalf("an oversized report was taken: %+v", v)
	}
	if code := d.pkgReport(pad(pkgrequest.MaxReportBytes)); code != http.StatusNoContent {
		t.Fatalf("at the cap: %d", code)
	}
}

// 404: an id the hub never issued, one issued to another machine, one issued
// to an earlier enrollment of the same name, and a held draft.
func TestF4ReportUnknownRequests(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(strings.Repeat("a", 32), 1, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusNotFound)

	// another machine's credential
	secret, _, err := d.st.CreateInvite("other", RoleReadWrite, time.Hour, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	orec, ocred, err := d.st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.SetLocalCap(orec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	r1 := rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)
	if rr := d.pkgReportWith(ocred, r1); rr.Code != http.StatusNotFound {
		t.Fatalf("another machine's report: %d", rr.Code)
	}

	// a held draft
	draft, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok1", nil)
	if err != nil {
		t.Fatal(err)
	}
	d.mustReport(t, rep(draft.ID, 1, pkgrequest.StatePlanning, "", false, nil, nil), http.StatusNotFound)
	if v := d.view(t, draft.ID); v.State != pkgrequest.StateHeld {
		t.Fatalf("draft after the report: %+v", v)
	}

	// the name enrolled again: the old enrollment's request is unknown to
	// the new one, and gone from the mirror
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	secret, _, err = d.st.CreateInvite("kid", RoleReadWrite, time.Hour, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	nrec, ncred, err := d.st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.SetLocalCap(nrec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	if rr := d.pkgReportWith(ncred, r1); rr.Code != http.StatusNotFound {
		t.Fatalf("a new enrollment's report of an old request: %d", rr.Code)
	}
	wantPkgEvents(t, d.n)
}

// A report of a request made for an earlier enrollment is not found even if
// the mirror still holds it (a revoke whose cleanup failed): the record's
// enrollment must match.
func TestF4ReportEnrollmentMustMatch(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	saved, err := os.ReadFile(filepath.Join(d.st.Dir(), packagesMirrorFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	secret, _, _ := d.st.CreateInvite("kid", RoleReadWrite, time.Hour, CapInventory)
	nrec, ncred, err := d.st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.SetLocalCap(nrec, CapPackages, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.st.Dir(), packagesMirrorFile), saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := d.pkgReportWith(ncred, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)); rr.Code != http.StatusNotFound {
		t.Fatalf("report: %d", rr.Code)
	}
	if _, err := d.h.PackagesRequest("kid", id, nil); err != ErrPackagesRequestNotFound {
		t.Fatalf("the old enrollment's record is shown: %v", err)
	}
}

// A revoked machine's report is 401; nothing is stored.
func TestF4ReportRevoked(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	if err := d.st.Revoke("kid"); err != nil {
		t.Fatal(err)
	}
	if code := d.pkgReport(rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)); code != http.StatusUnauthorized {
		t.Fatalf("revoked: %d", code)
	}
	if code := d.pkgReportWith("", rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)).Code; code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", code)
	}
	wantPkgEvents(t, d.n)
}

// The in-lock enrollment check: a machine revoked (or enrolled again under
// the same name) between withAgent's authentication and the state lock is
// refused 401, even when the mirror still holds its record (a revoke whose
// cleanup failed); nothing is stored and nothing fires. The route is called
// with the AgentRecord withAgent had accepted before the revoke.
func TestF4ReportRevokedAfterAuthentication(t *testing.T) {
	for _, again := range []bool{false, true} {
		d := newPkgHub(t, dfOpts{})
		id := d.sendPlanning(t, groups("base"))
		mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
		saved, err := os.ReadFile(mirror)
		if err != nil {
			t.Fatal(err)
		}
		stale := d.rec
		if err := d.st.Revoke("kid"); err != nil {
			t.Fatal(err)
		}
		if again {
			secret, _, _ := d.st.CreateInvite("kid", RoleReadWrite, time.Hour, CapInventory)
			if _, _, err := d.st.Enroll(secret, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(mirror, saved, 0o600); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil))
		req := httptest.NewRequest(http.MethodPost, PathPackagesReport, bytes.NewReader(body))
		rr := httptest.NewRecorder()
		d.h.packagesReport(rr, req, stale)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("enrolled again=%v: %d", again, rr.Code)
		}
		if after, err := os.ReadFile(mirror); err != nil || !bytes.Equal(after, saved) {
			t.Fatalf("enrolled again=%v: the mirror changed (%v)", again, err)
		}
		wantPkgEvents(t, d.n)
	}
}

// No cap check: a running request still reports after the grant was
// removed, up to its end, and earns its events.
func TestF4ReportAfterGrantRemoved(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 2, pkgrequest.StateRunning, "", true, f4Plan(), nil), http.StatusNoContent)
	if err := d.st.RemoveAgentCap("kid", CapPackages); err != nil {
		t.Fatal(err)
	}
	d.mustReport(t, rep(id, 3, pkgrequest.StateFinished, "", true, f4Plan(), f4Result(0)), http.StatusNoContent)
	if v := d.view(t, id); v.State != pkgrequest.StateFinished || v.Result == nil || v.Result.ExitCode != 0 {
		t.Fatalf("view: %+v", v)
	}
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval", "packages.approved:running", "packages.finished:finished")
}

// 503 with Retry-After while the state lock is held by another command;
// nothing is stored, and the same report is taken once the lock is free.
func TestF4ReportStateLockHeld(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the state lock")
	}
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	r := rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil)
	lock := filepath.Join(d.st.Dir(), lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rr := d.pkgReportWith(d.cred, r)
	_ = os.Remove(lock)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("lock held: %d %q", rr.Code, rr.Header().Get("Retry-After"))
	}
	if v := d.view(t, id); v.State != pkgrequest.StatePlanning {
		t.Fatalf("stored while the lock was held: %+v", v)
	}
	wantPkgEvents(t, d.n)
	d.mustReport(t, r, http.StatusNoContent)
	wantPkgEvents(t, d.n, "packages.requested:awaiting_approval")
}

// 503 when the mirror cannot be read; nothing is stored.
func TestF4ReportMirrorUnreadable(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, groups("base"))
	mirror := filepath.Join(d.st.Dir(), packagesMirrorFile)
	if err := os.WriteFile(mirror, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rr := d.pkgReportWith(d.cred, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, f4Plan(), nil))
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") == "" {
		t.Fatalf("unreadable mirror: %d", rr.Code)
	}
	if b, _ := os.ReadFile(mirror); string(b) != "{not json" {
		t.Fatal("the unreadable mirror was overwritten")
	}
	wantPkgEvents(t, d.n)
}

// The hub log of reports carries the request id's first 8 digits, states and
// field names, never the plan's names or the child's text.
func TestF4ReportLogsNoNames(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	id := d.sendPlanning(t, pkgrequest.Spec{Names: []string{"secretpkg"}})
	plan := &pkgrequest.Plan{PlanID: f4PlanID, Items: []pkgrequest.PlanItem{{Name: "secretpkg", Status: pkgrequest.StatusInstall, Manager: "apt", ID: "secretpkg-id"}}, Steps: pkgrequest.PlanSteps{Install: 1}}
	d.mustReport(t, rep(id, 1, pkgrequest.StateAwaitingApproval, "", false, plan, nil), http.StatusNoContent)
	d.mustReport(t, rep(id, 2, pkgrequest.StateAwaitingApproval, "", false, nil, nil), http.StatusBadRequest)
	logs := d.logs.String()
	if strings.Contains(logs, "secretpkg") || strings.Contains(logs, id) {
		t.Fatalf("the log holds a name or the full id:\n%s", logs)
	}
	if !strings.Contains(logs, id[:8]) {
		t.Fatalf("the log does not name the request:\n%s", logs)
	}

}
