package remoteplan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Machine safety (design note section 12): every test here plans for a
// pretend machine. The package managers are a fakeMachine (a proc.Runner
// that starts nothing), detection, presence and the files the engine looks
// at are fakes, and every folder envmgr or a manager could reach (the envmgr
// home, the person's home, the XDG and Windows profile folders, the
// temporary folder) is a new temporary folder.

// isolate points every folder a test could reach at new temporary folders.
func isolate(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	for _, v := range []string{
		"ENVMGR_HOME", "HOME", "USERPROFILE",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"APPDATA", "LOCALAPPDATA", "TMP", "TEMP", "TMPDIR",
	} {
		dir := filepath.Join(base, strings.ToLower(v))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal("a temporary folder could not be made")
		}
		t.Setenv(v, dir)
	}
}

const chocoPath = `C:\ProgramData\chocolatey\bin\choco.exe`

// fakeMachine plays the package managers of a pretend machine for the
// install engine's read-only questions. It never starts a process: Query
// answers from what it holds, and Attach fails the test, because nothing a
// plan does may start a program.
type fakeMachine struct {
	t  *testing.T
	mu sync.Mutex

	installed map[string]bool // "manager:id"
	known     map[string]bool // ids apt-cache knows exactly
	failing   map[string]bool // "manager:id": its presence query fails (dpkg-query exits 2)

	queries []proc.Spec
	attachs int
}

func newMachine(t *testing.T) *fakeMachine {
	return &fakeMachine{t: t, installed: map[string]bool{}, known: map[string]bool{}, failing: map[string]bool{}}
}

func key(m pkgid.Manager, id string) string { return string(m) + ":" + id }

