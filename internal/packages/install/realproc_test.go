package install

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// The fake installer is this test binary itself, copied to a temporary
// folder: TestMain runs it as the helper when helperEnv is set. It records
// what it got (argv, working directory and whether it was empty, stdin,
// environment) and finishes after an optional sleep. It is never started
// under a real manager's path: guardedRunner only starts copies inside the
// test's temporary folder.
const (
	helperEnv    = "ENVMGR_INSTALL_TEST_HELPER"
	helperRecord = "ENVMGR_INSTALL_TEST_RECORD"
	helperSleep  = "ENVMGR_INSTALL_TEST_SLEEP_MS"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		os.Exit(helperMain())
	}
	os.Exit(m.Run())
}

type helperReport struct {
	Args       []string `json:"args"`
	Cwd        string   `json:"cwd"`
	CwdEntries int      `json:"cwdEntries"`
	Stdin      string   `json:"stdin"`
	Env        []string `json:"env"`
	Done       bool     `json:"done"`
}

func helperMain() int {
	rep := helperReport{Args: os.Args[1:]}
	rep.Cwd, _ = os.Getwd()
	if entries, err := os.ReadDir("."); err == nil {
		rep.CwdEntries = len(entries)
	} else {
		rep.CwdEntries = -1
	}
	if fi, err := os.Stdin.Stat(); err == nil {
		switch {
		case fi.Mode().IsRegular():
			rep.Stdin = "file"
		case fi.Mode()&os.ModeCharDevice != 0:
			rep.Stdin = "char"
		default:
			rep.Stdin = "other"
		}
	}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "ENVMGR_INSTALL_TEST_") {
			rep.Env = append(rep.Env, e)
		}
	}
	if ms, err := strconv.Atoi(os.Getenv(helperSleep)); err == nil {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	rep.Done = true
	data, _ := json.Marshal(rep)
	if err := os.WriteFile(os.Getenv(helperRecord), data, 0o600); err != nil {
		return 92
	}
	return 0
}

// guardedRunner answers queries from the fake machine and starts installers
// as real processes, but only as the helper copy in the test's folder: an
// installer path it has no copy for fails the test.
type guardedRunner struct {
	*fakeMachine
	t        *testing.T
	root     string            // every program it starts lies inside
	copies   map[string]string // manager path -> helper copy
	sleepMS  int
	records  []helperReport
	specs    []proc.Spec
	installs map[string]string // manager path -> "manager:id" it marks installed
	// afterInstall updates the fake machine's files (scoop), under its lock.
	afterInstall func()
}

func (g *guardedRunner) Attach(s proc.Spec) (int, error) {
	target, ok := g.copies[s.Path]
	if !ok || !strings.HasPrefix(target, g.root) {
		g.t.Errorf("refusing to start %s %q: not a helper copy in %s", s.Path, s.Args, g.root)
		return -1, proc.ErrInvalidSpec
	}
	rec := filepath.Join(g.root, "record-"+strconv.Itoa(len(g.records))+".json")
	run := s
	run.Path = target
	run.Env = append(append([]string(nil), s.Env...), helperEnv+"=1", helperRecord+"="+rec, helperSleep+"="+strconv.Itoa(g.sleepMS))
	code, err := proc.OS().Attach(run)
	g.specs = append(g.specs, s)
	var r helperReport
	if data, rerr := os.ReadFile(rec); rerr == nil {
		_ = json.Unmarshal(data, &r)
	} else {
		g.t.Errorf("the helper wrote no record: %v (exit %d, %v)", rerr, code, err)
	}
	g.records = append(g.records, r)
	if code == 0 && err == nil {
		g.fakeMachine.mu.Lock()
		g.fakeMachine.installed[g.installs[s.Path]] = true
		if g.afterInstall != nil {
			g.afterInstall()
		}
		g.fakeMachine.mu.Unlock()
	}
	return code, err
}

// copyHelper copies the test binary to dir/name.
func copyHelper(t *testing.T, dir, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst := filepath.Join(dir, name)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, src); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

