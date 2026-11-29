//go:build envmgr_catalogci

package installcmd

// catalogCIBuild mirrors internal/packages/install's constant of the same
// name (the engine does not export it): true only in a build compiled with
// "-tags envmgr_catalogci". There, with CI=true, --yes is allowed with a
// --catalog index (not with someone else's file, never with --expect-plan).
// The engine enforces the rule itself; the command only must not refuse
// what the engine allows. TestCatalogCIBuildMatchesTheEngine checks that the
// two agree.
const catalogCIBuild = true
