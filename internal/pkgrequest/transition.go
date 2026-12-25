package pkgrequest

import (
	"errors"
	"fmt"
	"slices"
)

// moves is the table of section 3: for each open state, the states a record
// may move to and, for each such move, the reasons it may carry ("" is no
// reason). A final state has no entry: it never moves. The table is the
// child's only: the hub-only states (held, requested) and reasons
// (token_revoked, not_at_machine) are in none of its rows.
//
// The writers and their moves:
//   - the agent: planning to awaiting_approval (a plan with a step), to
//     finished (nothing_to_install, needs_person) or failed (check_failed) for
//     a plan with no step (Plan.ZeroStepDecision), to failed (plan_timeout,
//     plan_failed, plan_too_large, needs_review) when planning fails, and at
//     agent start to failed (plan_interrupted);
//   - `envmgr packages pending`: planning or awaiting_approval to rejected;
//     awaiting_approval to running (approve, step 10) or to plan_changed
//     (step 6); running to finished ("" for exit 0, needs_person for exit 3)
//     or failed (install_failed for exit 1, interrupted for exit 130);
//   - a cancel from the parent: planning or awaiting_approval to cancelled
//     (by_parent);
//   - Store.CancelOpen: planning or awaiting_approval to cancelled
//     (grant_removed, revoked, left);
//   - the store sweep: planning or awaiting_approval to expired, or to
//     cancelled (binding_changed); running to failed (stopped_unknown).
var moves = map[string]map[string][]string{
	StatePlanning: {
		StateAwaitingApproval: {""},
		StateFinished:         {ReasonNothingToInstall, ReasonNeedsPerson},
		StateFailed:           {ReasonPlanTimeout, ReasonPlanFailed, ReasonPlanTooLarge, ReasonPlanInterrupted, ReasonNeedsReview, ReasonCheckFailed},
		StateRejected:         {""},
		StateExpired:          {""},
		StateCancelled:        {ReasonByParent, ReasonGrantRemoved, ReasonBindingChanged, ReasonRevoked, ReasonLeft},
	},
	StateAwaitingApproval: {
		StateRunning:     {""},
		StateRejected:    {""},
		StatePlanChanged: {""},
		StateExpired:     {""},
		StateCancelled:   {ReasonByParent, ReasonGrantRemoved, ReasonBindingChanged, ReasonRevoked, ReasonLeft},
	},
	StateRunning: {
		StateFinished: {"", ReasonNeedsPerson},
		StateFailed:   {ReasonInstallFailed, ReasonInterrupted, ReasonStoppedUnknown},
	},
}

// Transition reports whether a child writer (the agent, `envmgr packages
// pending`, a cancel, the sweep) may move a record from state from to state
// to with reason: nil when the table of section 3 allows it and reason is one
// of ReasonsByState[to] for that move, else an error naming both states. A
// final state never moves, and a hub-only state or reason is never a child's.
// Store.Update checks every change a writer makes with it.
//
// Its errors name only known states and reasons, never the strings it was
// given otherwise.
func Transition(from, to, reason string) error {
	switch {
	case slices.Contains(HubOnlyStates, from) || slices.Contains(HubOnlyStates, to):
		return errors.New("held and requested are states of the parent's mirror only, never of a request on this machine")
	case !IsState(from) || !IsState(to):
		return errors.New("a package request has no such state")
	case IsFinal(from):
		return fmt.Errorf("a package request that is %s has ended and cannot move to %s", from, to)
	case slices.Contains(HubOnlyReasons, reason):
		return errors.New("token_revoked and not_at_machine are reasons of the parent's mirror only, never of a request on this machine")
	}
	reasons, ok := moves[from][to]
	switch {
	case !ok:
		return fmt.Errorf("a package request cannot move from %s to %s", from, to)
	case slices.Contains(reasons, reason):
		return nil
	case reason == "":
		return fmt.Errorf("a package request moves from %s to %s only with a reason", from, to)
	case !slices.Contains(Reasons, reason):
		return fmt.Errorf("a package request cannot move from %s to %s with an unknown reason", from, to)
	}
	return fmt.Errorf("a package request cannot move from %s to %s with reason %s", from, to, reason)
}
