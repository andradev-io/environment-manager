package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	idot "github.com/andradev-io/environment-manager/internal/dotfiles"
)

// link and unlink refuse while another envmgr holds the dotfiles lock and
// write nothing; status and --dry-run still work.
func TestLinkRefusedWhileLocked(t *testing.T) {
	sandbox(t)
	r, home := repo(t), t.TempDir()
	must(t, "register", r)
	unlock, err := idot.Store{Dir: os.Getenv("ENVMGR_HOME")}.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, args := range [][]string{{"link", "--home", home, "--copy"}, {"unlink", "--home", home}} {
		_, _, err := run(t, args...)
		if err == nil || !strings.Contains(err.Error(), "another envmgr") {
			t.Fatalf("%v while locked: %v", args, err)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Fatalf("written while locked: %v", entries)
	}
	must(t, "status", "--home", home)
	if out := must(t, "link", "--home", home, "--dry-run", "--copy"); !strings.Contains(out, "would-copied") {
		t.Fatalf("dry run while locked:\n%s", out)
	}
	unlock()
	must(t, "link", "--home", home, "--copy")
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal("not linked after the lock was released")
	}
}
