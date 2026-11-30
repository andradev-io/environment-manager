package manager

// The preflight of each root manager counts as proven only from the change in
// which its container test showed it working, refusals included (phase 5
// plan, section 3.4, assertions I6 and I7). A driver whose preflight is not
// proven installs nothing: the engine shows its entries as manual. Only this
// file sets these constants (TestProbeTagFiles).
//
// Proven on 2026-11-29 with scripts/ci/packages in containers: apt on Debian
// trixie and Ubuntu 26.04 (I6; virtual packages are not listed by apt-cache
// pkgnames), dnf on Fedora 45 and pacman on Arch 20261122 (I7). The images
// are pinned in scripts/ci/packages/images.sh.
const (
	aptPreflightProven    = true
	dnfPreflightProven    = true
	pacmanPreflightProven = true
)

// PreflightProbeBuild reports whether this binary was built with the tag
// envmgr_preflightprobe, which treats every preflight as proven. A caller
// shows a warning when it is set; release binaries never have it.
func PreflightProbeBuild() bool { return preflightProbeBuild }
