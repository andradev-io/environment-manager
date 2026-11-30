package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A destination two or more existing levels below a junction was refused as
// "a link that leads nowhere" (filepath.EvalSymlinks stops at a junction that
// is followed by more names). It must be resolved through the junction, and
// the rules applied to where it really leads.
func TestDestinationDeepBelowJunction(t *testing.T) {
	t.Run("harmless target is linked through the junction", func(t *testing.T) {
		w := newWorld(t)
		other := filepath.Join(w.root, "other")
		os.MkdirAll(filepath.Join(other, "sub", "deeper"), 0o755)
		junction(t, filepath.Join(w.home, "j"), other)
		check := w.guarded(t)
		for _, dest := range []string{"~/j/sub/rc", "~/j/sub/deeper/rc"} {
			m := Manifest{Links: []Link{{Src: ".zshrc", Dest: dest}}}
			items, err := w.plan(m, Applied{})
			if err != nil {
				t.Fatalf("%s: plan: %v", dest, err)
			}
			want := filepath.Join(other, filepath.FromSlash(strings.TrimPrefix(dest, "~/j/")))
			if items[0].State != StateMissing || !samePath(items[0].Real, want) {
				t.Fatalf("%s: state %s, real %q (%s); want missing at %s", dest, items[0].State, items[0].Real, items[0].Detail, want)
			}
			var applied Applied
			acts := Apply(items, &applied, w.opts(Options{Copy: true}))
			if acts[0].Err != nil {
				t.Fatalf("%s: %v", dest, acts[0].Err)
			}
			if b, err := os.ReadFile(want); err != nil || string(b) != "# zsh" {
				t.Fatalf("%s: copy at the real place: %q %v", dest, b, err)
			}
		}
		check()
	})
	t.Run("protected target is refused by name", func(t *testing.T) {
		w := newWorld(t)
		junction(t, filepath.Join(w.home, "j"), w.home+`\.config`)
		check := w.guarded(t)
		m := Manifest{Links: []Link{{Src: "prof", Dest: "~/j/envmgr/profiles/x.json"}}}
		items, err := w.plan(m, Applied{})
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if items[0].State != StateRefused || !strings.Contains(items[0].Detail, "ENVMGR_HOME") {
			t.Fatalf("state %s (%s); want refused naming ENVMGR_HOME", items[0].State, items[0].Detail)
		}
		var applied Applied
		Apply(items, &applied, w.opts(Options{Copy: true}))
		check()
	})
	t.Run("a dangling junction is still refused", func(t *testing.T) {
		w := newWorld(t)
		gone := filepath.Join(w.root, "gone")
		os.MkdirAll(gone, 0o755)
		junction(t, filepath.Join(w.home, "j"), gone)
		os.Remove(gone)
		m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/j/rc"}}}
		items, err := w.plan(m, Applied{})
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if items[0].State != StateRefused {
			t.Fatalf("state %s (%s); want refused", items[0].State, items[0].Detail)
		}
	})
}
