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

// builderImports is everything an install builder file may import: no os, no
// os/exec, no syscall, no time, no network, no process runner. Building a
// command must never start one, read a file or look at the environment.
var builderImports = map[string]bool{
	"errors":  true,
	"fmt":     true,
	"strconv": true,
	"strings": true,
	"unicode": true,
	"github.com/andradev-io/environment-manager/internal/packages/catalog": true,
	"github.com/andradev-io/environment-manager/internal/packages/pkgid":   true,
	"github.com/andradev-io/environment-manager/internal/platform":         true,
}

// queryImports are what the query files (query.go, *_query.go) may import
// besides builderImports: the runner contract and what it needs (context,
// time), io/fs for errors of the caller's probe, and JSON for nix. Programs
// start only through proc.Runner and files are read only through the
// caller's platform.Probe.
var queryImports = map[string]bool{
	"bytes":         true,
	"context":       true,
	"encoding/json": true,
	"io/fs":         true,
	"sync":          true, // the bounded stderr capture the runner writes into
	"time":          true,
	"github.com/andradev-io/environment-manager/internal/proc": true,
}

// neverImports may not appear in any file of the package, query files
// included: they would start a process, read the machine or open a
// connection without going through the caller.
var neverImports = []string{"os", "os/exec", "syscall", "unsafe", "plugin", "net", "path/filepath",
	"io/ioutil", "golang.org/x/sys/unix", "golang.org/x/sys/windows",
	"github.com/andradev-io/environment-manager/internal/execpath"}

// forbiddenCalls are functions of allowed packages that look at the machine,
// and the installer side of the runner (queries never Attach).
var forbiddenCalls = []string{"platform.Detect", "platform.DetectManagers", "platform.OSProbe", ".Attach(", "proc.NewTree"}

func isQueryFile(f string) bool {
	return f == "query.go" || strings.HasSuffix(f, "_query.go")
}

func TestImportsArePure(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked, queries := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		checked++
		if isQueryFile(f) {
			queries++
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			for _, bad := range neverImports {
				if p == bad || bad == "net" && strings.HasPrefix(p, "net/") {
					t.Errorf("%s imports %s, which this package never may", f, p)
				}
			}
			switch {
			case builderImports[p]:
			case isQueryFile(f) && queryImports[p]:
			case isQueryFile(f):
				t.Errorf("%s imports %s, which is not allowed in a query file", f, p)
			default:
				t.Errorf("%s imports %s, which is not allowed in a file that only builds commands", f, p)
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
	if checked == 0 || queries < 10 {
		t.Fatalf("found %d source files, %d query files", checked, queries)
	}
	keys := make([]string, 0, len(builderImports)+len(queryImports))
	for k := range builderImports {
		keys = append(keys, k)
	}
	for k := range queryImports {
		keys = append(keys, k+" (queries)")
	}
	sort.Strings(keys)
	t.Logf("allowed imports: %s", strings.Join(keys, ", "))
}
