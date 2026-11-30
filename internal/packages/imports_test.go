package packages

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// moduleRoot returns the folder holding go.mod and the module path.
func moduleRoot(t *testing.T) (string, string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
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

// packageImports returns the imports of the non-test Go files of dir, for
// every OS and build tag (a superset of what any build uses), by file.
func packageImports(t *testing.T, dir string) map[string][]*ast.ImportSpec {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]*ast.ImportSpec{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		out[f] = af.Imports
	}
	return out
}

// moduleDeps walks the module-local imports of pkg (an import path inside
// the module), transitively, without the go tool and offline. Standard and
// external packages are not followed (they cannot import the module).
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
		for _, imps := range packageImports(t, filepath.Join(root, filepath.FromSlash(rel))) {
			for _, imp := range imps {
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

// A parent never installs or runs anything on a child (plan section 6):
// the remote side of envmgr must not even depend on the package code.
func TestRemoteDoesNotDependOnPackages(t *testing.T) {
	root, module := moduleRoot(t)
	// Control: the walk does see the dependency where it exists.
	if !moduleDeps(t, root, module, module+"/commands/envmgr")[module+"/internal/packages/plan"] {
		t.Fatal("the walk does not find internal/packages/plan from commands/envmgr")
	}
	for _, p := range []string{"internal/remote", "commands/envmgr/agent", "commands/envmgr/join"} {
		deps := moduleDeps(t, root, module, module+"/"+p)
		if len(deps) < 2 && p == "internal/remote" {
			t.Fatalf("%s: the walk found no dependencies; is the path right?", p)
		}
		var bad []string
		for d := range deps {
			if d == module+"/internal/packages" || strings.HasPrefix(d, module+"/internal/packages/") || strings.HasPrefix(d, module+"/commands/envmgr/packages") {
				bad = append(bad, d)
			}
		}
		sort.Strings(bad)
		if len(bad) > 0 {
			t.Errorf("%s depends on %s", p, strings.Join(bad, ", "))
		}
	}
}

// forbiddenImports: the service and the commands start no process and open
// no connection. syscall is allowed only for O_NONBLOCK in open_unix.go.
var forbiddenImports = []string{"os/exec", "net", "net/http", "net/rpc", "net/smtp", "plugin", "unsafe", "syscall", "golang.org/x/sys/unix", "golang.org/x/sys/windows"}

func TestNoProcessOrNetworkImports(t *testing.T) {
	root, _ := moduleRoot(t)
	for _, dir := range []string{"internal/packages", "commands/envmgr/packages"} {
		files := packageImports(t, filepath.Join(root, filepath.FromSlash(dir)))
		if len(files) == 0 {
			t.Fatalf("%s: no files", dir)
		}
		for f, imps := range files {
			for _, imp := range imps {
				ip, _ := strconv.Unquote(imp.Path.Value)
				if ip == "syscall" && filepath.Base(f) == "open_unix.go" {
					continue
				}
				for _, bad := range forbiddenImports {
					if ip == bad || (bad == "net" && strings.HasPrefix(ip, "net/") && ip != "net/url") {
						t.Errorf("%s imports %s", f, ip)
					}
				}
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []string{"os.StartProcess", "syscall.Exec", "syscall.ForkExec", "os/exec"} {
				if strings.Contains(string(src), call) {
					t.Errorf("%s mentions %s", f, call)
				}
			}
		}
	}
}
