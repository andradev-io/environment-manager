package dotfiles

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeTool puts an executable called name in a new folder and returns the
// folder, to be used as PATH.
func fakeTool(t *testing.T, name string) string {
	t.Helper()
	bin := t.TempDir()
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, file), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestRequiresLinksOnlyWhenTheCommandIsInstalled(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	write(t, filepath.Join(repo, "zellij", "config.kdl"), "x")
	m := Manifest{Links: []Link{
		{Src: "zellij", Dest: "~/.config/zellij", Requires: []string{"zellij"}},
	}}
	env := func(path string) func(string) string {
		return func(k string) string {
			if k == "PATH" {
				return path
			}
			return ""
		}
	}
	build := func(path string) Item {
		e := env(path)
		items, err := BuildPlan(m, runtime.GOOS, NewGuard(repo, home, "", "", runtime.GOOS, e), e, Applied{})
		if err != nil || len(items) != 1 {
			t.Fatalf("plan: %v %v", items, err)
		}
		return items[0]
	}

	it := build(t.TempDir()) // PATH without zellij
	if it.State != StateSkipped || !strings.Contains(it.Detail, "needs zellij") {
		t.Errorf("not installed: state %q detail %q, want skipped, needs zellij", it.State, it.Detail)
	}
	it = build(fakeTool(t, "zellij"))
	if it.State != StateMissing {
		t.Errorf("installed: state %q, want missing (ready to link)", it.State)
	}
}

func TestRequiresNeedsEveryCommand(t *testing.T) {
	bin := fakeTool(t, "one")
	env := func(k string) string {
		if k == "PATH" {
			return bin
		}
		return ""
	}
	if got := missingCommand([]string{"one", "two"}, runtime.GOOS, env); got != "two" {
		t.Errorf("missingCommand = %q, want two", got)
	}
	if got := missingCommand(nil, runtime.GOOS, env); got != "" {
		t.Errorf("no requirements = %q, want empty", got)
	}
}

func TestRequiresIsParsedAndValidated(t *testing.T) {
	repo := t.TempDir()
	write(t, filepath.Join(repo, "a"), "x")
	write(t, filepath.Join(repo, ManifestFile), `{"links":[{"src":"a","dest":"~/a","requires":["zellij"]}]}`)
	m, err := LoadManifest(repo)
	if err != nil || len(m.Links[0].Requires) != 1 || m.Links[0].Requires[0] != "zellij" {
		t.Fatalf("load: %+v %v", m, err)
	}
	for _, bad := range []string{"/usr/bin/zellij", `..\x`, "-x", "two words", "", "a:b"} {
		m := Manifest{Links: []Link{{Src: "a", Dest: "~/a", Requires: []string{bad}}}}
		if err := m.Validate(); err == nil {
			t.Errorf("requires %q accepted", bad)
		}
	}
}
