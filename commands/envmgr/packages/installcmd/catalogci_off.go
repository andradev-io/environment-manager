//go:build !envmgr_catalogci

package installcmd

// catalogCIBuild is false in every normal build, release binaries included:
// --yes with a --catalog index is refused (exit 2). See catalogci_on.go.
const catalogCIBuild = false
