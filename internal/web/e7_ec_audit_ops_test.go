package web

import (
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// The dotfiles routes audit under the op names of their jobs. The audit ops
// are written out in api_dotfiles.go, so the audit-op guard
// (TestPanelAuditOpsMatchTheHub), which reads this package's source alone, can
// follow them; this holds them to remote's names, and the guard's collector
// finds exactly these three dotfiles ops in the handlers.
func TestDotfilesAuditOpsAreTheJobOps(t *testing.T) {
	for got, want := range map[string]string{
		auditOpDotfilesPull:   remote.OpDotfilesPull,
		auditOpDotfilesLink:   remote.OpDotfilesLink,
		auditOpDotfilesUnlink: remote.OpDotfilesUnlink,
	} {
		if got != want {
			t.Errorf("audit op %q, want the job op %q", got, want)
		}
	}
	ops, problems := collectAuditOps(".")
	if len(problems) != 0 {
		t.Fatalf("the audit-op collector cannot follow every op: %q", problems)
	}
	var dotfilesOps []string
	for _, op := range sortedAuditOps(ops) {
		if strings.HasPrefix(op, "dotfiles.") {
			dotfilesOps = append(dotfilesOps, op)
		}
	}
	if want := []string{remote.OpDotfilesLink, remote.OpDotfilesPull, remote.OpDotfilesUnlink}; !slices.Equal(dotfilesOps, want) {
		t.Fatalf("dotfiles audit ops %q, want %q", dotfilesOps, want)
	}
}
