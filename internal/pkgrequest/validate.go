package pkgrequest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// The two kinds of refused report. Every error of ValidateReport matches
// (errors.Is) exactly one of them, so the hub answers its status without
// reading the text: ErrReportInvalid is 400 (the report itself is malformed or
// does not agree with itself, or it changes the plan id or takes back the
// approval the hub saw), ErrReportConflict is 409 (the report does not follow
// the hub's mirror: the request already ended, the state moves back, or the
// rev does not grow). The texts name fields, positions and known states,
// never a value from the report.
var (
	ErrReportInvalid  = errors.New("invalid package request report")
	ErrReportConflict = errors.New("the package request report does not follow what the parent has")
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrReportInvalid, fmt.Sprintf(format, args...))
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrReportConflict, fmt.Sprintf(format, args...))
}

// ValidateReport checks a report (section 8): the closed lists (states,
// reasons, plan statuses, outcomes, Managers), the limits (MaxReportBytes for
// the whole report as encoded, MaxPlanItems, MaxPlanSteps, MaxStringBytes,
// and no control or invisible character in any string), the pkgid rules for
// names, package ids and buckets, the source of every plan item (none, or a
// manager with its valid package id and, on a scoop item only, a bucket; an
// install item always names one, a decided item may), the sudo flags (on
// install items only, elevated exactly when sudo), and the approved rules
// (Approved true only with running, with finished without a reason or with
// needs_person, or with failed after a run: install_failed, interrupted,
// stopped_unknown; and true always with running, finished without a reason
// and those failed reasons, which only follow a run; a result only with
// Approved and a final finished or failed, stopped_unknown without one, its
// exit code the one of its state and reason; a plan only from
// awaiting_approval on, and always with awaiting_approval, running or
// Approved, since a person approves only a plan the hub saw).
//
// prev is what the hub last accepted for the request (its mirror: the state,
// which may be the hub-only requested, the rev, the plan and whether it saw
// Approved), or nil: the child checks each report with nil before it sends
// it. With prev, the report must also follow it: the state moves forward
// only (requested < planning < awaiting_approval < running < final; skipping
// forward is allowed, a final state accepts nothing), the rev grows, the
// plan id never changes once stored, and Approved never goes back to false.
//
// A report the hub took already (the same rev again, after a lost answer)
// does not grow the rev: the hub tells that case apart before it calls this.
func ValidateReport(r Report, prev *Report) error {
	if err := checkReport(r); err != nil {
		return err
	}
	if prev == nil {
		return nil
	}
	return followsPrev(r, *prev)
}

// checkReport is ValidateReport without a previous report: the rules a report
// meets on its own. The store checks every record's report with it too.
func checkReport(r Report) error {
	if b, err := json.Marshal(r); err != nil || len(b) > MaxReportBytes {
		return invalidf("the report is over %d bytes", MaxReportBytes)
	}
	for _, f := range [...]struct{ name, s string }{{"requestId", r.RequestID}, {"state", r.State}, {"reason", r.Reason}} {
		if err := checkText(f.name, f.s); err != nil {
			return err
		}
	}
	switch {
	case !ValidRequestID(r.RequestID):
		return invalidf("requestId is not a request id")
	case r.Rev < 1:
		return invalidf("rev must be 1 or more")
	case !IsState(r.State):
		return invalidf("state is not a state of a request on a machine")
	case !slices.Contains(ReasonsByState[r.State], r.Reason):
		return invalidf("reason is not one a %s request has", r.State)
	}
	if err := checkApproved(r); err != nil {
		return err
	}
	if err := checkReportPlan(r); err != nil {
		return err
	}
	return checkReportResult(r)
}

// afterRunOnly reports whether a record with state and reason has always run
// (a person approved it in a terminal): running, finished without a reason
// (exit 0), and failed with install_failed, interrupted or stopped_unknown.
func afterRunOnly(state, reason string) bool {
	switch state {
	case StateRunning:
		return true
	case StateFinished:
		return reason == ""
	case StateFailed:
		return reason == ReasonInstallFailed || reason == ReasonInterrupted || reason == ReasonStoppedUnknown
	}
	return false
}

