//go:build !envmgr_preflightprobe

package manager

// preflightProbeBuild is false in every normal build, release binaries
// included. Only a test build compiled with the tag envmgr_preflightprobe
// (preflight_probe.go) sets it, so that container tests can run the apt, dnf
// and pacman preflights and installs before they are proven (phase 5 plan,
// section 3.4). Nothing at run time can change it: no flag, file or
// environment variable.
const preflightProbeBuild = false
