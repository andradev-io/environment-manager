package mcpview

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/andradev-io/environment-manager/"

// forbiddenImports are packages mcpview must not import directly
// (.claude/plans/mcp-server.md, sections 3.1 rule 4 and 9 item 2): writers,
// resolvers, secret providers, installers, process runners and the MCP SDK.
// Only direct imports are checked: internal/selected, which mcpview needs,
// imports internal/resolve itself.
var forbiddenImports = []string{
	modulePath + "internal/profileops",
	modulePath + "internal/resolve",
	modulePath + "internal/secrets",
	modulePath + "internal/packages/install",
	modulePath + "internal/packages/gopassinstall",
	modulePath + "internal/proc",
	modulePath + "internal/mcpserver",
}

// forbiddenImportPrefixes catch whole trees (any MCP SDK).
var forbiddenImportPrefixes = []string{
	"github.com/modelcontextprotocol/",
	"github.com/mark3labs/mcp-go",
}

func importForbidden(p string) bool {
	for _, f := range forbiddenImports {
		if p == f || strings.HasPrefix(p, f+"/") {
			return true
		}
	}
	for _, f := range forbiddenImportPrefixes {
		if strings.HasPrefix(p, f) {
			return true
		}
	}
	return false
}

// forbiddenPkgFuncs are writer functions of packages mcpview may import for
// their readers.
var forbiddenPkgFuncs = map[string]map[string]bool{
	"dotfiles":   {"Apply": true, "Link": true, "Unlink": true, "Pull": true, "Clone": true},
	"hostsapply": {"Apply": true, "ApplyGuarded": true, "Unapply": true, "UnapplyGuarded": true},
}

// forbiddenCalls are method names that write (dotfiles.Service.Link, Unlink,
// Pull, Clone; the hostsapply writers): a call to any of them, on any
// receiver, fails. Without type information this is by name, so a method of
// another type with one of these names would need a closer look.
var forbiddenCalls = map[string]bool{
	"Link": true, "Unlink": true, "Pull": true, "Clone": true,
	"Apply": true, "ApplyGuarded": true, "Unapply": true, "UnapplyGuarded": true,
}

// forbiddenMethodValues are writer names that are never a field, so even a
// method value (svc.Unlink without a call) fails. Link is also a field of
// dotfiles.Item and Apply is not used as a field here, so only calls of those
// are checked.
var forbiddenMethodValues = map[string]bool{
	"Unlink": true, "Pull": true, "Clone": true,
	"ApplyGuarded": true, "Unapply": true, "UnapplyGuarded": true,
}

// TestImportsStayReadOnly parses every non-test source file of the package
// (whatever its build tags) and checks its direct imports and the writer
// functions it refers to.
func TestImportsStayReadOnly(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		checked++
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		// Local names of imported packages, to match pkg.Func selectors even
		// when an import is renamed.
		local := map[string]string{} // local name -> last path element
		std := map[string]bool{}     // local names of standard library packages
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if importForbidden(p) {
				t.Errorf("%s imports %s: mcpview must stay read-only and SDK-free", f, p)
			}
			base := p[strings.LastIndex(p, "/")+1:]
			name := base
			if imp.Name != nil {
				name = imp.Name.Name
			}
			local[name] = base
			if first, _, _ := strings.Cut(p, "/"); !strings.Contains(first, ".") {
				std[name] = true
			}
		}
		ast.Inspect(af, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && forbiddenCalls[sel.Sel.Name] && !isStdSelector(sel, std) {
					t.Errorf("%s: %s calls .%s(): a writer", f, fset.Position(sel.Pos()), sel.Sel.Name)
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && forbiddenPkgFuncs[local[id.Name]][x.Sel.Name] {
					t.Errorf("%s: %s uses %s.%s: a writer", f, fset.Position(x.Pos()), id.Name, x.Sel.Name)
				}
				if forbiddenMethodValues[x.Sel.Name] && !isStdSelector(x, std) {
					t.Errorf("%s: %s refers to .%s: a writer", f, fset.Position(x.Pos()), x.Sel.Name)
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no source files")
	}
}

// isStdSelector reports whether sel is pkg.Name for a standard library
// package (slices.Clone is not a writer).
func isStdSelector(sel *ast.SelectorExpr, std map[string]bool) bool {
	id, ok := sel.X.(*ast.Ident)
	return ok && std[id.Name]
}

// TestImportsGoList cross-checks the direct imports with `go list`, which
// applies the build constraints of this platform. It is skipped when the go
// command cannot be run.
func TestImportsGoList(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not found")
	}
	out, err := exec.Command(goTool, "list", "-json", ".").Output()
	if err != nil {
		t.Skipf("go list failed: %v", err)
	}
	var pkg struct {
		ImportPath string
		Imports    []string
		Deps       []string
	}
	if err := json.Unmarshal(out, &pkg); err != nil {
		t.Fatalf("go list output: %v", err)
	}
	if pkg.ImportPath != modulePath+"internal/mcpview" {
		t.Fatalf("go list listed %q", pkg.ImportPath)
	}
	if len(pkg.Imports) == 0 {
		t.Fatal("go list reported no imports")
	}
	for _, p := range pkg.Imports {
		if importForbidden(p) {
			t.Errorf("mcpview imports %s directly", p)
		}
	}
	// No MCP SDK anywhere below mcpview, direct or not.
	for _, p := range pkg.Deps {
		for _, f := range forbiddenImportPrefixes {
			if strings.HasPrefix(p, f) {
				t.Errorf("mcpview depends on %s", p)
			}
		}
	}
}
