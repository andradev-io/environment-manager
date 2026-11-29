package dotfiles

// Regression tests for the tester's round 1 findings (F2, F3, F4, F6; F1 is in
// fx_round1_windows_test.go). Everything is under t.TempDir(); the "real home"
// of these tests is a fake one (world.realHome) that $HOME names.

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// surviving lists the contents of dest and of every backup next to it.
func surviving(t *testing.T, dest string) []string {
	t.Helper()
	var out []string
	if b, err := os.ReadFile(dest); err == nil {
		out = append(out, string(b))
	}
	baks, _ := filepath.Glob(dest + ".envmgr-bak-*")
	for _, b := range baks {
		if c, err := os.ReadFile(b); err == nil {
			out = append(out, string(c))
		}
	}
	return out
}

func holds(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}

// F2: copy mode, killed after the intent / parents / backup, then the user puts
// their own file at the destination. envmgr must not adopt it as its copy.
func TestInterruptedCopyNeverAdoptsUserFile(t *testing.T) {
	for _, original := range []bool{false, true} {
		for _, stage := range []string{"intent", "parents", "backup"} {
			name := map[bool]string{false: "no-original/", true: "original/"}[original] + stage
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				dest := filepath.Join(w.home, ".newrc")
				if original {
					write(t, dest, "# mine")
				}
				m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.newrc"}}}
				store := Store{Dir: w.envmgr}
				fired := false
				o := w.opts(Options{Copy: true, Save: store.SaveApplied})
				o.fault = stopAt(stage, 1, &fired)
				items, err := w.plan(m, Applied{})
				if err != nil {
					t.Fatal(err)
				}
				var mem Applied
				Apply(items, &mem, o)
				if !fired {
					t.Skip("stage not reached")
				}
				// the user writes their own file where the copy was going
				if _, err := os.Lstat(dest); err == nil && !original {
					t.Fatal("setup: dest exists")
				}
				wroteOwn := false
				if _, err := os.Lstat(dest); err != nil {
					write(t, dest, "MY OWN FILE")
					wroteOwn = true
				}
				applied, _ := store.LoadApplied()
				if items, err = w.plan(m, applied); err != nil {
					t.Fatal(err)
				}
				Apply(items, &applied, w.opts(Options{Copy: true, Save: store.SaveApplied}))
				applied, _ = store.LoadApplied()
				Unlink(&applied, true, true, w.opts(Options{}))
				got := surviving(t, dest)
				want := []string{}
				if original {
					want = append(want, "# mine")
				}
				if wroteOwn {
					want = append(want, "MY OWN FILE")
				}
				for _, s := range want {
					if !holds(got, s) {
						t.Errorf("%q lost; left: %q", s, got)
					}
				}
			})
		}
	}
}

