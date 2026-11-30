//go:build !envmgr_preflightprobe

package manager

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// TestPreflightsProvenInNormalBuilds: in every build without the probe tag
// (releases included) the probe tag is off, and apt, dnf and pacman still
// need their exact-name check and count as proven: by the constants in
// preflight.go (proven by the container jobs on 2026-11-29), not by the tag.
func TestPreflightsProvenInNormalBuilds(t *testing.T) {
	if PreflightProbeBuild() {
		t.Fatal("a normal build reports the probe tag")
	}
	for _, m := range []pkgid.Manager{pkgid.Apt, pkgid.Dnf, pkgid.Pacman} {
		d := driver(t, m)
		if !d.PreflightRequired() {
			t.Errorf("%s needs no exact-name check in a normal build", m)
		}
		if !d.PreflightProven() {
			t.Errorf("%s preflight not proven in a normal build", m)
		}
	}
}
