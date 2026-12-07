package plan

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports is everything the planner may import (D4): no os, os/exec,
// syscall, time, net, math/rand, path/filepath or execpath. So Build cannot
// read a file, start a process, read the clock or the environment.
var allowedImports = map[string]bool{
	"bytes":           true,
	"crypto/sha256":   true,
	"encoding/binary": true,
	"encoding/hex":    true,
	"encoding/json":   true,
	"errors":          true,
	"fmt":             true,
	"io":              true,
	"regexp":          true,
	"sort":            true,
	"strconv":         true,
	"strings":         true,
	"unicode":         true,
	"unicode/utf16":   true,
	"unicode/utf8":    true,
	"github.com/andradev-io/environment-manager/internal/packages/catalog": true,
	"github.com/andradev-io/environment-manager/internal/packages/manager": true,
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile": true,
	"github.com/andradev-io/environment-manager/internal/pkgid":            true,
	"github.com/andradev-io/environment-manager/internal/platform":         true,
}

// forbiddenSelectors are functions of allowed packages that look at the
// machine or the outside world.
var forbiddenSelectors = map[string]map[string]bool{
	"platform": {"Detect": true, "DetectManagers": true, "OSProbe": true},
	"catalog":  {"Builtin": true},
	"pkgfile":  {"Locate": true},
}

func TestPlannerIsPure(t *testing.T) {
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
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[p] {
				t.Errorf("%s imports %s: the planner must stay pure", f, p)
			}
			if imp.Name != nil {
				t.Errorf("%s renames the import %s: the selector check needs the package names", f, p)
			}
		}
		ast.Inspect(af, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && forbiddenSelectors[id.Name][sel.Sel.Name] {
				t.Errorf("%s: %s uses %s.%s", f, fset.Position(sel.Pos()), id.Name, sel.Sel.Name)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no source files")
	}
}
