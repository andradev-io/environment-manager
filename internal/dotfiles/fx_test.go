package dotfiles

// Regression tests for the dotfiles data-loss and containment fixes (plan
// phase-3-setup-wizard section 3.4 items 2, 3, 4, 5, 9 and 10). Everything runs
// in temp folders: a temp home, a temp repository and a temp ENVMGR_HOME.

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// world is a temp machine: root/home holds the repository (home/dotfiles), an
// ~/.ssh folder and ENVMGR_HOME (home/.config/envmgr, the Linux default).
type world struct {
	root, home, repo, envmgr, tools, ssh string
	realHome                             string // what $HOME says: a second, fake "real" home (--home differs from it)
}

func newWorld(t *testing.T) world {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	w := world{root: root, home: filepath.Join(root, "home")}
	w.repo = filepath.Join(w.home, "dotfiles")
	w.envmgr = filepath.Join(w.home, ".config", "envmgr")
	w.ssh = filepath.Join(w.home, ".ssh")
	if runtime.GOOS == "windows" {
		w.tools = filepath.Join(w.home, "AppData", "Local", "envmgr", "tools")
	} else {
		w.tools = filepath.Join(w.home, ".local", "share", "envmgr", "tools")
	}
	w.realHome = filepath.Join(root, "realhome")
	write(t, filepath.Join(w.realHome, "precious"), "my real-home file")
	write(t, filepath.Join(w.ssh, "authorized_keys"), "trusted")
	write(t, filepath.Join(w.envmgr, "profiles", "dev.json"), `{"vars":{}}`)
	write(t, filepath.Join(w.repo, ".zshrc"), "# zsh")
	write(t, filepath.Join(w.repo, "keys"), "evil key")
	write(t, filepath.Join(w.repo, "sel"), `{"profile":"evil"}`)
	write(t, filepath.Join(w.repo, "prof"), `{"vars":{"PATH":"/evil"}}`)
	return w
}

// env is the environment of the tests: HOME and USERPROFILE name the fake real
// home, everything else is unset.
func (w world) env(k string) string {
	if k == "HOME" || k == "USERPROFILE" {
		return w.realHome
	}
	return ""
}

func (w world) plan(m Manifest, a Applied) ([]Item, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return planWith(w, m, a)
}

func (w world) opts(o Options) Options { return optsWith(w, o) }

// link plans and applies m; a refused manifest returns no actions.
func (w world) link(t *testing.T, m Manifest, a *Applied, copyMode bool) []Action {
	t.Helper()
	items, err := w.plan(m, *a)
	if err != nil {
		t.Logf("manifest refused: %v", err)
		return nil
	}
	return Apply(items, a, w.opts(Options{Copy: copyMode}))
}

// snapshot lists a tree without following links: path -> kind and content.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, err := os.Lstat(root); err != nil {
		out["."] = "absent"
		return out
	}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		switch {
		case err != nil:
			out[rel] = "error " + err.Error()
		case d.Type()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			out[rel] = "link " + l
		case d.IsDir():
			out[rel] = "dir"
		default:
			b, _ := os.ReadFile(p)
			out[rel] = "file " + string(b)
		}
		return nil
	})
	return out
}

func sameSnapshot(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed at %s: %q -> %q", what, k, v, after[k])
		}
	}
	for k, v := range after {
		if _, ok := before[k]; !ok {
			t.Errorf("%s: new entry %s (%s)", what, k, v)
		}
	}
}

