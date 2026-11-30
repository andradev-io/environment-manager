package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
)

func TestGroupsFile(t *testing.T) {
	w := debianWorld(t)
	if g, warn, err := RememberedGroups(w.svc); g != nil || warn != "" || err != nil {
		t.Fatalf("no file: %q %q %v", g, warn, err)
	}
	// A confirmed run with --group and Save writes them.
	req := w.file(repoPackages, "base", "dev")
	w.run(w.prepare(req, Options{Save: true}))
	g, _, err := RememberedGroups(w.svc)
	if err != nil || !slices.Equal(g, []string{"base", "dev"}) {
		t.Fatalf("groups %q %v", g, err)
	}
	fi, _ := os.Stat(filepath.Join(w.home, GroupsFile))
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	// Without Save nothing changes.
	w.run(w.prepare(w.file(repoPackages, "base"), Options{}))
	if g, _, _ := RememberedGroups(w.svc); !slices.Equal(g, []string{"base", "dev"}) {
		t.Errorf("groups %q", g)
	}
	// --plan never writes.
	w.run(w.prepare(w.file(repoPackages, "dev"), Options{Save: true, PlanOnly: true}))
	if g, _, _ := RememberedGroups(w.svc); !slices.Equal(g, []string{"base", "dev"}) {
		t.Errorf("groups after --plan %q", g)
	}
	// Strict reading.
	for name, doc := range map[string]string{
		"unknown key":   `{"version":1,"groups":["a"],"x":1}`,
		"version":       `{"version":2,"groups":["a"]}`,
		"bad name":      `{"version":1,"groups":["A B"]}`,
		"twice":         `{"version":1,"groups":["a","a"]}`,
		"duplicate key": `{"version":1,"groups":["a"],"groups":["b"]}`,
		"no groups":     `{"version":1}`,
	} {
		if err := os.WriteFile(filepath.Join(w.home, GroupsFile), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		if g, _, err := RememberedGroups(w.svc); err == nil {
			t.Errorf("%s: accepted %q", name, g)
		}
	}
}

// Groups kept inside the dotfiles repository are not trusted.
func TestGroupsInsideTheRepository(t *testing.T) {
	w := debianWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(repo, "home")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (dotfiles.Store{Dir: inside}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	if err := writeGroups(inside, []string{"base"}); err != nil {
		t.Fatal(err)
	}
	w.svc.HomeDir = inside
	g, warn, err := RememberedGroups(w.svc)
	if g != nil || err != nil || !strings.Contains(warn, "not used") {
		t.Errorf("%q %q %v", g, warn, err)
	}
}

// A state file that is a link is neither read nor written through.
func TestStateFilesRefuseLinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"version":1,"groups":["a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, GroupsFile)
	if err := os.Symlink(target, link); err != nil {
		t.Skip("cannot make a symbolic link here:", err)
	}
	if _, err := readState(link); !errors.Is(err, errNotStateFile) {
		t.Errorf("read through a link: %v", err)
	}
	if err := writeState(link, []byte("{}")); !errors.Is(err, errNotStateFile) {
		t.Errorf("wrote through a link: %v", err)
	}
	data, _ := os.ReadFile(target)
	if string(data) != `{"version":1,"groups":["a"]}` {
		t.Errorf("the target changed: %s", data)
	}
	lock := filepath.Join(dir, LockFile)
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	if _, err := takeLock(dir); err == nil {
		t.Error("the lock followed a link")
	}
}

// On Unix a state file someone else may write is not trusted.
func TestStateFileWritableByOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("owners and modes are not checked on Windows")
	}
	p := filepath.Join(t.TempDir(), GroupsFile)
	if err := os.WriteFile(p, []byte(`{"version":1,"groups":["a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := readState(p); !errors.Is(err, errNotStateFile) {
		t.Errorf("read a world-writable file: %v", err)
	}
}

// Two installs at once: the second is refused at once, naming the lock;
// --plan takes no lock; Close and Run release it.
func TestInstallLock(t *testing.T) {
	w := debianWorld(t)
	first := w.prepare(names("jq"), Options{})
	_, err := w.host.Prepare(context.Background(), w.svc, names("jq"), Options{})
	if !errors.Is(err, ErrLocked) || ErrorCode(err) != exitcode.Refused || !strings.Contains(err.Error(), LockFile) {
		t.Fatalf("second: %v", err)
	}
	plan := w.prepare(names("jq"), Options{PlanOnly: true})
	if plan.Runnable() {
		t.Error("a --plan Prepared is runnable")
	}
	if rep := w.run(plan); len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
		t.Errorf("--plan ran %q", attached(w.m))
	}
	w.run(first)
	second := w.prepare(names("jq"), Options{})
	second.Close()
	second.Close()
	third := w.prepare(names("ripgrep"), Options{})
	third.Close()
}

// The real working folder: new, empty, 0700, removed.
func TestRealWorkDir(t *testing.T) {
	for _, elevated := range []bool{false, true} {
		dir, remove, err := newWorkDir(elevated)
		if err != nil {
			t.Fatal(err)
		}
		// An unelevated test process cannot list the admin-only folder it
		// made (that is the point); everything else can.
		if !elevated || runtime.GOOS != "windows" || isElevatedProcess() {
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Errorf("not an empty folder: %v %v", entries, err)
			}
		}
		if runtime.GOOS != "windows" {
			fi, _ := os.Stat(dir)
			if fi.Mode().Perm() != 0o700 {
				t.Errorf("mode %v", fi.Mode())
			}
		}
		if elevated && runtime.GOOS == "windows" {
			checkAdminOnly(t, dir)
			if !isElevatedProcess() {
				makeRemovable(t, dir)
			}
		}
		remove()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("not removed: %v", err)
		}
	}
}
