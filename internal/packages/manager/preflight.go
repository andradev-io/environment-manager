package manager

// The preflight of each root manager is proven only in the change in which
// its container test shows it working, refusals included (phase 5 plan,
// section 3.4, assertions I6 and I7). Until then the driver installs
// nothing: the engine shows its entries as manual. Set one of these to true
// only in that change.
const (
	aptPreflightProven    = false
	dnfPreflightProven    = false
	pacmanPreflightProven = false
)

// PreflightProbeBuild reports whether this binary was built with the tag
// envmgr_preflightprobe, which treats every preflight as proven. A caller
// shows a warning when it is set; release binaries never have it.
func PreflightProbeBuild() bool { return preflightProbeBuild }
