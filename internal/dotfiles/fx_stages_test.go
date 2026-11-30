package dotfiles

// Fault-injection tests for items 3, 4 and 9 (interrupted link, interrupted
// copy, failed restore) and a few unlink checks. They use the unexported
// Options.fault hook, so they did not compile before the fix.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stopAt stops dead (as a killed process) at the n-th time stage is reached.
func stopAt(stage string, n int, fired *bool) func(string) error {
	seen := 0
	return func(s string) error {
		if s != stage {
			return nil
		}
		seen++
		if seen == n {
			*fired = true
			return errStop
		}
		return nil
	}
}

func twoEntryWorld(t *testing.T) (world, Manifest) {
	t.Helper()
	w := newWorld(t)
	write(t, filepath.Join(w.repo, "nvim", "init.lua"), "-- nvim")
	write(t, filepath.Join(w.repo, "nvim", "lua", "x.lua"), "-- x")
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	write(t, filepath.Join(w.home, ".config", "nvim", "mine.lua"), "-- mine")
	return w, Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}, {Src: "nvim", Dest: "~/.config/nvim"}}}
}

func originalsBack(t *testing.T, w world) {
	t.Helper()
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# mine" {
		t.Errorf(".zshrc = %q, want the original", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".config", "nvim", "mine.lua")); string(b) != "-- mine" {
		t.Errorf("nvim/mine.lua = %q, want the original", b)
	}
	for _, pat := range []string{"*" + tmpSuffix + "*", "*.envmgr-bak-*"} {
		for _, dir := range []string{w.home, filepath.Join(w.home, ".config")} {
			if left, _ := filepath.Glob(filepath.Join(dir, pat)); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		}
	}
}

func TestInterruptedLinkConverges(t *testing.T) {
	stages := []struct {
		name string
		n    int
	}{
		{"intent", 1}, {"backup", 1}, {"parents", 1}, {"copy", 1}, {"place", 1},
		{"intent", 2}, {"backup", 2}, {"copy", 3}, {"place", 2},
	}
	for _, copyMode := range []bool{true, false} {
		for _, st := range stages {
			for _, finish := range []string{"link", "unlink"} {
				name := fmt.Sprintf("%s/%s#%d/then-%s", map[bool]string{true: "copy", false: "link"}[copyMode], st.name, st.n, finish)
				t.Run(name, func(t *testing.T) {
					if !copyMode {
						canSymlink(t)
					}
					w, m := twoEntryWorld(t)
					repoBefore := snapshot(t, w.repo)
					store := Store{Dir: w.envmgr}
					fired := false
					o := w.opts(Options{Copy: copyMode, Save: store.SaveApplied})
					o.fault = stopAt(st.name, st.n, &fired)
					items, err := w.plan(m, Applied{})
					if err != nil {
						t.Fatal(err)
					}
					var mem Applied
					Apply(items, &mem, o)
					if !fired {
						t.Skip("stage not reached in this mode")
					}
					// a new process sees only what was saved
					applied, err := store.LoadApplied()
					if err != nil {
						t.Fatal(err)
					}
					items, err = w.plan(m, applied)
					if err != nil {
						t.Fatal(err)
					}
					interrupted := 0
					for _, it := range items {
						if it.State == StateInterrupted {
							interrupted++
						}
					}
					if interrupted != 1 {
						t.Errorf("want one interrupted entry, plan: %+v", items)
					}
					if finish == "link" {
						for _, a := range Apply(items, &applied, w.opts(Options{Copy: copyMode, Save: store.SaveApplied})) {
							if a.Err != nil {
								t.Fatalf("completing: %s %v", a.Item.Dest, a.Err)
							}
						}
						items, _ = w.plan(m, applied)
						for _, it := range items {
							if it.State != StateOK && it.State != StateCopied {
								t.Fatalf("after completing: %s is %s", it.Dest, it.State)
							}
						}
						if applied, err = store.LoadApplied(); err != nil {
							t.Fatal(err)
						}
					}
					for _, a := range Unlink(&applied, true, true, w.opts(Options{})) {
						if a.Err != nil {
							t.Errorf("unlink %s: %v", a.Item.Dest, a.Err)
						}
					}
					originalsBack(t, w)
					if len(applied.Links) != 0 {
						t.Errorf("record not cleared: %+v", applied)
					}
					sameSnapshot(t, "repository", repoBefore, snapshot(t, w.repo))
				})
			}
		}
	}
}

