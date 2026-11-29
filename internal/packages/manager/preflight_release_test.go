//go:build !envmgr_preflightprobe

package manager

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// TestPreflightsUnprovenInNormalBuilds: in every build without the probe tag
// (releases included) apt, dnf and pacman are not proven, so the engine
// installs nothing with them.
func TestPreflightsUnprovenInNormalBuilds(t *testing.T) {
	if PreflightProbeBuild() {
		t.Fatal("a normal build reports the probe tag")
	}
	for _, m := range []pkgid.Manager{pkgid.Apt, pkgid.Dnf, pkgid.Pacman} {
		if driver(t, m).PreflightProven() {
			t.Errorf("%s preflight proven in a normal build", m)
		}
	}
}
