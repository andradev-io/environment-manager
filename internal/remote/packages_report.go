package remote

import "context"

// runPackagesReports is the agent's report loop for package requests
// (admin panel phase F, section 8): a goroutine of Agent.Run that runs a
// store sweep on connect, after its own writes, every
// pkgrequest.ReportEvery when the store file changed and every ReportEvery
// regardless while a record is running; that sends, oldest first and one per
// POST /v1/agent/packages/report, each record of the running binding whose
// rev is above its reportedRev (a record of another binding is marked
// reportRefused locally, with no network call); and that marks the inventory
// dirty when it reports a final state after a run. Any process may change a
// record; only the agent talks to the hub.
//
// Stub (phase F contracts): no loop; it returns at once and nothing starts
// it. Work package F-3 builds it and starts it from Agent.Run.
func (a *Agent) runPackagesReports(ctx context.Context) {}
