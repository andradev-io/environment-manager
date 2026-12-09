package remote

import (
	"context"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// PackagesState is what an agent keeps for package requests across jobs
// (admin panel phase F, section 4): the planner (PackagesPlanner when the
// agent was made), the request store in the agent folder, and the single
// planning slot (at most one planning goroutine per agent; a request while
// it is taken answers planner_busy). Work package F-3 makes the agent build
// it and hand it to every job as Target.Packages (C0 does not: the executor
// is a stub). A nil PackagesState or planner answers every packages job
// packages_unavailable.
type PackagesState struct {
	planner pkgrequest.Planner
	store   *pkgrequest.Store
}

// NewPackagesState returns the package request state of an agent that plans
// with planner and stores requests in store.
func NewPackagesState(planner pkgrequest.Planner, store *pkgrequest.Store) *PackagesState {
	return &PackagesState{planner: planner, store: store}
}

// executePackages runs a validated packages job on the child (section 4).
// ExecuteJobContext ran j.Validate first (known op, the argument allow-list,
// the request id, the names, who asked). Then: the planner and the store
// (t.Packages; else packages_unavailable); the local allowance
// t.Allowance(CapPackages) for options and request, never for cancel (else
// not_granted); the role for request (CodeReadOnly); the privilege for
// options and request (CodePrivileged); then the op, under the store lock
// after the sweep, the planning itself in the background slot with
// pkgrequest.PlanDeadline. It never installs: the planner runs the engine
// with PlanOnly, and an install runs only in `envmgr packages pending
// approve`. The answer carries no child free text (Result.Packages and the
// codes of pkgrequest).
//
// Stub (phase F contracts): every packages job answers "unknown operation",
// what an older child answers, so nothing is stored or planned and a hub
// reports "update envmgr on this machine". Work package F-3 builds it.
func executePackages(ctx context.Context, t Target, j Job) Result {
	return Result{Error: fmt.Sprintf("unknown operation %q", j.Op), Code: CodeUnknownOperation}
}
