package packages

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// -o through a junction into the input folder is refused. The junction is
// made in the test's temp folder only.
func TestCatalogBuildRefusesAJunctionIntoItsInput(t *testing.T) {
	w := newWorld(t)
	dir, retired := copySources(t)
	j := filepath.Join(t.TempDir(), "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", j, dir).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	defer os.Remove(j)
	r := w.run("packages", "catalog", "build", dir, "-o", filepath.Join(j, "index.json"), "--id", "x", "--revision", "1", "--generated", "2026-11-29T00:00:00Z", "--retired", retired)
	if r.code != 2 {
		t.Fatalf("junction: %d %q", r.code, r.msg())
	}
	if _, err := os.Stat(filepath.Join(dir, "index.json")); err == nil {
		t.Fatal("index written into the input folder")
	}
}
