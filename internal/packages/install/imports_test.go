package install

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
)

// The engine starts programs only through proc.Runner: no file of it imports
// os/exec or starts a process itself, the real runner is chosen in one place
// (host.go), sudo never gets a password option, and Windows elevation
// (runas) is never used. Tests start a real program only through the guarded
// runner of realproc_test.go.
func TestEngineStartsProgramsOnlyThroughTheRunner(t *testing.T) {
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
			if p == "os/exec" || p == "net" || strings.HasPrefix(p, "net/") || p == "plugin" {
				t.Errorf("%s imports %s", f, p)
			}
			if p == "testing" && !test && f != "host.go" {
				t.Errorf("%s imports testing", f)
			}
			if p == "unsafe" && !test && f != "sys_windows.go" {
				t.Errorf("%s imports unsafe", f)
			}
		}
		code := string(src)
		// (sudo's options are checked by the fake sudo: only -n.)
		for _, bad := range []string{"os.StartProcess", "syscall.Exec", "syscall.ForkExec", "ShellExecute", `"runas"`, "askpass", "SUDO_ASKPASS"} {
			if strings.Contains(code, bad) && !test {
				t.Errorf("%s mentions %s", f, bad)
			}
		}
		if strings.Contains(code, "proc.OS()") && f != "host.go" && f != "realproc_test.go" && f != "imports_test.go" {
			t.Errorf("%s uses proc.OS()", f)
		}
	}
	// The guarded runner refuses any program but its own copies.
	src, _ := os.ReadFile("realproc_test.go")
	if !bytes.Contains(src, []byte("strings.HasPrefix(target, g.root)")) {
		t.Error("realproc_test.go no longer checks that it starts only copies in its folder")
	}
}

// What sudo may run is the root managers' fixed paths and nothing else.
func TestSudoTargetsAreTheFixedPaths(t *testing.T) {
	if len(sudoTargets) != 3 || !sudoTargets[manager.AptPath] || !sudoTargets[manager.DnfPath] || !sudoTargets[manager.PacmanPath] {
		t.Errorf("sudo targets %v", sudoTargets)
	}
}

// The probe build (envmgr_preflightprobe) is always visible in the output.
func TestProbeBuildIsShown(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq"), Options{PlanOnly: true})
	var b bytes.Buffer
	_ = p.WritePreview(&b)
	shown := strings.Contains(strings.Join(p.Warnings(), "\n"), "envmgr_preflightprobe") && strings.Contains(b.String(), "envmgr_preflightprobe")
	if shown != manager.PreflightProbeBuild() {
		t.Errorf("probe build %v, warning shown %v:\n%s", manager.PreflightProbeBuild(), shown, b.String())
	}
}
