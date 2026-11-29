//go:build envmgr_catalogci

package install

// catalogCIBuild is true only in a build compiled with
// "-tags envmgr_catalogci" (phase 5 plan, section 2, "Catalog CI build"):
// there, and only when the environment has CI=true, an unattended run may
// install from a --catalog index (not from someone else's file, and never
// with --expect-plan). Such a build runs contributor-chosen ids, so it is
// only for throwaway CI runners with no secrets and is never published: a
// test fails if a release workflow, the Makefile or a release script
// mentions the tag.
const catalogCIBuild = true
