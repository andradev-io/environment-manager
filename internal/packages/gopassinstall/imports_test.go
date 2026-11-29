package gopassinstall_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// gopassinstall does not import internal/setup (the wizard adapts to it, not
// the other way round), and starts no process itself: os/exec is used only
// to build the tab's command, which the caller runs.
func TestImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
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
			p, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case strings.HasSuffix(p, "/internal/setup") || strings.Contains(p, "/internal/setup/"):
				t.Errorf("%s imports %s", f, p)
			case strings.Contains(p, "/internal/remote") || p == "net" || strings.HasPrefix(p, "net/"):
				t.Errorf("%s imports %s", f, p)
			case p == "os/exec" && f != "installer.go":
				t.Errorf("%s imports os/exec", f)
			case strings.HasSuffix(p, "/gopasstest"):
				t.Errorf("%s imports the test fakes", f)
			}
		}
	}
}