// program is the last element of a program path: test messages name the
// program, never its path or command line.
func program(p string) string {
	return p[strings.LastIndexAny(p, `/\`)+1:]
}

func result(code int, out string) proc.Result {
	return proc.Result{ExitCode: code, Stdout: []byte(out)}
}

func (f *fakeMachine) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, s)
	if err := ctx.Err(); err != nil {
		return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrCanceled, err)
	}
	if s.Env == nil || s.Dir == "" || limit <= 0 {
		f.t.Errorf("a query of %s has no environment, working folder or time limit", program(s.Path))
	}
	args := s.Args
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	stderr := func(text string) {
		if s.Stderr != nil {
			_, _ = s.Stderr.Write([]byte(text))
		}
	}
	switch {
	case s.Path == manager.DpkgQueryPath:
		k := key(pkgid.Apt, last)
		switch {
		case f.failing[k]:
			return result(2, ""), nil
		case f.installed[k]:
			return result(0, last+" installed\n"), nil
		}
		stderr("dpkg-query: no packages found matching " + last + "\n")
		return result(1, ""), nil
	case s.Path == manager.AptCachePath:
		if f.known[last] {
			return result(0, last+"\n"), nil
		}
		return result(0, ""), nil
	case strings.HasSuffix(s.Path, "/brew") && len(args) > 0 && args[0] == "list":
		// brew list --formula -1: every installed formula (never empty).
		out := "base-tool\n"
		for k := range f.installed {
			if id, ok := strings.CutPrefix(k, string(pkgid.Brew)+":"); ok {
				out += id + "\n"
			}
		}
		return result(0, out), nil
	case strings.HasSuffix(s.Path, `\winget.exe`) && len(args) > 2 && args[0] == "list":
		if f.installed[key(pkgid.Winget, args[2])] {
			return result(0, "Name Id Version\nX "+args[2]+" 1.0\n"), nil
		}
		return result(int(int32(-1978335212)), ""), nil // winget's "no installed package found"
	case s.Path == chocoPath && len(args) == 1 && args[0] == "--version":
		return result(0, "2.2.2\n"), nil
	case s.Path == chocoPath && len(args) > 1 && args[0] == "list":
		if f.installed[key(pkgid.Choco, args[1])] {
			return result(0, args[1]+"|1.0\n"), nil
		}
		return result(0, ""), nil
	}
	f.t.Errorf("an unexpected query of %s (%d arguments)", program(s.Path), len(args))
	return proc.Result{}, errors.New("unexpected query")
}

// Attach fails the test: the planner, and the engine under plan-only
// options, never start a program.
func (f *fakeMachine) Attach(s proc.Spec) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachs++
	f.t.Errorf("the plan started %s", program(s.Path))
	return -1, errors.New("a plan starts no program")
}

func (f *fakeMachine) queryCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

func (f *fakeMachine) attachCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attachs
}

// fileInfo is what the fake probe and presence lookups report.
type fileInfo struct {
	name string
	mode fs.FileMode
}

func (i fileInfo) Name() string       { return i.name }
func (i fileInfo) Size() int64        { return 1 }
func (i fileInfo) Mode() fs.FileMode  { return i.mode }
func (i fileInfo) ModTime() time.Time { return time.Time{} }
func (i fileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fileInfo) Sys() any           { return nil }

func notExist(op, p string) error { return &fs.PathError{Op: op, Path: p, Err: fs.ErrNotExist} }

// fakeFiles is the file access of the engine's Windows queries and of
// detection: nothing exists, and every drive is a local fixed disk.
type fakeFiles struct{}

func (fakeFiles) Stat(p string) (fs.FileInfo, error)      { return nil, notExist("stat", p) }
func (fakeFiles) ReadDir(p string) ([]fs.DirEntry, error) { return nil, notExist("readdir", p) }
func (fakeFiles) ReadFile(p string) ([]byte, error)       { return nil, notExist("read", p) }
func (fakeFiles) Lstat(p string) (fs.FileInfo, error)     { return nil, notExist("lstat", p) }
func (fakeFiles) Readlink(p string) (string, error)       { return "", notExist("readlink", p) }
func (fakeFiles) Drive(byte) (platform.DriveInfo, error) {
	return platform.DriveInfo{Device: `\Device\HarddiskVolume3`, Global: `\Device\HarddiskVolume3`, Type: platform.DriveFixed}, nil
}

// The pretend machines and their managers, as detection would report them.
var (
	debian     = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "debian", VersionID: "13"}}
	winMachine = platform.Machine{OS: "windows", Arch: "amd64"}

	aptInfo    = platform.ManagerInfo{Manager: pkgid.Apt, Path: manager.AptPath, Usable: true}
	wingetInfo = platform.ManagerInfo{Manager: pkgid.Winget, Path: `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, Usable: true}
	chocoInfo  = platform.ManagerInfo{Manager: pkgid.Choco, Path: chocoPath, Usable: true}
)

// The environments of the pretend machines. The Windows one has no PATH:
// presence on Windows looks at the drives of the machine the test runs on,
// and a test looks at nothing real.
var (
	unixEnv    = []string{"PATH=/home/ana/bin:/usr/bin:/bin", "HOME=/home/ana", "TERM=xterm-256color"}
	windowsEnv = []string{`USERPROFILE=C:\Users\ana`, `SystemRoot=C:\Windows`, `ProgramData=C:\ProgramData`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}
)

// world is one test's pretend machine: the fake programs, the service and
// host that plan for it, and the planner that uses them. Changing a field
// changes what the next plan sees (except env: call useEnv).
type world struct {
	t        *testing.T
	m        *fakeMachine
	home     string
	machine  platform.Machine
	managers []platform.ManagerInfo
	bins     map[string]bool // executables the presence lookup finds
	sudo     install.Sudo
	env      []string
	workDirs int
	planner  *Planner
}

func newWorld(t *testing.T, machine platform.Machine, managers ...platform.ManagerInfo) *world {
	t.Helper()
	isolate(t)
	w := &world{t: t, m: newMachine(t), home: t.TempDir(), machine: machine, managers: managers,
		bins: map[string]bool{}, sudo: install.Sudo{Path: "/usr/bin/sudo", RootDir: "/"}}
	w.env = unixEnv
	if machine.OS == "windows" {
		w.env = windowsEnv
	}
	w.planner = &Planner{Service: w.service(), Host: w.host()}
	return w
}

// debianWorld: apt, which knows jq, ripgrep, git, curl and tmux; nothing is
// installed.
func debianWorld(t *testing.T) *world {
	w := newWorld(t, debian, aptInfo)
	for _, id := range []string{"jq", "ripgrep", "git", "curl", "tmux"} {
		w.m.known[id] = true
	}
	return w
}

func (w *world) service() *packages.Service {
	return &packages.Service{
		HomeDir: w.home,
		Environ: slices.Clone(w.env),
		Detect:  func(context.Context) platform.Machine { return w.machine },
		Probe:   fakeFiles{},
		Stat: func(p string) (fs.FileInfo, error) {
			if w.bins[p] {
				return fileInfo{name: program(p), mode: 0o755}, nil
			}
			return nil, notExist("stat", p)
		},
		DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
			return slices.Clone(w.managers)
		},
	}
}

