package pkgrequest

import (
	"slices"
	"strings"
	"testing"
)

// legalMoves is section 3's table, written out here on its own (not read
// from moves): "from>to:reason", "" being no reason.
var legalMoves = []string{
	// planning: the agent's plan, a person's no, a cancel, the sweep
	"planning>awaiting_approval:",
	"planning>finished:nothing_to_install", "planning>finished:needs_person",
	"planning>failed:plan_timeout", "planning>failed:plan_failed", "planning>failed:plan_too_large",
	"planning>failed:plan_interrupted", "planning>failed:needs_review", "planning>failed:check_failed",
	"planning>rejected:",
	"planning>expired:",
	"planning>cancelled:by_parent", "planning>cancelled:grant_removed", "planning>cancelled:binding_changed",
	"planning>cancelled:revoked", "planning>cancelled:left",
	// awaiting_approval: approve, reject, a changed plan, the sweep, a cancel
	"awaiting_approval>running:",
	"awaiting_approval>rejected:",
	"awaiting_approval>plan_changed:",
	"awaiting_approval>expired:",
	"awaiting_approval>cancelled:by_parent", "awaiting_approval>cancelled:grant_removed",
	"awaiting_approval>cancelled:binding_changed", "awaiting_approval>cancelled:revoked", "awaiting_approval>cancelled:left",
	// running: the run's end, or a run that stopped unseen
	"running>finished:", "running>finished:needs_person",
	"running>failed:install_failed", "running>failed:interrupted", "running>failed:stopped_unknown",
}

// Every (from, to, reason) over the child states, the hub-only states, the
// reasons (hub-only ones included), no reason and unknown strings: legal
// exactly when section 3 lists it.
func TestTransitionTable(t *testing.T) {
	legal := map[string]bool{}
	for _, m := range legalMoves {
		legal[m] = true
	}
	states := slices.Concat(States, HubOnlyStates, []string{"", "installed", "Planning"})
	reasons := slices.Concat(Reasons, []string{"", "oops", "By_Parent"})
	allowed := 0
	for _, from := range states {
		for _, to := range states {
			for _, reason := range reasons {
				key := from + ">" + to + ":" + reason
				err := Transition(from, to, reason)
				if (err == nil) != legal[key] {
					t.Errorf("Transition(%q, %q, %q) = %v, want legal %v", from, to, reason, err, legal[key])
				}
				if err == nil {
					allowed++
				}
			}
		}
	}
	if allowed != len(legalMoves) {
		t.Fatalf("%d moves allowed, section 3 lists %d", allowed, len(legalMoves))
	}
}

