package hook

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// Regression tests for how Apply writes a profile file (fix round 1, F7, F8).

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// A user file named <profile>.envmgr-tmp used to be overwritten and renamed
// over the profile.
func TestApplyKeepsUserFileNamedLikeTheOldTempFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	mine := p + ".envmgr-tmp"
	if err := os.WriteFile(p, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Apply(PlanInstall(p, "a\n", true, bashBlock(t))); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(mine); err != nil || string(b) != "mine\n" {
		t.Errorf("user file changed: %q %v", b, err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), BeginMarker) {
		t.Errorf("profile not written: %q", b)
	}
	if got := strings.Join(dirNames(t, dir), " "); got != ".bashrc .bashrc.envmgr-tmp" {
		t.Errorf("files left: %s", got)
	}
}

// If <profile>.envmgr-tmp is a symlink, its target used to be overwritten and
// the profile became that link.
func TestApplyDoesNotFollowASymlinkNamedLikeTheOldTempFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(p, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("victim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, p+".envmgr-tmp"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Apply(PlanInstall(p, "a\n", true, bashBlock(t))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "victim\n" {
		t.Errorf("symlink target overwritten: %q", b)
	}
	if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("profile became a link: %v %v", fi, err)
	}
	if fi, err := os.Lstat(p + ".envmgr-tmp"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("user link removed: %v %v", fi, err)
	}
}

// The new content keeps the old file's mode.
func TestApplyKeepsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not kept on Windows")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	if err := os.WriteFile(p, []byte("a\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := Apply(PlanInstall(p, "a\n", true, bashBlock(t))); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("mode: %v %v", fi.Mode(), err)
	}
}

// A read-only profile used to be replaced on Linux (Windows refused).
func TestApplyRefusesReadOnlyProfile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	if err := os.WriteFile(p, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	err := Apply(PlanInstall(p, "a\n", true, bashBlock(t)))
	if b, _ := os.ReadFile(p); string(b) != "a\n" {
		t.Fatalf("read-only profile rewritten: %q", b)
	}
	if !errors.Is(err, ErrNotWritable) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("Apply: %v", err)
	}
	if !errors.Is(CheckTarget(p), ErrNotWritable) {
		t.Errorf("CheckTarget: %v", CheckTarget(p))
	}
	if got := strings.Join(dirNames(t, dir), " "); got != ".bashrc" {
		t.Errorf("files left: %s", got)
	}
}

// A profile that is a dangling symlink used to be replaced by a regular file.
func TestApplyRefusesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	missing := filepath.Join(dir, "dotfiles", "bashrc")
	if err := os.Symlink(missing, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cur, exists, err := ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	err = Apply(PlanInstall(p, cur, exists, bashBlock(t)))
	if fi, lerr := os.Lstat(p); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling link replaced: %v %v", fi, lerr)
	}
	if _, serr := os.Stat(missing); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("link target created: %v", serr)
	}
	if !errors.Is(err, ErrNotWritable) || !strings.Contains(err.Error(), missing) {
		t.Errorf("Apply: %v", err)
	}
	if got := strings.Join(dirNames(t, dir), " "); got != ".bashrc" {
		t.Errorf("files left: %s", got)
	}
}

func TestCheckTargetAcceptsWritableAndMissing(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".bashrc")
	if err := CheckTarget(p); err != nil {
		t.Errorf("missing file: %v", err)
	}
	if err := CheckTarget(filepath.Join(dir, "sub", "p.ps1")); err != nil {
		t.Errorf("missing folder: %v", err)
	}
	if err := os.WriteFile(p, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckTarget(p); err != nil {
		t.Errorf("writable file: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(p, link); err == nil {
		if err := CheckTarget(link); err != nil {
			t.Errorf("live link: %v", err)
		}
	}
}
