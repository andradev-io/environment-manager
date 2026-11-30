//go:build envmgr_preflightprobe

package manager

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// TestProbeBuildProvesPreflights: the probe build reports its tag and treats
// the apt, dnf and pacman preflights as proven (as every build does since
// they were proven; see TestPreflightsProvenInNormalBuilds).
func TestProbeBuildProvesPreflights(t *testing.T) {
	if !PreflightProbeBuild() {
		t.Fatal("the probe build does not report the tag")
	}
	for _, m := range []pkgid.Manager{pkgid.Apt, pkgid.Dnf, pkgid.Pacman} {
		if !driver(t, m).PreflightProven() {
			t.Errorf("%s not proven in the probe build", m)
		}
	}
}
