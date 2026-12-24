package remote

import "testing"

// A machine revoked (forgetMachine) or gone by agent leave (machineLeft)
// leaves no package report budget behind: a machine joined anew under the
// name starts with a full budget, even when its record cannot be told from
// the drained one, and the hub keeps no entry for the name.
func TestFinReportBudgetGoesWithTheMachine(t *testing.T) {
	for _, c := range []struct {
		name   string
		forget func(h *Hub, name string)
	}{
		{"revoke", (*Hub).forgetMachine},
		{"agent leave", (*Hub).machineLeft},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newPkgHub(t, dfOpts{})
			kid := AgentRecord{Name: "kid", CredentialHash: "same-enrollment"}
			other := AgentRecord{Name: "other", CredentialHash: "same-enrollment"}
			for i := 0; i < packagesReportBurst; i++ {
				d.h.takePackagesReport(kid)
				d.h.takePackagesReport(other)
			}
			if wait := d.h.takePackagesReport(kid); wait <= 0 {
				t.Fatal("the budget was not drained")
			}
			c.forget(d.h, "kid")
			d.h.mu.Lock()
			_, kept := d.h.reports["kid"]
			_, otherKept := d.h.reports["other"]
			d.h.mu.Unlock()
			if kept {
				t.Fatal("the hub kept the machine's report budget")
			}
			if !otherKept {
				t.Fatal("another machine's report budget went too")
			}
			for i := 0; i < packagesReportBurst; i++ {
				if wait := d.h.takePackagesReport(kid); wait != 0 {
					t.Fatalf("re-joined, report %d waits %v", i, wait)
				}
			}
			if wait := d.h.takePackagesReport(other); wait <= 0 {
				t.Fatal("another machine's budget was refilled")
			}
		})
	}
}