// Item 9: the write fails and so does putting the original back; the path
// must be reported, recorded, and the next run must still restore it.
func TestRestoreFailureIsReportedAndRecorded(t *testing.T) {
	w, m := twoEntryWorld(t)
	m.Links = m.Links[:1]
	store := Store{Dir: w.envmgr}
	o := w.opts(Options{Copy: true, Save: store.SaveApplied})
	o.fault = func(s string) error {
		switch s {
		case "parents":
			return errors.New("injected: write failed")
		case "restore":
			return errors.New("injected: rename failed")
		}
		return nil
	}
	items, err := w.plan(m, Applied{})
	if err != nil {
		t.Fatal(err)
	}
	var mem Applied
	a := Apply(items, &mem, o)[0]
	if a.Err == nil || a.Backup == "" || !strings.Contains(a.Err.Error(), a.Backup) {
		t.Fatalf("failure must name the backup: %+v", a)
	}
	if b, _ := os.ReadFile(a.Backup); string(b) != "# mine" {
		t.Fatalf("backup %s holds %q", a.Backup, b)
	}
	saved, _ := store.LoadApplied()
	if len(saved.Links) != 1 || !recordKeeps(saved.Links[0], a.Backup) {
		t.Fatalf("backup not recorded: %+v", saved)
	}
	if items, _ := w.plan(m, saved); items[0].State != StateInterrupted || !strings.Contains(items[0].Detail, a.Backup) {
		t.Fatalf("next status: %+v", items[0])
	}
	for _, u := range Unlink(&saved, true, true, w.opts(Options{})) {
		if u.Err != nil {
			t.Fatal(u.Err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# mine" {
		t.Fatalf("not restored: %q", b)
	}
}

// Items 4 and 9 on every OS: a directory copy that fails half way leaves no
// partial destination and puts the original back.
func TestCopyHalfWayInjected(t *testing.T) {
	w, m := twoEntryWorld(t)
	m.Links = m.Links[1:]
	n := 0
	o := w.opts(Options{Copy: true})
	o.fault = func(s string) error {
		if s == "copy" {
			if n++; n == 2 {
				return errors.New("injected: disk full")
			}
		}
		return nil
	}
	items, err := w.plan(m, Applied{})
	if err != nil {
		t.Fatal(err)
	}
	var applied Applied
	if a := Apply(items, &applied, o)[0]; a.Err == nil || a.Backup != "" {
		t.Fatalf("want a failure with the original back in place: %+v", a)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".config", "nvim", "mine.lua")); string(b) != "-- mine" {
		t.Fatalf("original not back: %q", b)
	}
	if _, err := os.Stat(filepath.Join(w.home, ".config", "nvim", "init.lua")); err == nil {
		t.Fatal("partial copy mixed into the original")
	}
	if left, _ := filepath.Glob(filepath.Join(w.home, ".config", "*"+tmpSuffix+"*")); len(left) > 0 {
		t.Fatalf("temp copy left: %v", left)
	}
	if len(applied.Links) != 0 {
		t.Fatalf("record kept after a clean failure: %+v", applied)
	}
}

// A file with a temp-like name that envmgr did not make is never touched: the
// copy goes to its own <dest>.envmgr-tmp-<random> name.
func TestForeignTempIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	tmp := filepath.Join(w.home, ".zshrc"+tmpSuffix)
	write(t, tmp, "not envmgr's")
	m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}}}
	var applied Applied
	if acts := w.link(t, m, &applied, true); acts[0].Err != nil {
		t.Fatal(acts[0].Err)
	}
	if b, _ := os.ReadFile(tmp); string(b) != "not envmgr's" {
		t.Fatalf("foreign temp changed: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# zsh" {
		t.Fatalf("copy: %q", b)
	}
}

// Records written before this fix (no intent, others or real fields) load.
func TestOldRecordFileLoads(t *testing.T) {
	w := newWorld(t)
	dest := filepath.Join(w.home, ".zshrc")
	bak := dest + ".envmgr-bak-20250101-000000"
	write(t, bak, "# mine")
	write(t, dest, "# zsh")
	old := fmt.Sprintf(`{
  "links": [
    {
      "src": %q,
      "dest": %q,
      "mode": "copy",
      "backup": %q
    }
  ]
}
`, filepath.Join(w.repo, ".zshrc"), dest, bak)
	write(t, filepath.Join(w.envmgr, "dotfiles-applied.json"), old)
	applied, err := Store{Dir: w.envmgr}.LoadApplied()
	if err != nil || len(applied.Links) != 1 || applied.Links[0].Backup != bak {
		t.Fatalf("%+v %v", applied, err)
	}
	items, err := w.plan(Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}}}, applied)
	if err != nil || items[0].State != StateCopied {
		t.Fatalf("%+v %v", items, err)
	}
	for _, a := range Unlink(&applied, true, true, w.opts(Options{})) {
		if a.Err != nil {
			t.Fatal(a.Err)
		}
	}
	if b, _ := os.ReadFile(dest); string(b) != "# mine" {
		t.Fatalf("not restored: %q", b)
	}
}