// Each writer's moves, legal and illegal (test group 5).
func TestTransitionByWriter(t *testing.T) {
	type move struct{ from, to, reason string }
	for _, w := range []struct {
		writer         string
		legal, illegal []move
	}{
		{
			writer: "agent",
			legal: []move{
				{StatePlanning, StateAwaitingApproval, ""},
				{StatePlanning, StateFinished, ReasonNothingToInstall},
				{StatePlanning, StateFinished, ReasonNeedsPerson},
				{StatePlanning, StateFailed, ReasonCheckFailed},
				{StatePlanning, StateFailed, ReasonPlanTimeout},
				{StatePlanning, StateFailed, ReasonPlanFailed},
				{StatePlanning, StateFailed, ReasonPlanTooLarge},
				{StatePlanning, StateFailed, ReasonNeedsReview},
				{StatePlanning, StateFailed, ReasonPlanInterrupted}, // agent start
			},
			illegal: []move{
				{StatePlanning, StateFinished, ""},                // no reason means after a run
				{StatePlanning, StateFailed, ReasonInstallFailed}, // nothing ran
				{StatePlanning, StateRunning, ""},                 // only an approval starts a run
				{StatePlanning, StatePlanChanged, ""},             // only at approval
				{StatePlanning, StatePlanning, ""},
				{StateAwaitingApproval, StateAwaitingApproval, ""},
				{StateAwaitingApproval, StateFinished, ReasonNothingToInstall}, // its plan was stored already
				{StateCancelled, StateAwaitingApproval, ""},                    // a plan after a cancel is dropped
				{StateExpired, StateAwaitingApproval, ""},
				{StateRequested, StatePlanning, ""}, // requested is the hub's
			},
		},
		{
			writer: "pending",
			legal: []move{
				{StateAwaitingApproval, StateRunning, ""},
				{StateAwaitingApproval, StateRejected, ""},
				{StatePlanning, StateRejected, ""},
				{StateAwaitingApproval, StatePlanChanged, ""},
				{StateRunning, StateFinished, ""},
				{StateRunning, StateFinished, ReasonNeedsPerson},
				{StateRunning, StateFailed, ReasonInstallFailed},
				{StateRunning, StateFailed, ReasonInterrupted},
			},
			illegal: []move{
				{StatePlanning, StateRunning, ""},
				{StateExpired, StateRunning, ""},   // an expiry during the question wins
				{StateCancelled, StateRunning, ""}, // a cancel during the question wins
				{StateRejected, StateRunning, ""},
				{StatePlanChanged, StateRunning, ""},
				{StateRunning, StateRejected, ""},
				{StateRunning, StateCancelled, ReasonByParent},
				{StateRunning, StateRunning, ""},
				{StateAwaitingApproval, StateFinished, ""}, // a run first
				{StateRunning, StateFinished, ReasonNothingToInstall},
				{StateRunning, StateFailed, ReasonPlanFailed},
				{StateRunning, StateFailed, ""},
				{StateAwaitingApproval, StateRejected, ReasonByParent},
			},
		},
		{
			writer: "cancel",
			legal: []move{
				{StatePlanning, StateCancelled, ReasonByParent},
				{StateAwaitingApproval, StateCancelled, ReasonByParent},
			},
			illegal: []move{
				{StateRunning, StateCancelled, ReasonByParent}, // answers running
				{StateFinished, StateCancelled, ReasonByParent},
				{StateCancelled, StateCancelled, ReasonByParent},
				{StateRequested, StateCancelled, ReasonByParent},
				{StateHeld, StateCancelled, ReasonByParent},
				{StateAwaitingApproval, StateCancelled, ""},
				{StateAwaitingApproval, StateCancelled, ReasonNotAtMachine}, // the hub's
				{StatePlanning, StateCancelled, ReasonTokenRevoked},         // the hub's
			},
		},
		{
			writer: "cancel open (deny, reconcile, revocation, leave)",
			legal: []move{
				{StatePlanning, StateCancelled, ReasonGrantRemoved},
				{StateAwaitingApproval, StateCancelled, ReasonGrantRemoved},
				{StatePlanning, StateCancelled, ReasonRevoked},
				{StateAwaitingApproval, StateCancelled, ReasonLeft},
			},
			illegal: []move{
				{StateRunning, StateCancelled, ReasonGrantRemoved},
				{StateRunning, StateCancelled, ReasonRevoked},
				{StateRunning, StateCancelled, ReasonLeft},
				{StateFailed, StateCancelled, ReasonLeft},
			},
		},
		{
			writer: "sweep",
			legal: []move{
				{StatePlanning, StateExpired, ""},
				{StateAwaitingApproval, StateExpired, ""},
				{StatePlanning, StateCancelled, ReasonBindingChanged},
				{StateAwaitingApproval, StateCancelled, ReasonBindingChanged},
				{StateRunning, StateFailed, ReasonStoppedUnknown},
			},
			illegal: []move{
				{StateRunning, StateExpired, ""}, // a running record never expires
				{StateRunning, StateCancelled, ReasonBindingChanged},
				{StateExpired, StateExpired, ""},
				{StateAwaitingApproval, StateFailed, ReasonStoppedUnknown},
				{StatePlanning, StateExpired, ReasonByParent},
			},
		},
	} {
		for _, m := range w.legal {
			if err := Transition(m.from, m.to, m.reason); err != nil {
				t.Errorf("%s: %s to %s (%q) refused: %v", w.writer, m.from, m.to, m.reason, err)
			}
		}
		for _, m := range w.illegal {
			if err := Transition(m.from, m.to, m.reason); err == nil {
				t.Errorf("%s: %s to %s (%q) allowed", w.writer, m.from, m.to, m.reason)
			}
		}
	}
}

