//go:build envmgr_preflightprobe

package manager

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// TestProbeBuildProvesPreflights: only the probe build treats the apt, dnf
// and pacman preflights as proven.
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