// unlink checks the place again: a parent that now leads elsewhere is not
// emptied (envmgr never deletes what it did not create).
func TestUnlinkRefusesSwappedParent(t *testing.T) {
	w := newWorld(t)
	m := Manifest{Links: []Link{{Src: "keys", Dest: "~/p/x.conf"}}}
	var applied Applied
	for _, a := range w.link(t, m, &applied, true) {
		if a.Err != nil {
			t.Fatal(a.Err)
		}
	}
	p := filepath.Join(w.home, "p")
	other := filepath.Join(w.root, "other")
	write(t, filepath.Join(other, "x.conf"), "someone else's")
	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		junction(t, p, other)
	} else {
		canSymlink(t)
		symlink(t, other, p)
	}
	acts := Unlink(&applied, true, true, w.opts(Options{}))
	if acts[0].Op != "kept" {
		t.Errorf("op %s, want kept", acts[0].Op)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "x.conf")); string(b) != "someone else's" {
		t.Fatalf("removed through a swapped parent: %q", b)
	}
}

// Copy mode: a link inside a copied folder is copied when it stays inside
// that folder, and refused when it leads out of it.
func TestCopyModeLinksInsideFolder(t *testing.T) {
	canSymlink(t)
	w := newWorld(t)
	write(t, filepath.Join(w.repo, "nvim", "init.lua"), "-- nvim")
	symlink(t, "init.lua", filepath.Join(w.repo, "nvim", "alias.lua"))
	m := Manifest{Links: []Link{{Src: "nvim", Dest: "~/.config/nvim"}}}
	var applied Applied
	if a := w.link(t, m, &applied, true)[0]; a.Err != nil {
		t.Fatal(a.Err)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".config", "nvim", "alias.lua")); string(b) != "-- nvim" {
		t.Fatalf("alias in the copy reads %q", b)
	}

	w2 := newWorld(t)
	write(t, filepath.Join(w2.repo, "nvim", "init.lua"), "-- nvim")
	symlink(t, filepath.Join("..", ".zshrc"), filepath.Join(w2.repo, "nvim", "up"))
	var applied2 Applied
	if a := w2.link(t, m, &applied2, true)[0]; a.Err == nil {
		t.Fatal("a link leading out of the copied folder was copied")
	}
	if _, err := os.Lstat(filepath.Join(w2.home, ".config", "nvim")); err == nil {
		t.Fatal("destination written")
	}
}

// The plan shows where an entry really goes when a parent is a link.
func TestPlanShowsRealPath(t *testing.T) {
	canSymlink(t)
	w := newWorld(t)
	elsewhere := filepath.Join(w.home, "elsewhere")
	os.MkdirAll(elsewhere, 0o755)
	symlink(t, elsewhere, filepath.Join(w.home, "l"))
	items, err := w.plan(Manifest{Links: []Link{{Src: "keys", Dest: "~/l/k"}}}, Applied{})
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(items[0].Real, filepath.Join(elsewhere, "k")) || items[0].State != StateMissing {
		t.Fatalf("%+v", items[0])
	}
}