// mayFollowRun reports whether a record with state and reason may have run:
// the states afterRunOnly lists, and finished with needs_person (exit 3 after
// a run, or a plan with no step and an item for a person).
func mayFollowRun(state, reason string) bool {
	return afterRunOnly(state, reason) || state == StateFinished && reason == ReasonNeedsPerson
}

func checkApproved(r Report) error {
	switch {
	case r.Approved && !mayFollowRun(r.State, r.Reason):
		return invalidf("approved is true, but a %s request with that reason was never approved", r.State)
	case !r.Approved && afterRunOnly(r.State, r.Reason):
		return invalidf("approved is false, but a %s request with that reason was approved", r.State)
	}
	return nil
}

func checkReportPlan(r Report) error {
	switch {
	case r.Plan == nil && (r.State == StateAwaitingApproval || r.State == StateRunning || r.Approved):
		return invalidf("a %s report needs its plan", r.State)
	case r.Plan == nil:
		return nil
	case r.State == StatePlanning:
		return invalidf("a planning report carries no plan")
	}
	return checkPlan(*r.Plan)
}

func checkPlan(p Plan) error {
	if err := checkText("plan.planId", p.PlanID); err != nil {
		return err
	}
	if !ValidPlanID(p.PlanID) {
		return invalidf("plan.planId is not a plan id")
	}
	if len(p.Items) > MaxPlanItems {
		return invalidf("plan.items has more than %d entries", MaxPlanItems)
	}
	steps := p.Steps.Install
	for _, on := range [...]bool{p.Steps.SudoValidate, p.Steps.Refresh, p.Steps.SudoDrop} {
		if on {
			steps++
		}
	}
	if p.Steps.Install < 0 || steps > MaxPlanSteps {
		return invalidf("plan.steps must count 0 to %d steps", MaxPlanSteps)
	}
	for i, it := range p.Items {
		if err := checkPlanItem(fmt.Sprintf("plan.items[%d]", i), it); err != nil {
			return err
		}
	}
	return nil
}

func checkPlanItem(at string, it PlanItem) error {
	for _, f := range [...]struct{ name, s string }{{"name", it.Name}, {"status", it.Status}, {"manager", it.Manager}, {"id", it.ID}, {"bucket", it.Bucket}} {
		if err := checkText(at+"."+f.name, f.s); err != nil {
			return err
		}
	}
	switch {
	case !pkgid.ValidName(it.Name):
		return invalidf("%s.name is not a valid package name", at)
	case !slices.Contains(PlanStatuses, it.Status):
		return invalidf("%s.status is not a plan status", at)
	}
	if err := checkSource(at, it.Manager, it.ID, it.Bucket); err != nil {
		return err
	}
	switch {
	case it.Status == StatusInstall && it.Manager == "":
		return invalidf("%s is installed by a step, so it needs its manager and package id", at)
	case it.Status != StatusInstall && (it.Elevated || it.Sudo):
		return invalidf("%s has no install step, so it cannot run elevated or through sudo", at)
	case it.Elevated != it.Sudo:
		return invalidf("%s runs elevated exactly when it runs through sudo, so elevated and sudo cannot differ", at)
	}
	return nil
}

// checkSource checks the source the item at names, on an install item and
// on a decided one (present, needs_person, failed, skipped) alike: none (no
// manager, id or bucket), or a whole one, as an install step names it: a
// manager of Managers, a package id valid for that manager
// (pkgid.CheckID), and a bucket only on a scoop item (pkgid.CheckBucket).
func checkSource(at, manager, id, bucket string) error {
	switch {
	case manager == "" && id != "":
		return invalidf("%s.id needs a manager", at)
	case manager == "" && bucket != "":
		return invalidf("%s.bucket is for scoop items only", at)
	case manager == "":
		return nil
	case !slices.Contains(Managers, manager):
		return invalidf("%s.manager is not a known package manager", at)
	case id == "":
		return invalidf("%s names a manager, so it needs its package id", at)
	case pkgid.CheckID(pkgid.Manager(manager), id) != nil:
		return invalidf("%s.id is not a valid %s package id", at, manager)
	case bucket != "" && manager != string(pkgid.Scoop):
		return invalidf("%s.bucket is for scoop items only", at)
	case bucket != "" && pkgid.CheckBucket(bucket) != nil:
		return invalidf("%s.bucket is not a valid scoop bucket", at)
	}
	return nil
}

