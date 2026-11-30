//go:build envmgr_preflightprobe

package manager

// preflightProbeBuild is true only in a build compiled with
// "-tags envmgr_preflightprobe", which container tests use to prove the apt,
// dnf and pacman preflights (phase 5 plan, section 3.4). Such a build is
// never published: a test fails if a release workflow mentions the tag.
const preflightProbeBuild = true
