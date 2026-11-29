package manager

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

// allowedImports is everything the package itself may import: no os, no
// os/exec, no syscall, no time, no network. Building a command must never
// start one, read a file or look at the environment.
var allowedImports = map[string]bool{
	"errors":  true,
	"fmt":     true,
	"strconv": true,
	"strings": true,
	"unicode": true,
	"github.com/andradev-io/environment-manager/internal/packages/catalog": true,
	"github.com/andradev-io/environment-manager/internal/packages/pkgid":   true,
	"github.com/andradev-io/environment-manager/internal/platform":         true,
}

// forbiddenCalls are functions of allowed packages that look at the machine.
var forbiddenCalls = []string{"platform.Detect", "platform.DetectManagers", "platform.OSProbe"}

func TestImportsArePure(t *testing.T) {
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
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[p] {
				t.Errorf("%s imports %s, which is not allowed in a package that only builds commands", f, p)
			}
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range forbiddenCalls {
			if strings.Contains(string(src), call) {
				t.Errorf("%s calls %s", f, call)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files found")
	}
	keys := make([]string, 0, len(allowedImports))
	for k := range allowedImports {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	t.Logf("allowed imports: %s", strings.Join(keys, ", "))
}