// runExitCodes holds the states and reasons a result comes with, and the
// exit code of the run behind each (section 5, step 12). failed with
// stopped_unknown follows a run too, but the run stopped unseen and left no
// result.
var runExitCodes = map[[2]string]int{
	{StateFinished, ""}:                0,
	{StateFinished, ReasonNeedsPerson}: 3,
	{StateFailed, ReasonInstallFailed}: 1,
	{StateFailed, ReasonInterrupted}:   130,
}

func checkReportResult(r Report) error {
	res := r.Result
	if res == nil {
		return nil
	}
	code, ok := runExitCodes[[2]string{r.State, r.Reason}]
	if !r.Approved || !ok {
		return invalidf("a result comes only with an approved run that finished or failed")
	}
	if res.ExitCode != code {
		return invalidf("result.exitCode is not the exit code of a %s run with that reason", r.State)
	}
	if len(res.Items) > MaxPlanItems {
		return invalidf("result.items has more than %d entries", MaxPlanItems)
	}
	for i, it := range res.Items {
		at := fmt.Sprintf("result.items[%d]", i)
		for _, f := range [...]struct{ name, s string }{{"name", it.Name}, {"outcome", it.Outcome}, {"manager", it.Manager}} {
			if err := checkText(at+"."+f.name, f.s); err != nil {
				return err
			}
		}
		switch {
		case !pkgid.ValidName(it.Name):
			return invalidf("%s.name is not a valid package name", at)
		case !slices.Contains(Outcomes, it.Outcome):
			return invalidf("%s.outcome is not a result outcome", at)
		case it.Manager != "" && !slices.Contains(Managers, it.Manager):
			return invalidf("%s.manager is not a known package manager", at)
		}
	}
	return nil
}

// checkText refuses a string over MaxStringBytes or with a character that
// is not one line of visible text (pkgid.CheckText: invalid UTF-8, control,
// format and bidi, separators, private use). Its error names the field only.
func checkText(field, s string) error {
	if len(s) > MaxStringBytes {
		return invalidf("%s is over %d bytes", field, MaxStringBytes)
	}
	if pkgid.CheckText(s, MaxStringBytes) != nil {
		return invalidf("%s has a control, invisible or invalid character", field)
	}
	return nil
}

// stateRank orders the states a report may follow: requested (the hub-only
// state before the child's first answer), planning, awaiting_approval,
// running, then every final state. -1 is a state no report follows (held,
// or unknown).
func stateRank(state string) int {
	switch state {
	case StateRequested:
		return 0
	case StatePlanning:
		return 1
	case StateAwaitingApproval:
		return 2
	case StateRunning:
		return 3
	}
	if IsFinal(state) {
		return 4
	}
	return -1
}

// followsPrev checks a valid report r against prev, what the hub accepted
// last for the request.
func followsPrev(r, prev Report) error {
	from := stateRank(prev.State)
	switch {
	case from < 0:
		return conflictf("the parent has not sent this request to the machine")
	case IsFinal(prev.State):
		return conflictf("the request already ended (%s)", prev.State)
	case stateRank(r.State) < from:
		return conflictf("the state cannot move back from %s to %s", prev.State, r.State)
	case r.Rev <= prev.Rev:
		return conflictf("rev must grow")
	case prev.Approved && !r.Approved:
		return invalidf("approved cannot go back to false")
	case prev.Plan != nil && r.Plan != nil && r.Plan.PlanID != prev.Plan.PlanID:
		return invalidf("plan.planId changed")
	}
	return nil
}
