package pkgrequest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const testRequestID = "0123456789abcdef0123456789abcdef"

var (
	testPlanA = strings.Repeat("a", 64)
	testPlanB = strings.Repeat("b", 64)
)

// planWith returns a valid plan summary: an apt item through sudo, a scoop
// item with its bucket, an item found present, a choco item for a person.
func planWith(id string) *Plan {
	return &Plan{
		PlanID: id,
		Items: []PlanItem{
			{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Elevated: true, Sudo: true},
			{Name: "fd", Status: StatusInstall, Manager: "scoop", ID: "fd", Bucket: "main"},
			{Name: "ripgrep", Status: StatusPresent},
			{Name: "7zip", Status: StatusNeedsPerson, Manager: "choco", ID: "7zip"},
			{Name: "jq", Status: StatusSkipped},
		},
		Steps: PlanSteps{Install: 2, SudoValidate: true, SudoDrop: true},
	}
}

// zeroStepPlan has no step: a plan nobody can approve.
func zeroStepPlan(status string) *Plan {
	return &Plan{PlanID: testPlanA, Items: []PlanItem{{Name: "git", Status: StatusPresent}, {Name: "7zip", Status: status, Manager: "choco", ID: "7zip"}}}
}

func resultWith(code int) *RunResult {
	return &RunResult{ExitCode: code, NewShell: true, Items: []ResultItem{
		{Name: "git", Outcome: OutcomeInstalled, Manager: "apt", Elevated: true},
		{Name: "fd", Outcome: OutcomeNotRun, Manager: "scoop"},
		{Name: "ripgrep", Outcome: OutcomePresent},
		{Name: "7zip", Outcome: OutcomeNeedsPerson, Manager: "choco"},
		{Name: "jq", Outcome: OutcomeSkipped},
	}}
}

// rep is a valid report for state and reason: approved when a run is
// behind them, a plan from awaiting_approval on, a result after a run that
// left one.
func rep(state, reason string) Report {
	r := Report{RequestID: testRequestID, Rev: 3, State: state, Reason: reason}
	r.Approved = afterRunOnly(state, reason)
	if state != StatePlanning {
		r.Plan = planWith(testPlanA)
	}
	if code, ok := runExitCodes[[2]string{state, reason}]; ok && r.Approved {
		r.Result = resultWith(code)
	}
	return r
}

func wantInvalid(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrReportInvalid) || errors.Is(err, ErrReportConflict) {
		t.Errorf("%s: %v, want only ErrReportInvalid (400)", what, err)
	}
}

func wantConflict(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrReportConflict) || errors.Is(err, ErrReportInvalid) {
		t.Errorf("%s: %v, want only ErrReportConflict (409)", what, err)
	}
}