// useEnv makes the next plans use env as the agent's environment.
func (w *world) useEnv(env []string) {
	w.env = env
	w.planner.Service = w.service()
}

func (w *world) host() *install.Host {
	return &install.Host{
		Runner:     w.m,
		Now:        func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
		Files:      fakeFiles{},
		CheckChoco: func(platform.Probe) error { return nil },
		Sudo:       func() install.Sudo { return w.sudo },
		WorkDir: func(bool) (string, func(), error) {
			w.workDirs++
			if w.machine.OS == "windows" {
				return fmt.Sprintf(`C:\Users\ana\AppData\Local\Temp\envmgr-run-%d`, w.workDirs), func() {}, nil
			}
			return fmt.Sprintf("/tmp/envmgr-run-%d", w.workDirs), func() {}, nil
		},
		WinDirs: func() (install.WinDirs, error) {
			return install.WinDirs{SystemRoot: `C:\Windows`, ProgramFiles: `C:\Program Files`, ProgramFilesX86: `C:\Program Files (x86)`}, nil
		},
	}
}

// writeFile writes the package file of the envmgr home (the one a groups
// request plans from).
func (w *world) writeFile(content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.home, pkgfile.FileName), []byte(content), 0o600); err != nil {
		w.t.Fatal("the package file could not be written")
	}
}

func (w *world) plan(s pkgrequest.Spec) pkgrequest.Plan {
	w.t.Helper()
	pl, err := w.planner.Plan(context.Background(), s)
	if err != nil {
		w.t.Fatalf("Plan: %s", describe(err))
	}
	return pl
}

// prepareAttended prepares s as the approval on the machine would
// (`envmgr packages pending approve`: the same request, attended options).
// It takes the install lock; the test closes it.
func (w *world) prepareAttended(s pkgrequest.Spec) *install.Prepared {
	w.t.Helper()
	p, err := w.planner.Host.Prepare(context.Background(), w.planner.Service, RequestFor(s), install.Options{})
	if err != nil {
		// The engine's text may name paths: say only what kind of error.
		w.t.Fatalf("the attended Prepare failed (refused %v, locked %v)", errors.Is(err, install.ErrRefused), errors.Is(err, install.ErrLocked))
	}
	w.t.Cleanup(func() { _ = p.Close() })
	return p
}

func names(n ...string) pkgrequest.Spec  { return pkgrequest.Spec{Names: n} }
func groups(g ...string) pkgrequest.Spec { return pkgrequest.Spec{Groups: g} }

func itemOf(t *testing.T, pl pkgrequest.Plan, name string) pkgrequest.PlanItem {
	t.Helper()
	for _, it := range pl.Items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("the summary has no item %s", name)
	return pkgrequest.PlanItem{}
}

// refusalCode is the code of a *pkgrequest.Refusal, or "" for another error.
func refusalCode(err error) string {
	var r *pkgrequest.Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}
