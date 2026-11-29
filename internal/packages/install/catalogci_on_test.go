//go:build envmgr_catalogci

package install

import (
	"strings"
	"testing"
)

// The catalog CI build: --yes with --catalog runs, but only with CI=true,
// and says that it is a CI build.
func TestCatalogCIBuildAllowsYesWithCatalog(t *testing.T) {
	if !catalogCIBuild {
		t.Fatal("the tag is set but catalogCIBuild is false")
	}
	w, p := ciRun(t, true)
	if len(p.Steps()) == 0 || !strings.Contains(strings.Join(p.Warnings(), "\n"), "catalog CI build") {
		t.Fatalf("steps %q warnings %q", argvs(p), p.Warnings())
	}
	if rep := w.run(p); itemOf(t, rep.Items, "jq").Outcome != Installed {
		t.Errorf("%+v", rep.Items)
	}
	w, p = ciRun(t, false)
	if len(p.Steps()) != 0 {
		t.Errorf("without CI=true: steps %q", argvs(p))
	}
	_ = w
}