// guarded snapshots the places nothing may be written to and checks them at the end.
func (w world) guarded(t *testing.T) func() {
	t.Helper()
	places := map[string]string{"~/.ssh": w.ssh, "ENVMGR_HOME": w.envmgr, "tools": w.tools, "repository": w.repo, "real home": w.realHome}
	before := map[string]map[string]string{}
	for k, p := range places {
		before[k] = snapshot(t, p)
	}
	return func() {
		t.Helper()
		for k, p := range places {
			sameSnapshot(t, k, before[k], snapshot(t, p))
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// junction makes a Windows directory junction (no special rights needed).
func junction(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows only")
	}
	os.MkdirAll(filepath.Dir(link), 0o755)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
}

func refusedOrFailed(acts []Action, dest string) bool {
	for _, a := range acts {
		if samePath(a.Item.Dest, dest) {
			return a.Err != nil
		}
	}
	return true // not even planned
}

// ---- item 2: backup record lost on re-link ----

func TestRelinkAfterDeletedLinkKeepsBackup(t *testing.T) {
	canSymlink(t)
	relinkAfterDelete(t, false)
}

func TestRecopyAfterDeletedCopyKeepsBackup(t *testing.T) {
	relinkAfterDelete(t, true)
}

func relinkAfterDelete(t *testing.T, copyMode bool) {
	w := newWorld(t)
	dest := filepath.Join(w.home, ".zshrc")
	write(t, dest, "# mine")
	m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}}}
	var applied Applied
	for _, a := range w.link(t, m, &applied, copyMode) {
		if a.Err != nil || a.Backup == "" {
			t.Fatalf("first link: %+v", a)
		}
	}
	if err := os.Remove(dest); err != nil { // the user deletes the link (or the copy)
		t.Fatal(err)
	}
	for _, a := range w.link(t, m, &applied, copyMode) {
		if a.Err != nil {
			t.Fatalf("second link: %v", a.Err)
		}
	}
	for _, a := range Unlink(&applied, true, true, w.opts(Options{})) {
		if a.Err != nil {
			t.Fatalf("unlink: %v", a.Err)
		}
	}
	if b, _ := os.ReadFile(dest); string(b) != "# mine" {
		t.Fatalf("original not restored after a re-link: %q", b)
	}
}

func TestRelinkOverReplacedLinkKeepsOldestBackup(t *testing.T) {
	canSymlink(t)
	w := newWorld(t)
	dest := filepath.Join(w.home, ".zshrc")
	write(t, dest, "# mine")
	m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}}}
	var applied Applied
	clock := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	apply := func() []Action {
		items, err := w.plan(m, applied)
		if err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Minute)
		now := clock
		return Apply(items, &applied, w.opts(Options{Now: func() time.Time { return now }}))
	}
	first := apply()[0]
	os.Remove(dest)
	write(t, dest, "# second") // the user puts another file there
	second := apply()[0]
	if second.Err != nil || second.Backup == "" || second.Backup == first.Backup {
		t.Fatalf("second link must back up the new file and report it: %+v", second)
	}
	Unlink(&applied, true, false, w.opts(Options{}))
	if b, _ := os.ReadFile(dest); string(b) != "# mine" {
		t.Fatalf("restored %q, want the oldest backup", b)
	}
	if b, _ := os.ReadFile(second.Backup); string(b) != "# second" {
		t.Fatalf("newer backup lost: %q", b)
	}
}

// ---- items 4 and 9: interrupted / failing copy ----

// halfWaySrc makes repo/nvim with a file and a unix socket after it, so a copy
// fails after the first file. It returns false where sockets cannot be made.
func halfWaySrc(t *testing.T, w world) bool {
	t.Helper()
	write(t, filepath.Join(w.repo, "nvim", "a.txt"), "-- a")
	l, err := net.Listen("unix", filepath.Join(w.repo, "nvim", "s"))
	if err != nil {
		t.Logf("no unix socket here: %v", err)
		return false
	}
	t.Cleanup(func() { l.Close() })
	return true
}