// F3: a temp path envmgr cannot show it made is never removed.
func TestSettleLeavesForeignTemps(t *testing.T) {
	t.Run("user folder with the temp name", func(t *testing.T) {
		w := newWorld(t)
		dest := filepath.Join(w.home, ".newrc")
		tmp := dest + ".envmgr-tmp"
		write(t, filepath.Join(tmp, "notes"), "precious")
		rec := AppliedLink{Dest: dest, Intent: &Intent{Src: filepath.Join(w.repo, ".zshrc"), Mode: "copy", Tmp: tmp, Real: dest}}
		applied := Applied{Links: []AppliedLink{rec}}
		Unlink(&applied, true, false, w.opts(Options{}))
		if b, _ := os.ReadFile(filepath.Join(tmp, "notes")); string(b) != "precious" {
			t.Fatal("unlink removed a folder envmgr did not make")
		}
		applied = Applied{Links: []AppliedLink{rec}}
		items, err := w.plan(Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.newrc"}}}, applied)
		if err != nil {
			t.Fatal(err)
		}
		Apply(items, &applied, w.opts(Options{Copy: true}))
		if b, _ := os.ReadFile(filepath.Join(tmp, "notes")); string(b) != "precious" {
			t.Fatal("link removed a folder envmgr did not make")
		}
	})
	for name, pick := range map[string]func(w world) string{
		"~/.ssh":         func(w world) string { return w.ssh },
		"the repository": func(w world) string { return w.repo },
		"home":           func(w world) string { return w.home },
	} {
		t.Run("hand-edited temp naming "+name, func(t *testing.T) {
			w := newWorld(t)
			check := w.guarded(t)
			dest := filepath.Join(w.home, ".newrc2")
			applied := Applied{Links: []AppliedLink{{Dest: dest, Intent: &Intent{Src: filepath.Join(w.repo, ".zshrc"), Mode: "copy", Tmp: pick(w)}}}}
			Unlink(&applied, true, true, w.opts(Options{}))
			if _, err := os.Stat(w.home); err != nil {
				t.Fatal("home removed")
			}
			check()
		})
	}
	t.Run("swapped parent", func(t *testing.T) {
		w := newWorld(t)
		p := filepath.Join(w.home, "p")
		dest := filepath.Join(p, "x")
		os.MkdirAll(p, 0o755)
		other := filepath.Join(w.root, "other")
		write(t, filepath.Join(other, "x.envmgr-tmp", "notes"), "someone else's")
		rec := AppliedLink{Dest: dest, Intent: &Intent{Src: filepath.Join(w.repo, ".zshrc"), Mode: "copy", Tmp: dest + ".envmgr-tmp", Real: dest}}
		os.Remove(p)
		if runtime.GOOS == "windows" {
			junction(t, p, other)
		} else {
			canSymlink(t)
			symlink(t, other, p)
		}
		before := snapshot(t, other)
		applied := Applied{Links: []AppliedLink{rec}}
		items, err := w.plan(Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/p/x"}}}, applied)
		if err != nil {
			t.Fatal(err)
		}
		Apply(items, &applied, w.opts(Options{Copy: true}))
		applied = Applied{Links: []AppliedLink{rec}}
		Unlink(&applied, true, true, w.opts(Options{}))
		sameSnapshot(t, "swapped-to folder", before, snapshot(t, other))
	})
}

// F4: $HOME follows --home, and the real home is protected too.
func TestHomeVariablesFollowHome(t *testing.T) {
	w := newWorld(t)
	for _, v := range []string{"$HOME/x", "${HOME}/x", "$USERPROFILE/x"} {
		got, err := ExpandDest(v, w.home, w.env)
		if err != nil || !samePath(got, filepath.Join(w.home, "x")) {
			t.Errorf("%s = %s (%v), want under --home %s", v, got, err, w.home)
		}
	}
	noEnv := func(string) string { return "" }
	for name, c := range map[string]struct {
		dest  func(w world) string
		apply bool // safe to try with the old code (stays in temp folders)
	}{
		"$HOME":               {func(world) string { return "$HOME" }, true},
		"the real home":       {func(w world) string { return w.realHome }, true},
		"above the real home": {func(w world) string { return filepath.Dir(w.realHome) }, false},
		"real home tools":     {func(w world) string { return ToolsDir(w.realHome, runtime.GOOS, noEnv) }, true},
		"above real tools":    {func(w world) string { return filepath.Dir(ToolsDir(w.realHome, runtime.GOOS, noEnv)) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			check := w.guarded(t)
			d := filepath.ToSlash(c.dest(w))
			items, err := w.plan(Manifest{Links: []Link{{Src: ".zshrc", Dest: d}}}, Applied{})
			if err == nil && items[0].State != stateRefused {
				t.Errorf("%s planned as %s", d, items[0].State)
			}
			if err == nil && c.apply {
				var applied Applied
				Apply(items, &applied, w.opts(Options{Copy: true}))
			}
			check()
		})
	}
}

// F6: a backup path in the record must be one envmgr makes for that
// destination (<dest>.envmgr-bak-*, next to it).
func TestHandEditedBackupIsNotMoved(t *testing.T) {
	w := newWorld(t)
	dest := filepath.Join(w.home, ".zshrc")
	keys := filepath.Join(w.ssh, "authorized_keys")
	for _, rec := range []AppliedLink{
		{Src: filepath.Join(w.repo, ".zshrc"), Dest: dest, Mode: "symlink", Backup: keys},
		{Src: filepath.Join(w.repo, ".zshrc"), Dest: dest, Mode: "copy", Backup: keys},
	} {
		check := w.guarded(t)
		applied := Applied{Links: []AppliedLink{rec}}
		Unlink(&applied, true, true, w.opts(Options{}))
		check()
		if _, err := os.Lstat(dest); err == nil {
			t.Fatalf("%s was restored from %s", dest, keys)
		}
	}
	// an intent naming a foreign backup is not adopted as the original either
	applied := Applied{Links: []AppliedLink{{Dest: dest, Intent: &Intent{Src: filepath.Join(w.repo, ".zshrc"), Mode: "copy", Backup: keys}}}}
	check := w.guarded(t)
	Unlink(&applied, true, true, w.opts(Options{}))
	check()
}