// Every state with every reason it carries is a valid report on its own,
// and so are the two cases section 12 names: a report that jumps from
// awaiting_approval to finished with approved and a result, and finished
// needs_person without approval or result (a plan with no step).
func TestValidateReportAccepts(t *testing.T) {
	for _, s := range States {
		for _, reason := range ReasonsByState[s] {
			if err := ValidateReport(rep(s, reason), nil); err != nil {
				t.Errorf("%s/%q refused: %v", s, reason, err)
			}
		}
	}
	jump := rep(StateFinished, "")
	prev := rep(StateAwaitingApproval, "")
	prev.Rev = 2
	if err := ValidateReport(jump, &prev); err != nil {
		t.Errorf("awaiting_approval to finished with a result: %v", err)
	}
	noStep := Report{RequestID: testRequestID, Rev: 2, State: StateFinished, Reason: ReasonNeedsPerson, Plan: zeroStepPlan(StatusNeedsPerson)}
	if err := ValidateReport(noStep, &Report{RequestID: testRequestID, Rev: 1, State: StatePlanning}); err != nil {
		t.Errorf("finished needs_person with no step: %v", err)
	}
	for name, r := range map[string]Report{
		"a result is not required":      {RequestID: testRequestID, Rev: 4, State: StateFinished, Approved: true, Plan: planWith(testPlanA)},
		"stopped_unknown, no result":    {RequestID: testRequestID, Rev: 4, State: StateFailed, Reason: ReasonStoppedUnknown, Approved: true, Plan: planWith(testPlanA)},
		"plan_failed without a plan":    {RequestID: testRequestID, Rev: 2, State: StateFailed, Reason: ReasonPlanFailed},
		"cancelled while planning":      {RequestID: testRequestID, Rev: 2, State: StateCancelled, Reason: ReasonByParent},
		"expired while planning":        {RequestID: testRequestID, Rev: 2, State: StateExpired},
		"nothing_to_install":            {RequestID: testRequestID, Rev: 2, State: StateFinished, Reason: ReasonNothingToInstall, Plan: zeroStepPlan(StatusSkipped)},
		"check_failed":                  {RequestID: testRequestID, Rev: 2, State: StateFailed, Reason: ReasonCheckFailed, Plan: zeroStepPlan(StatusFailed)},
		"an empty plan of a final":      {RequestID: testRequestID, Rev: 2, State: StateFinished, Reason: ReasonNothingToInstall, Plan: &Plan{PlanID: testPlanA}},
		"every step of 500 items":       withSudoAptItems(MaxPlanItems),
		"a 255-byte flatpak id":         withPlanItem(PlanItem{Name: "app", Status: StatusInstall, Manager: "flatpak", ID: "org.example." + strings.Repeat("a", 243)}),
		"500 plan and 500 result items": withItems(MaxPlanItems, MaxPlanItems),
	} {
		if err := ValidateReport(r, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func withPlanItem(it PlanItem) Report {
	r := rep(StateAwaitingApproval, "")
	r.Plan.Items = []PlanItem{it}
	r.Plan.Steps = PlanSteps{}
	if it.Status == StatusInstall {
		r.Plan.Steps = PlanSteps{Install: 1, SudoValidate: it.Sudo, SudoDrop: it.Sudo}
	}
	return r
}

// withSudoAptItems is a report waiting for approval whose plan has n apt
// installs through sudo: every step a plan can have (n installs, the sudo
// validation, the refresh and the sudo drop).
func withSudoAptItems(n int) Report {
	r := rep(StateAwaitingApproval, "")
	r.Plan.Items = nil
	for i := range n {
		r.Plan.Items = append(r.Plan.Items, PlanItem{Name: fmt.Sprintf("p%d", i), Status: StatusInstall, Manager: "apt", ID: fmt.Sprintf("p%d", i), Elevated: true, Sudo: true})
	}
	r.Plan.Steps = PlanSteps{Install: n, SudoValidate: true, Refresh: true, SudoDrop: true}
	return r
}

func withItems(plan, result int) Report {
	r := rep(StateFinished, "")
	r.Plan.Items, r.Result.Items = nil, nil
	for i := range plan {
		r.Plan.Items = append(r.Plan.Items, PlanItem{Name: fmt.Sprintf("p%d", i), Status: StatusInstall, Manager: "winget", ID: fmt.Sprintf("Vendor.P%d", i)})
	}
	for i := range result {
		r.Result.Items = append(r.Result.Items, ResultItem{Name: fmt.Sprintf("p%d", i), Outcome: OutcomeInstalled, Manager: "winget"})
	}
	r.Plan.Steps = PlanSteps{Install: plan}
	return r
}

// The approved rules over every state and reason: true only where a run may
// be behind them, false never where a run is always behind them.
func TestValidateReportApprovedRules(t *testing.T) {
	approvedOK := []string{"running/", "finished/", "finished/needs_person", "failed/install_failed", "failed/interrupted", "failed/stopped_unknown"}
	mustBeApproved := []string{"running/", "finished/", "failed/install_failed", "failed/interrupted", "failed/stopped_unknown"}
	for _, s := range States {
		for _, reason := range ReasonsByState[s] {
			key := s + "/" + reason
			for _, approved := range []bool{false, true} {
				r := Report{RequestID: testRequestID, Rev: 2, State: s, Reason: reason, Approved: approved}
				if s != StatePlanning {
					r.Plan = planWith(testPlanA)
				}
				want := slices.Contains(approvedOK, key)
				if !approved {
					want = !slices.Contains(mustBeApproved, key)
				}
				err := ValidateReport(r, nil)
				if (err == nil) != want {
					t.Errorf("%s approved %v: %v, want valid %v", key, approved, err, want)
				}
				if err != nil {
					wantInvalid(t, key, err)
				}
			}
		}
	}
}

// What a report may not hold on its own (test group 7): 400, the field named,
// the value never.
func TestValidateReportRefuses(t *testing.T) {
	cases := map[string]func(r *Report){
		"no request id":       func(r *Report) { r.RequestID = "" },
		"an upper-case id":    func(r *Report) { r.RequestID = strings.ToUpper(testRequestID) },
		"a short id":          func(r *Report) { r.RequestID = testRequestID[:31] },
		"rev 0":               func(r *Report) { r.Rev = 0 },
		"a negative rev":      func(r *Report) { r.Rev = -4 },
		"an unknown state":    func(r *Report) { r.State = "installed" },
		"the hub's held":      func(r *Report) { r.State = StateHeld },
		"the hub's requested": func(r *Report) { r.State = StateRequested },
		"an unknown reason":   func(r *Report) { r.Reason = "oops" },
		"a reason of failed":  func(r *Report) { r.Reason = ReasonInstallFailed },
		"the hub's not_at_machine": func(r *Report) {
			r.State, r.Reason, r.Approved, r.Result = StateCancelled, ReasonNotAtMachine, false, nil
		},
		"the hub's token_revoked": func(r *Report) {
			r.State, r.Reason, r.Approved, r.Result = StateCancelled, ReasonTokenRevoked, false, nil
		},
		"approved false after a run": func(r *Report) { r.Approved = false },
		"a result, not approved": func(r *Report) {
			r.Reason, r.Approved, r.Plan, r.Result = ReasonNeedsPerson, false, zeroStepPlan(StatusNeedsPerson), resultWith(3)
		},
		"a result while running": func(r *Report) { r.State, r.Reason = StateRunning, "" },
		"a result with stopped_unknown": func(r *Report) {
			r.State, r.Reason = StateFailed, ReasonStoppedUnknown
		},
		"a result with nothing_to_install": func(r *Report) {
			r.Reason, r.Approved = ReasonNothingToInstall, false
		},
		"exit 1 for finished":        func(r *Report) { r.Result.ExitCode = 1 },
		"exit 2":                     func(r *Report) { r.Result.ExitCode = 2 },
		"exit 0 for install_failed":  func(r *Report) { r.State, r.Reason = StateFailed, ReasonInstallFailed },
		"a plan while planning":      func(r *Report) { r.State, r.Reason, r.Approved, r.Result = StatePlanning, "", false, nil },
		"no plan while awaiting":     func(r *Report) { r.State, r.Approved, r.Plan, r.Result = StateAwaitingApproval, false, nil, nil },
		"no plan while running":      func(r *Report) { r.State, r.Plan, r.Result = StateRunning, nil, nil },
		"no plan after a run":        func(r *Report) { r.Plan = nil },
		"an invalid plan id":         func(r *Report) { r.Plan.PlanID = testPlanA[:63] },
		"an upper-case plan id":      func(r *Report) { r.Plan.PlanID = strings.ToUpper(testPlanA) },
		"a bad name":                 func(r *Report) { r.Plan.Items[0].Name = "Git" },
		"a path as a name":           func(r *Report) { r.Plan.Items[0].Name = "../etc" },
		"an empty name":              func(r *Report) { r.Plan.Items[2].Name = "" },
		"the status manual":          func(r *Report) { r.Plan.Items[2].Status = "manual" },
		"the status blocked":         func(r *Report) { r.Plan.Items[2].Status = "blocked" },
		"the status unknown":         func(r *Report) { r.Plan.Items[2].Status = "unknown" },
		"a manager outside the list": func(r *Report) { r.Plan.Items[0].Manager = "zypper" },
		"a decided item's manager":   func(r *Report) { r.Plan.Items[2].Manager = "zypper" },
		"an upper-case manager":      func(r *Report) { r.Plan.Items[0].Manager = "Apt" },
		"a bad id for apt":           func(r *Report) { r.Plan.Items[0].ID = "-rf" },
		"an apt id with a suffix":    func(r *Report) { r.Plan.Items[0].ID = "git-" },
		"a winget id for apt":        func(r *Report) { r.Plan.Items[0].ID = "Git.Git" },
		"an id without a manager":    func(r *Report) { r.Plan.Items[2].ID = "ripgrep" },
		"a bucket on apt":            func(r *Report) { r.Plan.Items[0].Bucket = "main" },
		"a bad bucket":               func(r *Report) { r.Plan.Items[1].Bucket = "con" },
		"a bucket with a slash":      func(r *Report) { r.Plan.Items[1].Bucket = "a/b" },
		"an install without manager": func(r *Report) { r.Plan.Items[0].Manager, r.Plan.Items[0].ID = "", "" },
		"an install without id":      func(r *Report) { r.Plan.Items[0].ID = "" },
		"sudo on a decided item":     func(r *Report) { r.Plan.Items[3].Sudo = true },
		"elevated on a decided item": func(r *Report) { r.Plan.Items[2].Elevated = true },
		"negative installs":          func(r *Report) { r.Plan.Steps.Install = -1 },
		"1001 installs":              func(r *Report) { r.Plan.Steps.Install = MaxPlanSteps + 1 },
		"1001 steps in all": func(r *Report) {
			r.Plan.Steps = PlanSteps{Install: 998, SudoValidate: true, Refresh: true, SudoDrop: true}
		},
		"a bad result name":        func(r *Report) { r.Result.Items[0].Name = "Git" },
		"an unknown outcome":       func(r *Report) { r.Result.Items[0].Outcome = "needs you" },
		"a result manager outside": func(r *Report) { r.Result.Items[0].Manager = "pip" },
		"501 plan items":           func(r *Report) { *r = withItems(MaxPlanItems+1, 1) },
		"501 result items":         func(r *Report) { *r = withItems(1, MaxPlanItems+1) },
		"a control character":      func(r *Report) { r.Plan.Items[0].Name = "git\n" },
		"an escape in an id":       func(r *Report) { r.Plan.Items[1].ID = "fd\x1b[2J" },
		"a bidi character":         func(r *Report) { r.Result.Items[2].Manager = "apt‮" },
		"invalid UTF-8":            func(r *Report) { r.Reason = "\xff" },
		"a DEL in the plan id":     func(r *Report) { r.Plan.PlanID = testPlanA[:63] + "\x7f" },
	}
	for name, change := range cases {
		r := rep(StateFinished, "")
		change(&r)
		wantInvalid(t, name, ValidateReport(r, nil))
	}
}

// The approved rules name the no-run reasons one by one (test group 7):
// approved true with nothing_to_install, check_failed, each planning
// failure, rejected and each cancel is refused.
func TestValidateReportApprovedWithANoRunReason(t *testing.T) {
	for _, c := range []struct{ state, reason string }{
		{StateFinished, ReasonNothingToInstall}, {StateFailed, ReasonCheckFailed},
		{StateFailed, ReasonPlanTimeout}, {StateFailed, ReasonPlanFailed}, {StateFailed, ReasonPlanTooLarge},
		{StateFailed, ReasonPlanInterrupted}, {StateFailed, ReasonNeedsReview},
		{StateRejected, ""}, {StateExpired, ""}, {StatePlanChanged, ""},
		{StateCancelled, ReasonByParent}, {StateCancelled, ReasonGrantRemoved}, {StateCancelled, ReasonBindingChanged},
		{StateCancelled, ReasonRevoked}, {StateCancelled, ReasonLeft},
		{StatePlanning, ""}, {StateAwaitingApproval, ""},
	} {
		r := Report{RequestID: testRequestID, Rev: 2, State: c.state, Reason: c.reason, Approved: true, Plan: planWith(testPlanA)}
		if c.state == StatePlanning {
			r.Plan = nil
		}
		wantInvalid(t, c.state+"/"+c.reason, ValidateReport(r, nil))
	}
}

// The limits of strings and of the whole report.
func TestValidateReportSizes(t *testing.T) {
	r := withPlanItem(PlanItem{Name: "app", Status: StatusInstall, Manager: "flatpak", ID: "org.example." + strings.Repeat("a", 245)})
	err := ValidateReport(r, nil)
	wantInvalid(t, "a 257-byte string", err)
	if err == nil || !strings.Contains(err.Error(), "plan.items[0].id") || !strings.Contains(err.Error(), "over 256 bytes") {
		t.Fatalf("a 257-byte id: %v", err)
	}
	// a report over 512 KiB is refused as such, before anything else
	big := rep(StateAwaitingApproval, "")
	for i := range 3000 {
		big.Plan.Items = append(big.Plan.Items, PlanItem{Name: fmt.Sprintf("n%d", i), Status: StatusInstall, Manager: "flatpak", ID: "org.example." + strings.Repeat("b", 200)})
	}
	err = ValidateReport(big, nil)
	wantInvalid(t, "a report over 512 KiB", err)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(MaxReportBytes)) {
		t.Fatalf("a report over 512 KiB: %v", err)
	}
	// 501 items under the size limit: refused for the count
	err = ValidateReport(withItems(MaxPlanItems+1, 0), nil)
	if err == nil || !strings.Contains(err.Error(), "plan.items has more than 500") {
		t.Fatalf("501 plan items: %v", err)
	}
	err = ValidateReport(withItems(0, MaxPlanItems+1), nil)
	if err == nil || !strings.Contains(err.Error(), "result.items has more than 500") {
		t.Fatalf("501 result items: %v", err)
	}
}

// A control, invisible or invalid character is refused as such, before the
// field's own rule, with the field named: the hub logs which field, never
// the text.
func TestValidateReportControlCharacters(t *testing.T) {
	for field, change := range map[string]func(r *Report){
		"requestId":               func(r *Report) { r.RequestID = testRequestID[:31] + "\x00" },
		"reason":                  func(r *Report) { r.Reason = "\xff" },
		"plan.planId":             func(r *Report) { r.Plan.PlanID = testPlanA[:63] + "\x7f" },
		"plan.items[0].name":      func(r *Report) { r.Plan.Items[0].Name = "git\n" },
		"plan.items[1].id":        func(r *Report) { r.Plan.Items[1].ID = "fd\x1b[2J" },
		"plan.items[1].bucket":    func(r *Report) { r.Plan.Items[1].Bucket = "main​" },
		"plan.items[3].status":    func(r *Report) { r.Plan.Items[3].Status = "needs_person\r" },
		"result.items[2].manager": func(r *Report) { r.Result.Items[2].Manager = "apt‮" },
		"result.items[0].outcome": func(r *Report) { r.Result.Items[0].Outcome = "installed\t" },
	} {
		r := rep(StateFinished, "")
		change(&r)
		err := ValidateReport(r, nil)
		wantInvalid(t, field, err)
		if err == nil || !strings.Contains(err.Error(), field+" has a control, invisible or invalid character") {
			t.Errorf("%s: %v", field, err)
		}
	}
}

// A report checked against what the hub accepted last (test group 7): 409
// for a final or never-sent request, a backward state and a rev that does
// not grow; 400 for approved going back to false and a changed plan id;
// skipping forward is fine.
func TestValidateReportFollowsPrev(t *testing.T) {
	at := func(state, reason string, rev int64) Report {
		r := rep(state, reason)
		r.Rev = rev
		return r
	}
	// approvedAt is a report of a run that ended with state and reason.
	approvedAt := func(state, reason string, rev int64) Report {
		r := at(state, reason, rev)
		r.Approved = true
		r.Result = resultWith(runExitCodes[[2]string{state, reason}])
		return r
	}
	requested := Report{RequestID: testRequestID, State: StateRequested}
	for name, c := range map[string]struct{ r, prev Report }{
		"requested to planning":          {at(StatePlanning, "", 1), requested},
		"requested to awaiting_approval": {at(StateAwaitingApproval, "", 2), requested},
		"planning to awaiting_approval":  {at(StateAwaitingApproval, "", 2), at(StatePlanning, "", 1)},
		"planning to rejected":           {at(StateRejected, "", 2), at(StatePlanning, "", 1)},
		"awaiting_approval to running":   {at(StateRunning, "", 3), at(StateAwaitingApproval, "", 2)},
		"awaiting_approval to finished":  {approvedAt(StateFinished, ReasonNeedsPerson, 4), at(StateAwaitingApproval, "", 2)},
		"awaiting_approval to cancelled": {at(StateCancelled, ReasonByParent, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting_approval, a later rev": {at(StateAwaitingApproval, "", 3), at(StateAwaitingApproval, "", 2)},
		"running to stopped_unknown":     {at(StateFailed, ReasonStoppedUnknown, 4), at(StateRunning, "", 3)},
		"running to interrupted":         {at(StateFailed, ReasonInterrupted, 4), at(StateRunning, "", 3)},
		"an expiry that drops the plan":  {Report{RequestID: testRequestID, Rev: 3, State: StateExpired}, at(StateAwaitingApproval, "", 2)},
		"the first plan after requested": {at(StatePlanChanged, "", 4), requested},
		"planning, approved never seen":  {at(StateFinished, ReasonNothingToInstall, 2), at(StatePlanning, "", 1)},
		"running, the plan id kept":      {at(StateFinished, "", 9), at(StateRunning, "", 3)},
	} {
		if err := ValidateReport(c.r, &c.prev); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct{ r, prev Report }{
		"after finished":              {at(StateFinished, "", 6), at(StateFinished, "", 5)},
		"after failed":                {at(StateFailed, ReasonInstallFailed, 6), at(StateFailed, ReasonInstallFailed, 5)},
		"after rejected":              {at(StateCancelled, ReasonByParent, 6), at(StateRejected, "", 5)},
		"after the hub's cancel":      {at(StateAwaitingApproval, "", 6), Report{RequestID: testRequestID, State: StateCancelled, Reason: ReasonNotAtMachine}},
		"after expired":               {at(StateRunning, "", 6), at(StateExpired, "", 5)},
		"after plan_changed":          {at(StateRunning, "", 6), at(StatePlanChanged, "", 5)},
		"a held draft":                {at(StatePlanning, "", 1), Report{RequestID: testRequestID, State: StateHeld}},
		"an unknown mirror state":     {at(StatePlanning, "", 1), Report{RequestID: testRequestID, State: "nope"}},
		"running back to awaiting":    {at(StateAwaitingApproval, "", 4), at(StateRunning, "", 3)},
		"awaiting back to planning":   {at(StatePlanning, "", 4), at(StateAwaitingApproval, "", 3)},
		"the same rev":                {at(StateRunning, "", 3), at(StateAwaitingApproval, "", 3)},
		"a lower rev":                 {at(StateRunning, "", 2), at(StateAwaitingApproval, "", 3)},
		"a lower rev, the same state": {at(StateAwaitingApproval, "", 1), at(StateAwaitingApproval, "", 2)},
		// decision 13: an approval follows a plan the parent saw waiting
		"requested to finished":          {at(StateFinished, "", 5), requested},
		"requested to running":           {at(StateRunning, "", 3), requested},
		"planning to finished, approved": {approvedAt(StateFinished, ReasonNeedsPerson, 3), at(StatePlanning, "", 1)},
		"planning to failed, approved":   {at(StateFailed, ReasonInstallFailed, 3), at(StatePlanning, "", 1)},
		"planning to stopped_unknown":    {at(StateFailed, ReasonStoppedUnknown, 3), at(StatePlanning, "", 1)},
		"awaiting_approval without plan": {at(StateRunning, "", 3), Report{RequestID: testRequestID, Rev: 2, State: StateAwaitingApproval}},
		// a planning outcome after the plan waited for approval
		"awaiting to nothing_to_install":  {at(StateFinished, ReasonNothingToInstall, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting to needs_person, unrun": {at(StateFinished, ReasonNeedsPerson, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting to check_failed":        {at(StateFailed, ReasonCheckFailed, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting to plan_failed":         {at(StateFailed, ReasonPlanFailed, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting to needs_review":        {at(StateFailed, ReasonNeedsReview, 3), at(StateAwaitingApproval, "", 2)},
		"awaiting to plan_interrupted":    {at(StateFailed, ReasonPlanInterrupted, 3), at(StateAwaitingApproval, "", 2)},
	} {
		wantConflict(t, name, ValidateReport(c.r, &c.prev))
	}
	// approved false after the hub saw true
	cancelled := at(StateCancelled, ReasonByParent, 5)
	running := at(StateRunning, "", 4)
	wantInvalid(t, "approved back to false", ValidateReport(cancelled, &running))
	// a changed plan id
	changed := at(StateRunning, "", 4)
	changed.Plan = planWith(testPlanB)
	awaiting := at(StateAwaitingApproval, "", 3)
	wantInvalid(t, "a changed planId", ValidateReport(changed, &awaiting))
	// a report that fails on its own is refused before it is compared
	bad := at(StateRunning, "", 4)
	bad.Approved = false
	wantInvalid(t, "invalid and following", ValidateReport(bad, &awaiting))
	// prev is never changed
	before := fmt.Sprintf("%+v %+v", awaiting, *awaiting.Plan)
	_ = ValidateReport(changed, &awaiting)
	if fmt.Sprintf("%+v %+v", awaiting, *awaiting.Plan) != before {
		t.Fatal("ValidateReport changed prev")
	}
}

// No error text repeats a value of the report: a hostile child's text never
// reaches the hub's answers or logs through it.
func TestValidateReportNeverEchoesValues(t *testing.T) {
	const planted = "plantedvalue"
	for name, change := range map[string]func(r *Report){
		"request id": func(r *Report) { r.RequestID = planted },
		"state":      func(r *Report) { r.State = planted },
		"reason":     func(r *Report) { r.Reason = planted },
		"plan id":    func(r *Report) { r.Plan.PlanID = planted },
		"name":       func(r *Report) { r.Plan.Items[0].Name = planted + "!" },
		"status":     func(r *Report) { r.Plan.Items[0].Status = planted },
		"manager":    func(r *Report) { r.Plan.Items[0].Manager = planted },
		"id":         func(r *Report) { r.Plan.Items[0].ID = planted + "-" },
		"bucket":     func(r *Report) { r.Plan.Items[1].Bucket = planted + "/x" },
		"outcome":    func(r *Report) { r.Result.Items[0].Outcome = planted },
		"result name": func(r *Report) {
			r.Result.Items[0].Name = strings.ToUpper(planted)
		},
		"long": func(r *Report) { r.Plan.Items[0].ID = strings.Repeat(planted, 30) },
	} {
		r := rep(StateFinished, "")
		change(&r)
		err := ValidateReport(r, nil)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(strings.ToLower(err.Error()), planted) {
			t.Errorf("%s: the error repeats the report's value", name)
		}
	}
}