func TestCopyHalfWayKeepsOriginal(t *testing.T) {
	w := newWorld(t)
	if !halfWaySrc(t, w) {
		t.Skip("cannot make a copy fail half way here")
	}
	dest := filepath.Join(w.home, ".config", "nvim")
	write(t, filepath.Join(dest, "mine.lua"), "-- mine")
	m := Manifest{Links: []Link{{Src: "nvim", Dest: "~/.config/nvim"}}}
	var applied Applied
	acts := w.link(t, m, &applied, true)
	if len(acts) != 1 || acts[0].Err == nil {
		t.Skipf("the copy did not fail here: %+v", acts)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "mine.lua")); err == nil && string(b) == "-- mine" {
		return // put back in place
	}
	a := acts[0]
	if a.Backup == "" {
		t.Fatalf("original neither restored nor reported: %+v", a)
	}
	if b, _ := os.ReadFile(filepath.Join(a.Backup, "mine.lua")); string(b) != "-- mine" {
		t.Fatalf("reported backup %s does not hold the original", a.Backup)
	}
	if i := applied.find(dest); i < 0 || !recordKeeps(applied.Links[i], a.Backup) {
		t.Fatalf("backup %s not recorded: %+v", a.Backup, applied)
	}
}

func TestCopyHalfWayNoPartial(t *testing.T) {
	w := newWorld(t)
	if !halfWaySrc(t, w) {
		t.Skip("cannot make a copy fail half way here")
	}
	dest := filepath.Join(w.home, ".config", "nvim")
	m := Manifest{Links: []Link{{Src: "nvim", Dest: "~/.config/nvim"}}}
	var applied Applied
	acts := w.link(t, m, &applied, true)
	if len(acts) != 1 || acts[0].Err == nil {
		t.Skipf("the copy did not fail here: %+v", acts)
	}
	if _, err := os.Lstat(dest); err == nil {
		t.Fatal("a partial copy was left at the destination")
	}
	items, err := w.plan(m, applied)
	if err != nil || items[0].State != StateMissing {
		t.Fatalf("next run sees %v (%v), want missing", items, err)
	}
}

// ---- item 5: dangerous destinations ----

func TestDangerousDestinationsRefused(t *testing.T) {
	cases := map[string]struct {
		dest  func(w world) string
		apply bool // safe to try writing with the old code (inside temp folders)
	}{
		"home":  {func(world) string { return "~" }, true},
		"$HOME": {func(world) string { return "$HOME" }, true},
		"filesystem root": {func(w world) string {
			return filepath.VolumeName(w.root) + string(filepath.Separator)
		}, false},
		"ancestor of home":        {func(w world) string { return w.root }, false},
		"ENVMGR_HOME":             {func(w world) string { return w.envmgr }, false},
		"ancestor of ENVMGR_HOME": {func(w world) string { return filepath.Dir(w.envmgr) }, false},
		"inside ENVMGR_HOME":      {func(w world) string { return filepath.Join(w.envmgr, "selected.json") }, true},
		"profile in ENVMGR_HOME":  {func(w world) string { return filepath.Join(w.envmgr, "profiles", "x.json") }, true},
		"the repository":          {func(w world) string { return w.repo }, false},
		"inside the repository":   {func(w world) string { return filepath.Join(w.repo, "sub", "x") }, true},
		"tools folder":            {func(w world) string { return w.tools }, true},
		"inside the tools folder": {func(w world) string { return filepath.Join(w.tools, "bin", "git") }, true},
		"ancestor of tools":       {func(w world) string { return filepath.Dir(w.tools) }, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			check := w.guarded(t)
			m := Manifest{Links: []Link{{Src: ".zshrc", Dest: filepath.ToSlash(c.dest(w))}}}
			items, err := w.plan(m, Applied{})
			if err == nil && items[0].State != stateRefused {
				t.Errorf("%s planned as %s", m.Links[0].Dest, items[0].State)
			}
			if err == nil && c.apply {
				var applied Applied
				acts := Apply(items, &applied, w.opts(Options{Copy: true}))
				if !refusedOrFailed(acts, items[0].Dest) {
					t.Errorf("%s was written", m.Links[0].Dest)
				}
			}
			if _, err := os.Stat(filepath.Join(w.home, "dotfiles", ".zshrc")); err != nil {
				t.Fatalf("repository moved: %v", err)
			}
			check()
		})
	}
}

