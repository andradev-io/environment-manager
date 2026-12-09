package remote

import (
	"strings"
	"testing"
)

// Phase F, section 8: the route a child posts its package request reports
// to. The agent's report loop (F-3) posts there and the hub (F-4) serves it on
// the child listener only, so both build on this one constant.
func TestFiPackagesReportPath(t *testing.T) {
	if PathPackagesReport != "/v1/agent/packages/report" {
		t.Fatalf("PathPackagesReport = %q", PathPackagesReport)
	}
	// a child route (behind the agent's credential), never one of the web
	// listener (/api/v1/) or of the loopback admin API (/admin/v1/)
	if !strings.HasPrefix(PathPackagesReport, "/v1/agent/") {
		t.Fatalf("PathPackagesReport %q is not a child route", PathPackagesReport)
	}
}
