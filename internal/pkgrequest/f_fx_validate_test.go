package pkgrequest

import (
	"strings"
	"testing"
)

// Fix round FX-R of phase F (early security review): the plan's step counts
// agree with its items, an approval follows a plan the parent held waiting
// for approval (decision 13), and once the parent holds a plan every later
// report carries that very plan (section 12, test group 7).

// The step counts are tied to the items: one install step per install item,
// the sudo steps only around a sudo install, a refresh only before an apt
// install, and no item name twice.
func TestFXValidatePlanStepsFollowItems(t *testing.T) {
	sudoApt := PlanItem{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Elevated: true, Sudo: true}
	winget := PlanItem{Name: "jq", Status: StatusInstall, Manager: "winget", ID: "jqlang.jq"}
	present := PlanItem{Name: "ripgrep", Status: StatusPresent}
	person := PlanItem{Name: "7zip", Status: StatusNeedsPerson, Manager: "choco", ID: "7zip"}
	with := func(steps PlanSteps, items ...PlanItem) Report {
		r := rep(StateAwaitingApproval, "")
		r.Plan.Items, r.Plan.Steps = items, steps
		return r
	}
	for name, r := range map[string]Report{
		"one install":                    with(PlanSteps{Install: 1}, winget, present),
		"a sudo install with its steps":  with(PlanSteps{Install: 2, SudoValidate: true, SudoDrop: true}, sudoApt, winget),
		"a refresh before an apt":        with(PlanSteps{Install: 1, SudoValidate: true, Refresh: true, SudoDrop: true}, sudoApt),
		"a sudo drop only":               with(PlanSteps{Install: 1, SudoDrop: true}, sudoApt),
		"decided items, no step":         with(PlanSteps{}, present, person),
		"every step a plan of 500 holds": withSudoAptItems(MaxPlanItems),
	} {
		if err := ValidateReport(r, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		r    Report
		says string
	}{
		"no install step for an install item": {with(PlanSteps{}, winget), "plan.steps.install must count the plan's install items"},
		"an install step for no item":         {with(PlanSteps{Install: 1}, present), "plan.steps.install must count the plan's install items"},
		"900 steps for one item":              {with(PlanSteps{Install: 900}, winget), "plan.steps.install must count the plan's install items"},
		"a step for a decided item":           {with(PlanSteps{Install: 2}, winget, person), "plan.steps.install must count the plan's install items"},
		"sudo -v without a sudo item":         {with(PlanSteps{Install: 1, SudoValidate: true}, winget), "no install item runs through sudo"},
		"sudo -k without a sudo item":         {with(PlanSteps{Install: 1, SudoDrop: true}, winget), "no install item runs through sudo"},
		"sudo steps, nothing installed":       {with(PlanSteps{SudoValidate: true, SudoDrop: true}, present), "no install item runs through sudo"},
		"a refresh without an apt install":    {with(PlanSteps{Install: 1, Refresh: true}, winget), "no install item is an apt install"},
		"a refresh beside a present apt item": {with(PlanSteps{Refresh: true}, PlanItem{Name: "git", Status: StatusPresent, Manager: "apt", ID: "git"}), "no install item is an apt install"},
		"an item named twice":                 {with(PlanSteps{Install: 1}, winget, PlanItem{Name: "jq", Status: StatusPresent}), "plan.items[1].name repeats an earlier item"},
		"an install named twice":              {with(PlanSteps{Install: 2}, winget, winget), "plan.items[1].name repeats an earlier item"},
	} {
		err := ValidateReport(c.r, nil)
		wantInvalid(t, name, err)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
}

// fxAt is a report of state and reason at rev (rep's plan, approval and
// result); fxRun is the report of a run that ended with state and reason.
func fxAt(state, reason string, rev int64) Report {
	r := rep(state, reason)
	r.Rev = rev
	return r
}

func fxRun(state, reason string, rev int64) Report {
	r := fxAt(state, reason, rev)
	r.Approved = true
	if code, ok := runExitCodes[[2]string{state, reason}]; ok {
		r.Result = resultWith(code)
	}
	return r
}

// Decision 13: a report is approved for the first time only when the parent
// already holds the plan that waited for approval. Every approved state
// (running and the run's ends) is refused from requested and planning, and
// from awaiting_approval when the parent holds no plan; it is accepted from
// awaiting_approval with the plan, and every later report of a run follows.
func TestFXValidateApprovalNeedsTheAcknowledgedPlan(t *testing.T) {
	approved := map[string]Report{
		"running":             fxAt(StateRunning, "", 7),
		"finished":            fxRun(StateFinished, "", 7),
		"finished, exit 3":    fxRun(StateFinished, ReasonNeedsPerson, 7),
		"install_failed":      fxRun(StateFailed, ReasonInstallFailed, 7),
		"interrupted":         fxRun(StateFailed, ReasonInterrupted, 7),
		"stopped_unknown":     fxRun(StateFailed, ReasonStoppedUnknown, 7),
		"finished, no result": {RequestID: testRequestID, Rev: 7, State: StateFinished, Approved: true, Plan: planWith(testPlanA)},
	}
	for prevName, prev := range map[string]Report{
		"requested":                  {RequestID: testRequestID, State: StateRequested},
		"requested, unconfirmed":     {RequestID: testRequestID, Rev: 0, State: StateRequested},
		"planning":                   fxAt(StatePlanning, "", 1),
		"awaiting_approval, no plan": {RequestID: testRequestID, Rev: 2, State: StateAwaitingApproval},
	} {
		for name, r := range approved {
			wantConflict(t, prevName+" to "+name, ValidateReport(r, &prev))
		}
	}
	awaiting := fxAt(StateAwaitingApproval, "", 2)
	for name, r := range approved {
		if err := ValidateReport(r, &awaiting); err != nil {
			t.Errorf("awaiting_approval with its plan to %s: %v", name, err)
		}
	}
	running := fxAt(StateRunning, "", 3)
	for name, r := range approved {
		if r.State == StateRunning {
			continue
		}
		if err := ValidateReport(r, &running); err != nil {
			t.Errorf("running to %s: %v", name, err)
		}
	}
	// planning outcomes and the no-run finals are not approvals: they follow
	// planning without a plan held
	planning := fxAt(StatePlanning, "", 1)
	for name, r := range map[string]Report{
		"nothing_to_install":   {RequestID: testRequestID, Rev: 2, State: StateFinished, Reason: ReasonNothingToInstall, Plan: zeroStepPlan(StatusSkipped)},
		"no-step needs_person": {RequestID: testRequestID, Rev: 2, State: StateFinished, Reason: ReasonNeedsPerson, Plan: zeroStepPlan(StatusNeedsPerson)},
		"check_failed":         {RequestID: testRequestID, Rev: 2, State: StateFailed, Reason: ReasonCheckFailed, Plan: zeroStepPlan(StatusFailed)},
		"plan_failed":          {RequestID: testRequestID, Rev: 2, State: StateFailed, Reason: ReasonPlanFailed},
		"rejected":             {RequestID: testRequestID, Rev: 2, State: StateRejected},
		"cancelled":            {RequestID: testRequestID, Rev: 2, State: StateCancelled, Reason: ReasonGrantRemoved},
		"waiting":              fxAt(StateAwaitingApproval, "", 2),
	} {
		if err := ValidateReport(r, &planning); err != nil {
			t.Errorf("planning to %s: %v", name, err)
		}
	}
	// after the plan waited, the no-run outcomes of planning are not moves
	// a child makes (409); after the run began they are not approved, which
	// the approved flag already refuses (400)
	for name, r := range map[string]Report{
		"nothing_to_install":     fxAt(StateFinished, ReasonNothingToInstall, 3),
		"needs_person, no run":   fxAt(StateFinished, ReasonNeedsPerson, 3),
		"check_failed":           fxAt(StateFailed, ReasonCheckFailed, 3),
		"plan_timeout":           fxAt(StateFailed, ReasonPlanTimeout, 3),
		"plan_too_large":         fxAt(StateFailed, ReasonPlanTooLarge, 3),
		"needs_review":           fxAt(StateFailed, ReasonNeedsReview, 3),
		"plan_interrupted":       fxAt(StateFailed, ReasonPlanInterrupted, 3),
		"running to rejected":    fxAt(StateRejected, "", 4),
		"running to plan_change": fxAt(StatePlanChanged, "", 4),
	} {
		prev := awaiting
		if strings.HasPrefix(name, "running") {
			prev = running
		}
		err := ValidateReport(r, &prev)
		if prev.Approved {
			// after an approval, a report that is not approved breaks the
			// older rule first: approved never goes back (400)
			wantInvalid(t, name+" after "+prev.State, err)
			continue
		}
		wantConflict(t, name+" after "+prev.State, err)
	}
}

// Once the parent holds a plan, a later report carries that very plan: the
// same id, items and step counts. A report may leave it out only for an
// expiry or a cancel; the plan id is ErrReportInvalid, any other difference
// ErrReportConflict.
func TestFXValidateThePlanNeverChanges(t *testing.T) {
	awaiting := fxAt(StateAwaitingApproval, "", 2)
	same := func(r Report) Report {
		p := *planWith(testPlanA)
		r.Plan = &p
		return r
	}
	for name, r := range map[string]Report{
		"waiting, a later rev": same(fxAt(StateAwaitingApproval, "", 3)),
		"running":              same(fxAt(StateRunning, "", 3)),
		"finished":             same(fxRun(StateFinished, "", 3)),
		"rejected":             same(fxAt(StateRejected, "", 3)),
		"plan_changed":         same(fxAt(StatePlanChanged, "", 3)),
		"expired, no plan":     {RequestID: testRequestID, Rev: 3, State: StateExpired},
		"cancelled, no plan":   {RequestID: testRequestID, Rev: 3, State: StateCancelled, Reason: ReasonByParent},
		"expired with it":      same(fxAt(StateExpired, "", 3)),
	} {
		if err := ValidateReport(r, &awaiting); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	changes := map[string]func(p *Plan){
		"another manager": func(p *Plan) { p.Items[0].Manager, p.Items[0].ID = "dnf", "git" },
		"another id":      func(p *Plan) { p.Items[3].ID = "7zip.install" },
		"another status":  func(p *Plan) { p.Items[2].Status = StatusFailed },
		"another bucket":  func(p *Plan) { p.Items[1].Bucket = "extras" },
		"sudo dropped": func(p *Plan) {
			p.Items[0].Sudo, p.Items[0].Elevated, p.Steps.SudoValidate, p.Steps.SudoDrop = false, false, false, false
		},
		"an item dropped":   func(p *Plan) { p.Items = p.Items[:4] },
		"an item added":     func(p *Plan) { p.Items = append(p.Items, PlanItem{Name: "zsh", Status: StatusSkipped}) },
		"items reordered":   func(p *Plan) { p.Items[2], p.Items[4] = p.Items[4], p.Items[2] },
		"another item name": func(p *Plan) { p.Items[4].Name = "yq" },
		// the same items, only a step flag the sudo apt install allows either way
		"sudo -v flipped": func(p *Plan) { p.Steps.SudoValidate = !p.Steps.SudoValidate },
		"sudo -k flipped": func(p *Plan) { p.Steps.SudoDrop = !p.Steps.SudoDrop },
		"refresh flipped": func(p *Plan) { p.Steps.Refresh = !p.Steps.Refresh },
	}
	for _, next := range []Report{fxAt(StateRunning, "", 3), fxRun(StateFinished, "", 3), fxAt(StateAwaitingApproval, "", 3), fxAt(StateRejected, "", 3)} {
		for name, change := range changes {
			r := next
			p := *planWith(testPlanA)
			p.Items = append([]PlanItem(nil), p.Items...)
			change(&p)
			r.Plan = &p
			if err := checkReport(r); err != nil {
				t.Fatalf("%s (%s): the changed plan must be valid on its own: %v", name, r.State, err)
			}
			wantConflict(t, name+" ("+r.State+")", ValidateReport(r, &awaiting))
		}
	}
	// a plan left out where the request ends otherwise than by expiry or a
	// cancel
	for name, r := range map[string]Report{
		"rejected":     {RequestID: testRequestID, Rev: 3, State: StateRejected},
		"plan_changed": {RequestID: testRequestID, Rev: 3, State: StatePlanChanged},
	} {
		wantConflict(t, name+" without the plan", ValidateReport(r, &awaiting))
	}
	// the plan id stays a 400 (section 12, group 7)
	other := fxAt(StateRunning, "", 3)
	other.Plan = planWith(testPlanB)
	wantInvalid(t, "another plan id", ValidateReport(other, &awaiting))
	// nothing held yet: any valid plan is taken
	planning := fxAt(StatePlanning, "", 1)
	first := fxAt(StateAwaitingApproval, "", 2)
	first.Plan = planWith(testPlanB)
	if err := ValidateReport(first, &planning); err != nil {
		t.Errorf("the first plan: %v", err)
	}
	// the error texts name no value of the report
	r := fxAt(StateRunning, "", 3)
	p := *planWith(testPlanA)
	p.Items = append([]PlanItem(nil), p.Items...)
	p.Items[4].Name = "plantedvalue"
	r.Plan = &p
	if err := ValidateReport(r, &awaiting); err == nil || strings.Contains(err.Error(), "plantedvalue") {
		t.Errorf("a changed item: %v", err)
	}
}