// realWorld is a world whose installers are real helper processes, with the
// real working folders. On Windows it is a Windows machine with scoop under a
// user folder whose name has spaces and a quote; elsewhere Linux with brew.
func realWorld(t *testing.T) (*world, *guardedRunner, packages.Request, string) {
	root := t.TempDir()
	var w *world
	var req packages.Request
	var managerPath, mk string
	if runtime.GOOS == "windows" {
		scoop := scoopInfo
		scoop.Path = `C:\Users\Ana O'Neil Maria\scoop\apps\scoop\current\bin\scoop.ps1`
		w = newWorld(t, winMachine, []platform.ManagerInfo{scoop})
		req = w.file("version: 1\ngroups:\n  g:\n    - git: {via: scoop}\n", "g")
		managerPath = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
		mk = key(pkgid.Scoop, "git")
	} else {
		w = newWorld(t, debian, []platform.ManagerInfo{brewLinux})
		req = w.file("version: 1\ngroups:\n  g:\n    - jq: {via: brew}\n", "g")
		managerPath = brewLinux.Path
		mk = key(pkgid.Brew, "jq")
	}
	name := "fake-manager"
	if runtime.GOOS == "windows" {
		name = "powershell.exe"
	}
	g := &guardedRunner{fakeMachine: w.m, t: t, root: root, copies: map[string]string{managerPath: copyHelper(t, root, name)},
		installs: map[string]string{managerPath: mk}}
	w.host.Runner = g
	w.host.WorkDir = nil // the real working folders
	// Scoop's presence is read from files: make the copy's install visible.
	if runtime.GOOS == "windows" {
		app := `C:\Users\Ana O'Neil Maria\scoop\apps\git`
		g.afterInstall = func() {
			w.m.files[app], w.m.files[app+`\current`], w.m.files[app+`\current\scoop-manifest.json`] = true, true, false
		}
	}
	return w, g, req, managerPath
}

// A real installer process gets exactly the step's argv, its new empty
// working folder (removed afterwards), the cleaned environment, and the null
// device as stdin when unattended.
func TestRealInstallerProcess(t *testing.T) {
	for _, unattended := range []bool{false, true} {
		w, g, req, _ := realWorld(t)
		w.svc.Environ = append(w.svc.Environ, "ENVMGR_PROFILE=dev", "ENVMGR_VARS=APT_CONFIG,SCOOP", "APT_CONFIG=/evil", "SCOOP=C:\\evil")
		p := w.prepare(req, Options{Unattended: unattended})
		steps := p.Steps()
		if len(steps) != 1 {
			t.Fatalf("steps %q", argvs(p))
		}
		in := tempFile(t)
		rep := p.Run(context.Background(), Terminal{In: in})
		if len(g.records) != 1 {
			t.Fatalf("%d installer runs", len(g.records))
		}
		r, s := g.records[0], g.specs[0]
		if !slices.Equal(r.Args, steps[0].Argv[1:]) {
			t.Errorf("argv %q, want %q", r.Args, steps[0].Argv[1:])
		}
		if r.CwdEntries != 0 || !sameDir(r.Cwd, s.Dir) {
			t.Errorf("cwd %s (%d entries), spec dir %s", r.Cwd, r.CwdEntries, s.Dir)
		}
		if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
			t.Errorf("the working folder %s was not removed: %v", s.Dir, err)
		}
		for _, e := range r.Env {
			if strings.Contains(e, "evil") || strings.HasPrefix(e, "ENVMGR_") {
				t.Errorf("the installer got %s", e)
			}
		}
		if !slices.Equal(sortedCopy(r.Env), sortedCopy(s.Env)) && runtime.GOOS != "windows" {
			t.Errorf("env %q, engine gave %q", r.Env, s.Env)
		}
		wantStdin := "file"
		if unattended {
			wantStdin = "char"
		}
		if r.Stdin != wantStdin {
			t.Errorf("unattended=%v: stdin is %s", unattended, r.Stdin)
		}
		if it := rep.Items[0]; it.Outcome != Installed {
			t.Errorf("%+v", it)
		}
	}
}

// sameDir compares two folders that may already be removed, so only their
// parents are resolved (macOS: /var is a link to /private/var).
func sameDir(a, b string) bool {
	resolve := func(p string) (string, error) {
		dir, err := filepath.EvalSymlinks(filepath.Dir(p))
		return filepath.Join(dir, filepath.Base(p)), err
	}
	ra, err1 := resolve(a)
	rb, err2 := resolve(b)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(ra, rb)
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	slices.Sort(out)
	return out
}

// A cancel while the installer runs: it is not killed; it finishes, is
// verified, and the run reports the interrupt.
func TestCancelLeavesTheInstallerToFinish(t *testing.T) {
	w, g, req, _ := realWorld(t)
	g.sleepMS = 700
	p := w.prepare(req, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	rep := p.Run(ctx, Terminal{})
	if time.Since(start) < 600*time.Millisecond {
		t.Errorf("Run returned after %s: the installer was not waited for", time.Since(start))
	}
	if len(g.records) != 1 || !g.records[0].Done {
		t.Fatalf("the installer did not finish: %+v", g.records)
	}
	if !rep.Interrupted || rep.Items[0].Outcome != Installed {
		t.Errorf("interrupted %v item %+v", rep.Interrupted, rep.Items[0])
	}
}
