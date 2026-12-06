package catalog

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports is everything the catalog package itself may import: no
// os, os/exec, syscall or net (net/url only parses). The catalog reads only
// what it is given (an io.Reader, an fs.FS, bytes) and the embedded index.
var allowedImports = map[string]bool{
	"bytes":         true,
	"embed":         true,
	"encoding/json": true,
	"errors":        true,
	"fmt":           true,
	"io":            true,
	"io/fs":         true,
	"net/url":       true,
	"reflect":       true,
	"regexp":        true,
	"sort":          true,
	"strconv":       true,
	"strings":       true,
	"sync":          true,
	"time":          true,
	"unicode/utf8":  true,
	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml": true,
	"github.com/andradev-io/environment-manager/internal/pkgid":                       true,
}

// forbiddenText are calls that would read the clock or the environment.
var forbiddenText = []string{"time.Now", "time.Since", "time.Until", "time.Local"}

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
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowedImports[p] {
				t.Errorf("%s imports %s, which the catalog must not use", f, p)
			}
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range forbiddenText {
			if strings.Contains(string(src), s) {
				t.Errorf("%s uses %s", f, s)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files found")
	}
}
