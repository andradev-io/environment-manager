package packages

import (
	"bytes"
	gocontext "context"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/packages/installcmd"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/spf13/cobra"
)

// `packages install` runs package managers (through the engine), so this
// package now depends on code that starts programs. The reporting commands
// must still be unable to install: no file of this package but packages.go
// refers to the install command, none refers to the engine or the process
// runner, and packages.go only attaches the command.
func TestOnlyPackagesGoReachesTheInstallCommand(t *testing.T) {
	const module = "github.com/andradev-io/environment-manager"
	forbidden := map[string]bool{
		module + "/internal/packages/install":       true,
		module + "/internal/proc":                   true,
		module + "/internal/packages/gopassinstall": true,
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("files %v %v", files, err)
	}
	use := regexp.MustCompile(`installcmd\.(\w+)`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if forbidden[p] {
				t.Errorf("%s imports %s", f, p)
			}
			if p == module+"/commands/envmgr/packages/installcmd" && f != "packages.go" {
				t.Errorf("%s imports the install command; only packages.go attaches it", f)
			}
		}
		if f == "packages.go" {
			for _, m := range use.FindAllStringSubmatch(string(src), -1) {
				if m[1] != "Attach" && m[1] != "Seams" {
					t.Errorf("packages.go uses installcmd.%s; it may only attach the command", m[1])
				}
			}
		}
	}
}

// recorder is an engine runner that records every program it is asked to
// start and starts none.
type recorder struct {
	mu      sync.Mutex
	queries int
	attachs int
}

func (r *recorder) Query(gocontext.Context, proc.Spec, time.Duration) (proc.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries++
	return proc.Result{ExitCode: 1}, nil // brew: not installed
}

func (r *recorder) Attach(proc.Spec) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attachs++
	return 1, nil
}

func (r *recorder) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queries + r.attachs
}

// The reporting commands never reach the engine's runner, even with a
// package file, a terminal and a yes; install does (the control: the seam is
// wired, so a zero count means something).
func TestReportingCommandsStartNoProgram(t *testing.T) {
	w := newWorld(t)
	rec := &recorder{}
	macos := platform.Machine{OS: "darwin", Arch: "arm64"}
	brew := platform.ManagerInfo{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}
	seams := installcmd.Seams{
		Service: func() (*ipkg.Service, error) {
			return &ipkg.Service{
				HomeDir: w.home,
				Environ: []string{"PATH=/opt/homebrew/bin:/usr/bin", "HOME=/Users/ana"},
				Detect:  func(gocontext.Context) platform.Machine { return macos },
				Stat: func(p string) (fs.FileInfo, error) {
					return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
				},
				DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
					return []platform.ManagerInfo{brew}
				},
			}, nil
		},
		Host: func() *install.Host {
			return &install.Host{Runner: rec, WorkDir: func(bool) (string, func(), error) { return "/tmp/envmgr-run", func() {}, nil }}
		},
	}
	run := func(args ...string) result {
		t.Helper()
		d := w.deps()
		d.install = seams
		return w.runWith(d, args...)
	}
	writeFile(t, filepath.Join(w.home, pkgfile.FileName), "version: 1\norigin: {ref: \"hub:x/y\"}\ngroups:\n  base: [git, jq]\n")
	w.answer = func() (bool, error) { return true, nil }
	for _, args := range [][]string{
		{"packages", "plan"}, {"packages", "plan", "--json"}, {"packages", "plan", "jq"},
		{"packages", "search", "jq"}, {"packages", "check"}, {"packages", "check", "--public"},
		{"packages", "catalog", "validate"}, {"packages", "adopt"}, {"packages", "plan"},
	} {
		run(args...)
	}
	if n := rec.calls(); n != 0 {
		t.Fatalf("the reporting commands asked the engine to start %d programs", n)
	}
	// Names only, with no package file (adopt above may or may not have
	// made the copy this person's own).
	if err := os.Remove(filepath.Join(w.home, pkgfile.FileName)); err != nil {
		t.Fatal(err)
	}
	if r := run("packages", "install", "--yes", "jq"); rec.calls() == 0 {
		t.Fatalf("control: install --yes did not reach the runner (code %d %q); the seam is not wired", r.code, r.msg())
	}
}

// runWith is world.run with other deps.
func (w *world) runWith(d deps, args ...string) result {
	w.t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true, SilenceUsage: true}
	newCommand(nil, root, d)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return result{code: exitcode.Code(err), stdout: out.String(), stderr: errb.String(), err: err}
}
