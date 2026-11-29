package tui

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// moduleRoot is the folder of go.mod and the module path.
func moduleRoot(t *testing.T) (string, string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			for _, l := range strings.Split(string(data), "\n") {
				if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "module "); ok {
					return dir, strings.TrimSpace(rest)
				}
			}
			t.Fatal("go.mod has no module line")
		}
		up := filepath.Dir(dir)
		if up == dir {
			t.Fatal("no go.mod found")
		}
		dir = up
	}
}

// moduleDeps walks the module-local imports of pkg transitively, over the
// non-test files of every OS and build tag (a superset of any build),
// offline and without the go tool.
func moduleDeps(t *testing.T, root, module, pkg string) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	var walk func(p string)
	walk = func(p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		rel := strings.TrimPrefix(strings.TrimPrefix(p, module), "/")
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(rel), "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				ip, _ := strconv.Unquote(imp.Path.Value)
				if ip == module || strings.HasPrefix(ip, module+"/") {
					walk(ip)
				}
			}
		}
	}
	walk(pkg)
	return seen
}

// The tray, the prompt hook (and sync) and the parent/child code never
// install anything (phase 5 plan, section 6): they cannot even reach the
// install engine, the gopass installer or the install commands.
func TestTrayHookAndParentCannotReachTheInstaller(t *testing.T) {
	root, module := moduleRoot(t)
	forbidden := []string{
		module + "/internal/packages/install",
		module + "/internal/packages/gopassinstall",
		module + "/commands/envmgr/secrets/install",
		module + "/commands/envmgr/packages",
		module + "/internal/setup",
	}
	reaches := func(deps map[string]bool) []string {
		var bad []string
		for d := range deps {
			for _, f := range forbidden {
				if d == f || strings.HasPrefix(d, f+"/") {
					bad = append(bad, d)
				}
			}
		}
		sort.Strings(bad)
		return bad
	}
	// Control: the walk sees the installer where it is wired.
	for _, p := range []string{"commands/envmgr/tui", "commands/envmgr/setup"} {
		if !moduleDeps(t, root, module, module+"/"+p)[module+"/internal/packages/gopassinstall"] {
			t.Fatalf("the walk does not find gopassinstall from %s", p)
		}
	}
	for _, p := range []string{
		"internal/tray", "commands/envmgr/tray",
		"internal/hook", "commands/envmgr/hook", "commands/envmgr/synccmd", "internal/selected",
		"internal/remote", "commands/envmgr/parent", "commands/envmgr/agent", "commands/envmgr/join",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s: %v (was it moved? update this test)", p, err)
			continue
		}
		deps := moduleDeps(t, root, module, module+"/"+p)
		if len(deps) < 2 {
			t.Errorf("%s: the walk found no dependencies", p)
		}
		if bad := reaches(deps); len(bad) > 0 {
			t.Errorf("%s reaches %s", p, strings.Join(bad, ", "))
		}
	}
}
