package strictyaml

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports is everything the package itself may import: the YAML
// library and standard-library packages that neither touch the machine nor
// the network (no os, os/exec, net, syscall, unsafe, reflect tricks).
var allowedImports = map[string]bool{
	"bytes":              true,
	"errors":             true,
	"fmt":                true,
	"io":                 true,
	"regexp":             true,
	"sort":               true,
	"strconv":            true,
	"strings":            true,
	"unicode/utf8":       true,
	"go.yaml.in/yaml/v3": true,
}

func TestImports(t *testing.T) {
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
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[p] {
				t.Errorf("%s imports %s, which is not allowed", f, p)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}