// A final state never moves; held, requested, token_revoked and
// not_at_machine are never a child's.
func TestTransitionFinalAndHubOnly(t *testing.T) {
	for _, from := range States {
		if !IsFinal(from) {
			continue
		}
		for _, to := range States {
			for _, reason := range slices.Concat(Reasons, []string{""}) {
				err := Transition(from, to, reason)
				if err == nil {
					t.Errorf("final %s moved to %s (%q)", from, to, reason)
				} else if !strings.Contains(err.Error(), "has ended") {
					t.Errorf("final %s to %s (%q): %v, want the has-ended text", from, to, reason, err)
				}
			}
		}
	}
	for _, hub := range HubOnlyStates {
		for _, other := range States {
			if Transition(hub, other, "") == nil || Transition(other, hub, "") == nil {
				t.Errorf("hub-only state %s moved", hub)
			}
		}
	}
	for _, reason := range HubOnlyReasons {
		for _, from := range []string{StatePlanning, StateAwaitingApproval, StateRunning} {
			for _, to := range States {
				if Transition(from, to, reason) == nil {
					t.Errorf("hub-only reason %s allowed from %s to %s", reason, from, to)
				}
			}
		}
	}
}

// The table agrees with ReasonsByState: every move's reason is one its target
// state carries, and every reason of a state some move gives it (planning,
// the first state, is stored, never moved to).
func TestMovesFitReasonsByState(t *testing.T) {
	reached := map[string]bool{}
	for from, tos := range moves {
		if !IsOpen(from) {
			t.Fatalf("a final state %s has moves", from)
		}
		for to, reasons := range tos {
			for _, r := range reasons {
				if !slices.Contains(ReasonsByState[to], r) {
					t.Errorf("%s to %s with %q: not a reason of %s", from, to, r, to)
				}
				reached[to+":"+r] = true
			}
		}
	}
	for state, reasons := range ReasonsByState {
		if state == StatePlanning {
			continue
		}
		for _, r := range reasons {
			if !reached[state+":"+r] {
				t.Errorf("no move gives %s with %q", state, r)
			}
		}
	}
}

// The errors name the two states of a refused move, and never a string that
// is not a known state or reason.
func TestTransitionErrorTexts(t *testing.T) {
	err := Transition(StateRunning, StateCancelled, ReasonByParent)
	if err == nil || !strings.Contains(err.Error(), StateRunning) || !strings.Contains(err.Error(), StateCancelled) {
		t.Fatalf("running to cancelled: %v", err)
	}
	err = Transition(StateFinished, StateRunning, "")
	if err == nil || !strings.Contains(err.Error(), StateFinished) || !strings.Contains(err.Error(), StateRunning) {
		t.Fatalf("finished to running: %v", err)
	}
	const planted = "PLANTED-VALUE"
	for _, c := range [][3]string{
		{planted, StateRunning, ""},
		{StatePlanning, planted, ""},
		{StatePlanning, StateCancelled, planted},
		{StatePlanning, StateFailed, planted},
		{StateAwaitingApproval, StateExpired, planted},
	} {
		err := Transition(c[0], c[1], c[2])
		if err == nil {
			t.Fatalf("an unknown string passed: %v", c)
		}
		if strings.Contains(err.Error(), planted) {
			t.Fatal("a Transition error repeats a string it was given")
		}
	}
}
