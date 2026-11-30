//go:build !envmgr_catalogci

package install

import "testing"

// A normal build (releases included): --yes with --catalog installs
// nothing, CI=true or not.
func TestCatalogNeedsAPersonInNormalBuilds(t *testing.T) {
	if catalogCIBuild {
		t.Fatal("a normal build reports the catalog CI tag")
	}
	for _, ci := range []bool{false, true} {
		w, p := ciRun(t, ci)
		if len(p.Steps()) != 0 || len(w.m.queries) != 0 {
			t.Errorf("CI=%v: steps %q", ci, argvs(p))
		}
		if rep := w.run(p); len(w.m.attachs) != 0 || rep.ExitCode() != 3 {
			t.Errorf("CI=%v: ran %q", ci, attached(w.m))
		}
	}
}
