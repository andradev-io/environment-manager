package pkgrequest

// ValidateReport checks a report (section 8): the closed lists (states,
// reasons, plan statuses, outcomes, Managers), the limits (MaxPlanItems,
// MaxPlanSteps, MaxStringBytes), the pkgid rules for names, package ids and
// buckets, and the approved rules (Approved true only with running, with
// finished without a reason or with needs_person, or with failed after a run:
// install_failed, interrupted, stopped_unknown; a result only with Approved
// and a final finished or failed, stopped_unknown without one; a plan only
// from awaiting_approval on).
//
// prev is what the hub last accepted for the request (its mirror: the state,
// which may be the hub-only requested, the rev, the plan and whether it saw
// Approved), or nil: the child checks each report with nil before it sends
// it. With prev, the report must also follow it: the state moves forward
// only (requested < planning < awaiting_approval < running < final; skipping
// forward is allowed, a final state accepts nothing), the rev grows, the
// plan id never changes once stored, and Approved never goes back to false.
func ValidateReport(r Report, prev *Report) error {
	return ErrNotImplemented
}