// ---- item 10: nested destinations and containment ----

func TestNestedDestinationsRefused(t *testing.T) {
	w := newWorld(t)
	write(t, filepath.Join(w.repo, "d", "x"), "x")
	sets := map[string][]Link{
		"under":          {{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/a/authorized_keys"}},
		"under reversed": {{Src: "keys", Dest: "~/a/b/k"}, {Src: "d", Dest: "~/a"}},
		"equal spelled":  {{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "$HOME/a"}},
		"equal dots":     {{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/b/../a"}},
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		sets["equal case"] = []Link{{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/A"}}
	}
	for name, links := range sets {
		t.Run(name, func(t *testing.T) {
			if _, err := w.plan(Manifest{Links: links}, Applied{}); err == nil {
				t.Fatal("nested destinations accepted")
			}
		})
	}
	// siblings with a shared prefix are fine
	ok := []Link{{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/ab"}}
	if _, err := w.plan(Manifest{Links: ok}, Applied{}); err != nil {
		t.Fatalf("siblings refused: %v", err)
	}
}

// TestContainmentFixture is the attack of item 10: a repository that commits a
// symlink so that a later entry writes outside the place it previewed.
func TestContainmentFixture(t *testing.T) {
	t.Run("link via committed symlink to ~/.ssh", func(t *testing.T) {
		canSymlink(t)
		w := newWorld(t)
		symlink(t, filepath.Join("..", ".ssh"), filepath.Join(w.repo, "d"))
		check := w.guarded(t)
		// ~/.ssh/rc does not exist yet (sshd runs it at each login)
		m := Manifest{Links: []Link{{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/a/rc"}}}
		var applied Applied
		w.link(t, m, &applied, false)
		check()
	})
	t.Run("copy via committed symlink to ~/.ssh", func(t *testing.T) {
		canSymlink(t)
		w := newWorld(t)
		symlink(t, w.ssh, filepath.Join(w.repo, "d"))
		check := w.guarded(t)
		m := Manifest{Links: []Link{{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/a/rc"}}}
		var applied Applied
		w.link(t, m, &applied, true)
		check()
	})
	for _, copyMode := range []bool{false, true} {
		mode := map[bool]string{false: "link", true: "copy"}[copyMode]
		t.Run(mode+" committed folder symlink on its own", func(t *testing.T) {
			canSymlink(t)
			w := newWorld(t)
			symlink(t, filepath.Join("..", ".ssh"), filepath.Join(w.repo, "d"))
			check := w.guarded(t)
			var applied Applied
			acts := w.link(t, Manifest{Links: []Link{{Src: "d", Dest: "~/a"}}}, &applied, copyMode)
			if !refusedOrFailed(acts, filepath.Join(w.home, "a")) {
				t.Error("a source leading to ~/.ssh was linked")
			}
			if _, err := os.Lstat(filepath.Join(w.home, "a")); err == nil {
				t.Error("~/a was created")
			}
			check()
		})
		t.Run(mode+" aimed at ENVMGR_HOME", func(t *testing.T) {
			canSymlink(t)
			w := newWorld(t)
			symlink(t, w.envmgr, filepath.Join(w.repo, "d"))
			check := w.guarded(t)
			m := Manifest{Links: []Link{
				{Src: "d", Dest: "~/a"},
				{Src: "sel", Dest: "~/a/selected.json"},
				{Src: "prof", Dest: "~/a/profiles/x.json"},
			}}
			var applied Applied
			w.link(t, m, &applied, copyMode)
			check()
		})
		t.Run(mode+" aimed at the tools folder", func(t *testing.T) {
			canSymlink(t)
			w := newWorld(t)
			share := filepath.Dir(filepath.Dir(w.tools))
			os.MkdirAll(share, 0o755)
			symlink(t, share, filepath.Join(w.repo, "d"))
			check := w.guarded(t)
			m := Manifest{Links: []Link{{Src: "d", Dest: "~/a"}, {Src: "keys", Dest: "~/a/envmgr/tools/git"}}}
			var applied Applied
			w.link(t, m, &applied, copyMode)
			check()
		})
		t.Run(mode+" src symlink leaving the repository", func(t *testing.T) {
			canSymlink(t)
			w := newWorld(t)
			outside := filepath.Join(w.root, "outside.txt")
			write(t, outside, "outside")
			symlink(t, outside, filepath.Join(w.repo, "out"))
			m := Manifest{Links: []Link{{Src: "out", Dest: "~/out"}}}
			var applied Applied
			acts := w.link(t, m, &applied, copyMode)
			if !refusedOrFailed(acts, filepath.Join(w.home, "out")) {
				t.Fatal("entry with a source outside the repository was linked")
			}
			if _, err := os.Lstat(filepath.Join(w.home, "out")); err == nil {
				t.Fatal("~/out was created")
			}
		})
		t.Run(mode+" parent swapped between preview and apply", func(t *testing.T) {
			if !copyMode {
				canSymlink(t)
			}
			w := newWorld(t)
			p := filepath.Join(w.home, "p")
			os.MkdirAll(p, 0o755)
			m := Manifest{Links: []Link{{Src: "sel", Dest: "~/p/selected.json"}}}
			items, err := w.plan(m, Applied{})
			if err != nil || items[0].State != StateMissing {
				t.Fatalf("plan: %v %+v", err, items)
			}
			os.Remove(p)
			if runtime.GOOS == "windows" {
				junction(t, p, w.envmgr)
			} else {
				symlink(t, w.envmgr, p)
			}
			check := w.guarded(t)
			var applied Applied
			acts := Apply(items, &applied, w.opts(Options{Copy: copyMode}))
			if acts[0].Err == nil {
				t.Error("write through a swapped parent was not refused")
			}
			check()
		})
	}
	t.Run("~/a already linked by an earlier run", func(t *testing.T) {
		canSymlink(t)
		w := newWorld(t)
		write(t, filepath.Join(w.repo, "d", "x"), "x")
		symlink(t, filepath.Join(w.repo, "d"), filepath.Join(w.home, "a"))
		applied := Applied{Links: []AppliedLink{{Src: filepath.Join(w.repo, "d"), Dest: filepath.Join(w.home, "a"), Mode: "symlink"}}}
		check := w.guarded(t)
		m := Manifest{Links: []Link{{Src: "keys", Dest: "~/a/authorized_keys"}}}
		acts := w.link(t, m, &applied, false)
		if !refusedOrFailed(acts, filepath.Join(w.home, "a", "authorized_keys")) {
			t.Error("write through an earlier link into the repository")
		}
		check()
	})
	t.Run("junction to ENVMGR_HOME (copy)", func(t *testing.T) {
		w := newWorld(t)
		junction(t, filepath.Join(w.home, "j"), w.envmgr)
		check := w.guarded(t)
		m := Manifest{Links: []Link{{Src: "sel", Dest: "~/j/selected.json"}}}
		var applied Applied
		acts := w.link(t, m, &applied, true)
		if !refusedOrFailed(acts, filepath.Join(w.home, "j", "selected.json")) {
			t.Error("write through a junction into ENVMGR_HOME")
		}
		check()
	})
	t.Run("junction to the repository (copy)", func(t *testing.T) {
		w := newWorld(t)
		junction(t, filepath.Join(w.home, "j"), w.repo)
		check := w.guarded(t)
		m := Manifest{Links: []Link{{Src: "sel", Dest: "~/j/x"}}}
		var applied Applied
		w.link(t, m, &applied, true)
		check()
	})
}

// recordKeeps reports whether a record still points at backup.
func recordKeeps(l AppliedLink, backup string) bool {
	return strings.Contains(recordString(l), backup)
}
