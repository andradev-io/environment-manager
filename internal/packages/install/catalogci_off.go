//go:build !envmgr_catalogci

package install

// catalogCIBuild is false in every normal build, release binaries included:
// a --catalog index always needs a person (no --yes). Only a build compiled
// with the tag envmgr_catalogci (catalogci.go) sets it. Nothing at run time
// can change it: no flag, file or environment variable.
const catalogCIBuild = false
