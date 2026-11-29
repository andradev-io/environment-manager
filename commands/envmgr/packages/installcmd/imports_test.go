package installcmd

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The command starts no program itself: only the engine does, through its
// Runner. No file here imports os/exec or a network package or starts a
// process; syscall is imported only for the Unix signal numbers; the real
// runner (proc.OS) is never named.
func TestCommandStartsNoProgramItself(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		test := strings.HasSuffix(f, "_test.go")
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case p == "os/exec" || p == "net" || strings.HasPrefix(p, "net/") || p == "plugin" || p == "unsafe":
				t.Errorf("%s imports %s", f, p)
			case (p == "syscall" || strings.HasPrefix(p, "golang.org/x/sys")) && f != "signals_unix.go":
				t.Errorf("%s imports %s", f, p)
			}
		}
		if test {
			continue
		}
		for _, bad := range []string{"os.StartProcess", "syscall.Exec", "syscall.ForkExec", "proc.OS()", `"runas"`} {
			if strings.Contains(string(src), bad) {
				t.Errorf("%s mentions %s", f, bad)
			}
		}
	}
}
