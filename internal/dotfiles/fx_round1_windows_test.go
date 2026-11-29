package dotfiles

// F1: on Windows a destination can name an existing folder through another
// spelling: an 8.3 short name, or trailing dots and spaces that Windows drops.
// All folders are under t.TempDir().

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func shortName(t *testing.T, p string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		t.Skipf("no short name for %s: %v", p, err)
	}
	s := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(s), filepath.Base(p)) {
		t.Skipf("8.3 names are off on this volume (%s)", s)
	}
	return s
}

func TestWindowsAliasDestinationsRefused(t *testing.T) {
	// short (8.3) names exist only for long names: .config (above ENVMGR_HOME)
	// and the test's own temp folder (above home) have one
	shortLast := func(t *testing.T, p string) string {
		return filepath.Join(filepath.Dir(p), filepath.Base(shortName(t, p)))
	}
	cases := map[string]func(t *testing.T, w world) string{
		"above ENVMGR_HOME, short name":      func(t *testing.T, w world) string { return shortName(t, filepath.Dir(w.envmgr)) },
		"above ENVMGR_HOME, short last name": func(t *testing.T, w world) string { return shortLast(t, filepath.Dir(w.envmgr)) },
		"above home, short last name":        func(t *testing.T, w world) string { return shortLast(t, filepath.Dir(w.root)) },
		"home trailing dot":                  func(t *testing.T, w world) string { return w.home + "." },
		"home trailing space":                func(t *testing.T, w world) string { return w.home + " " },
		"repository trailing dot":            func(t *testing.T, w world) string { return w.repo + "." },
		"ENVMGR_HOME trailing dots":          func(t *testing.T, w world) string { return w.envmgr + "..." },
		"inside ENVMGR_HOME, dotted":         func(t *testing.T, w world) string { return w.envmgr + `.\selected.json` },
	}
	for name, dest := range cases {
		t.Run("link "+name, func(t *testing.T) {
			w := newWorld(t)
			d := dest(t, w)
			check := w.guarded(t)
			m := Manifest{Links: []Link{{Src: ".zshrc", Dest: filepath.ToSlash(d)}}}
			items, err := w.plan(m, Applied{})
			if err == nil {
				if items[0].State != stateRefused {
					t.Errorf("%s planned as %s", d, items[0].State)
				}
				var applied Applied
				Apply(items, &applied, w.opts(Options{Copy: true}))
			}
			check()
			if fi, err := os.Stat(w.home); err != nil || !fi.IsDir() {
				t.Fatal("home moved")
			}
		})
		t.Run("unlink --force "+name, func(t *testing.T) {
			w := newWorld(t)
			d := dest(t, w)
			check := w.guarded(t)
			applied := Applied{Links: []AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: d, Mode: "copy"}}}
			Unlink(&applied, true, true, w.opts(Options{}))
			check()
			if fi, err := os.Stat(w.home); err != nil || !fi.IsDir() {
				t.Fatal("home removed")
			}
		})
	}
}

// The identity check alone (without the name rules) also refuses another
// spelling of a protected folder.
func TestCheckObjectCatchesAliases(t *testing.T) {
	w := newWorld(t)
	g := w.guard()
	for _, p := range []string{shortName(t, filepath.Dir(w.envmgr)), w.home + ".", strings.ToUpper(w.repo)} {
		if err := g.checkObject(p); err == nil {
			t.Errorf("%s passed the identity check", p)
		}
	}
	if err := g.checkObject(filepath.Join(w.repo, ".zshrc")); err != nil {
		t.Errorf("a plain file refused: %v", err)
	}
}
