package packages

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
)

// A package file reached through a junction (which needs no privilege,
// unlike a symbolic link) into the repository is a repository file.
// Junctions are made inside the test's temp folder only.
func TestRepoFileThroughJunction(t *testing.T) {
	s, _ := testService(t)
	repo := t.TempDir()
	register(t, s.HomeDir, repo)
	writeFile(t, filepath.Join(repo, "sub", "p.yaml"), privateFile)
	link := filepath.Join(t.TempDir(), "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(repo, "sub")).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	defer os.Remove(link)
	res, err := s.PlanDetailed(bg, Request{File: filepath.Join(link, "p.yaml"), Policy: pkgfile.Private}, manager.Mode{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Plan.RepoFile {
		t.Fatalf("file through a junction into the repository: RepoFile false (notes %q)", res.Notes)
	}
}
