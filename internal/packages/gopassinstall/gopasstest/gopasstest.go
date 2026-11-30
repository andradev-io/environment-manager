// Package gopasstest is the pretend machine of the gopass install tests
// (gopassinstall and `envmgr secrets install`): the machine fixtures of
// internal/platform, a proc.Runner that plays brew, nix, winget, scoop,
// choco, apt, dnf, pacman and sudo, and a gopass check. It never starts a process, runs no package
// manager, sudo or gopass, and is imported by tests only.
package gopasstest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// Fixture is one of internal/platform's machine fixtures.
type Fixture struct {
	Name     string
	Machine  platform.Machine
	Managers []platform.ManagerInfo
}

// Machines loads every fixture of internal/platform/testdata/machines.
func Machines(t testing.TB) map[string]Fixture {
	t.Helper()
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller")
	}
	dir := filepath.Join(filepath.Dir(self), "..", "..", "..", "platform", "testdata", "machines")
	paths, err := filepath.Glob(filepath.Join(dir, "*.golden.json"))
	if err != nil || len(paths) < 20 {
		t.Fatalf("machine fixtures in %s: %d, %v", dir, len(paths), err)
	}
	out := map[string]Fixture{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var g struct {
			OS, Arch string
			Distro   platform.Distro
			WSL      bool
			Managers []platform.ManagerInfo
		}
		if err := json.Unmarshal(data, &g); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		name := strings.TrimSuffix(filepath.Base(p), ".golden.json")
		out[name] = Fixture{Name: name, Machine: platform.Machine{OS: g.OS, Arch: g.Arch, Distro: g.Distro, WSL: g.WSL}, Managers: g.Managers}
	}
	return out
}

// Machine returns one fixture.
func Machine(t testing.TB, name string) Fixture {
	t.Helper()
	fx, ok := Machines(t)[name]
	if !ok {
		t.Fatalf("no machine fixture %s", name)
	}
	return fx
}

// With returns fx with m added (or replacing the same manager).
func (fx Fixture) With(m platform.ManagerInfo) Fixture {
	out := fx
	out.Managers = nil
	found := false
	for _, x := range fx.Managers {
		if x.Manager == m.Manager {
			x, found = m, true
		}
		out.Managers = append(out.Managers, x)
	}
	if !found {
		out.Managers = append(out.Managers, m)
	}
	return out
}

// Without returns fx without the managers named.
func (fx Fixture) Without(ms ...pkgid.Manager) Fixture {
	out := fx
	out.Managers = nil
	for _, x := range fx.Managers {
		drop := false
		for _, m := range ms {
			drop = drop || x.Manager == m
		}
		if !drop {
			out.Managers = append(out.Managers, x)
		}
	}
	return out
}

// Managers as detection reports them, to add to fixtures.
var (
	BrewLinux = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/home/linuxbrew/.linuxbrew/bin/brew", Usable: true}
	NixLinux  = platform.ManagerInfo{Manager: pkgid.Nix, Path: "/nix/var/nix/profiles/default/bin/nix", Usable: true}
)

// Runner plays the package managers. Every program it does not know fails
// the test.
type Runner struct {
	t  testing.TB
	mu sync.Mutex

	// Installed holds "manager:id" of what is installed.
	Installed map[string]bool
	// InstallExit is the exit code of an install ("manager:id"; default 0).
	InstallExit map[string]int
	// OnAttach runs before every attached program (an installer).
	OnAttach func(s proc.Spec)
	// ScoopRoot is the user root of scoop (installs create its app folders).
	ScoopRoot string
	// NotInRepos holds "manager:id" of names the apt, dnf or pacman
	// repositories do not have: their exact-name check does not find them.
	NotInRepos map[string]bool

	queries, attached []proc.Spec
	files             map[string]bool // Windows: paths that exist (true: folder)
}

// ProbeBuild reports the envmgr_preflightprobe build. The apt, dnf and pacman
// exact-name checks are proven in every build since 2026-11-29, so it no
// longer changes what these tests see; it is kept for tests that say so.
func ProbeBuild() bool { return manager.PreflightProbeBuild() }

// QueriesAbout are the queries whose last argument is one of ids.
func (r *Runner) QueriesAbout(ids ...string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.queries {
		if len(s.Args) == 0 {
			continue
		}
		last := s.Args[len(s.Args)-1]
		for _, id := range ids {
			if last == id || strings.HasSuffix(last, "#"+id) {
				out = append(out, strings.Join(append([]string{s.Path}, s.Args...), " "))
			}
		}
	}
	return out
}

// Key is "manager:id".
func Key(m pkgid.Manager, id string) string { return string(m) + ":" + id }

func (r *Runner) has(m pkgid.Manager, id string) bool { return r.Installed[Key(m, id)] }

// listing is the installed ids of m, one per line (the caller holds r.mu).
func (r *Runner) listing(m pkgid.Manager) string {
	var ids []string
	for k, ok := range r.Installed {
		if id, found := strings.CutPrefix(k, string(m)+":"); found && ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := ""
	for _, id := range ids {
		out += id + "\n"
	}
	return out
}

// Queries are the read-only programs started so far (path and args).
func (r *Runner) Queries() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return lines(r.queries)
}

// Attached are the installers started so far (path and args).
func (r *Runner) Attached() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return lines(r.attached)
}

// AttachedSpecs are the specs of the installers started so far.
func (r *Runner) AttachedSpecs() []proc.Spec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proc.Spec(nil), r.attached...)
}

func lines(specs []proc.Spec) []string {
	var out []string
	for _, s := range specs {
		out = append(out, strings.Join(append([]string{s.Path}, s.Args...), " "))
	}
	return out
}

func res(code int, out string) proc.Result { return proc.Result{ExitCode: code, Stdout: []byte(out)} }

// wingetNotFound is 0x8A150014 as Go reports it.
const wingetNotFound = -1978335212

func lower(s string) string { return strings.ToLower(s) }

// Query answers the presence queries.
func (r *Runner) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, s)
	if err := ctx.Err(); err != nil {
		return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrCanceled, err)
	}
	if limit <= 0 {
		r.t.Errorf("query %s without a limit", s.Path)
	}
	args := s.Args
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	p := lower(s.Path)
	switch {
	case strings.HasSuffix(p, "/brew") && len(args) > 1 && args[0] == "list":
		// brew list --formula|--cask -1: every installed name of that kind.
		m := pkgid.Brew
		if args[1] == "--cask" {
			m = pkgid.BrewCask
		}
		return res(0, r.listing(m)), nil
	case strings.HasSuffix(p, "/nix") && strings.Contains(strings.Join(args, " "), "profile list"):
		elems := map[string]any{}
		for k := range r.Installed {
			if id, ok := strings.CutPrefix(k, "nix:"); ok {
				elems[id] = map[string]any{"active": true, "attrPath": "legacyPackages.x86_64-linux." + id}
			}
		}
		b, _ := json.Marshal(map[string]any{"version": 3, "elements": elems})
		return res(0, string(b)), nil
	case strings.HasSuffix(p, `\winget.exe`) && len(args) > 2 && args[0] == "list":
		if r.has(pkgid.Winget, args[2]) {
			return res(0, "Name Id Version\nX "+args[2]+" 1.0\n"), nil
		}
		return res(wingetNotFound, ""), nil
	case s.Path == manager.RpmPath:
		// dnf's presence query (asked as "another manager" on RHEL).
		if r.has(pkgid.Dnf, last) {
			return res(0, last+"\n"), nil
		}
		return res(1, "package "+last+" is not installed\n"), nil
	// The apt, dnf and pacman queries: every id is known to the repositories
	// unless NotInRepos says otherwise; nothing is installed unless Installed
	// says.
	case s.Path == manager.DpkgQueryPath:
		if r.has(pkgid.Apt, last) {
			return res(0, last+" installed\n"), nil
		}
		if s.Stderr != nil {
			fmt.Fprintf(s.Stderr, "dpkg-query: no packages found matching %s\n", last)
		}
		return res(1, ""), nil
	case s.Path == manager.AptCachePath:
		if r.NotInRepos[Key(pkgid.Apt, last)] {
			return res(0, last+"-doc\n"), nil
		}
		return res(0, last+"\n"), nil
	case s.Path == manager.DnfPath && len(args) > 0 && args[0] == "repoquery":
		if r.NotInRepos[Key(pkgid.Dnf, last)] {
			return res(0, ""), nil
		}
		return res(0, last+"\n"), nil
	case s.Path == manager.PacmanPath && len(args) == 1 && args[0] == "-Qq":
		// Every installed name; a real system always has some, so an empty
		// list would read as unknown.
		return res(0, "filesystem\n"+r.listing(pkgid.Pacman)), nil
	case s.Path == "/usr/bin/sudo" && len(args) > 2 && args[0] == "-n" && args[1] == "-l":
		// Unattended: sudo would need a password (no NOPASSWD rule).
		return res(1, ""), nil
	case s.Path == manager.PacmanPath && len(args) > 0 && args[0] == "-Si":
		if r.NotInRepos[Key(pkgid.Pacman, last)] {
			if s.Stderr != nil {
				fmt.Fprintf(s.Stderr, "error: package '%s' was not found\n", last)
			}
			return res(1, ""), nil
		}
		return res(0, "Repository : extra\nName : "+last+"\n"), nil
	case strings.HasSuffix(p, `\choco.exe`) && len(args) == 1 && args[0] == "--version":
		return res(0, "2.2.2\n"), nil
	case strings.HasSuffix(p, `\choco.exe`) && len(args) > 1 && args[0] == "list":
		if r.has(pkgid.Choco, args[1]) {
			return res(0, args[1]+"|1.0\n"), nil
		}
		return res(0, ""), nil
	}
	r.t.Errorf("unexpected query %s %q", s.Path, s.Args)
	return proc.Result{}, errors.New("unexpected query")
}

// Attach plays an installer.
func (r *Runner) Attach(s proc.Spec) (int, error) {
	if r.OnAttach != nil {
		r.OnAttach(s)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attached = append(r.attached, s)
	path, args := s.Path, s.Args
	if path == "/usr/bin/sudo" {
		// sudo -v and sudo -k succeed; sudo -- <program> plays the program.
		if len(args) == 1 && (args[0] == "-v" || args[0] == "-k") {
			return 0, nil
		}
		if len(args) > 1 && args[0] == "--" {
			path, args = args[1], args[2:]
		}
	}
	m, id, ok := installTarget(path, args)
	if !ok {
		r.t.Errorf("unexpected program %s %q", s.Path, s.Args)
		return 127, nil
	}
	code := r.InstallExit[Key(m, id)]
	if code == 0 {
		r.Installed[Key(m, id)] = true
		switch m {
		case pkgid.Scoop:
			app := r.ScoopRoot + `\apps\` + id
			r.files[app], r.files[app+`\current`], r.files[app+`\current\scoop-manifest.json`] = true, true, false
		case pkgid.Choco:
			r.files[`C:\ProgramData\chocolatey\lib\`+id] = true
		}
	}
	return code, nil
}

func installTarget(path string, args []string) (pkgid.Manager, string, bool) {
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	p := lower(path)
	switch {
	case strings.HasSuffix(p, "/brew") && len(args) > 1 && args[0] == "install":
		if args[1] == "--cask" {
			return pkgid.BrewCask, last, true
		}
		return pkgid.Brew, last, true
	case strings.HasSuffix(p, "/nix"):
		return pkgid.Nix, strings.TrimPrefix(last, "nixpkgs#"), true
	case strings.HasSuffix(p, `\winget.exe`) && len(args) > 2 && args[0] == "install":
		return pkgid.Winget, args[2], true
	case strings.HasSuffix(p, `\powershell.exe`):
		_, id, _ := strings.Cut(last, "/")
		return pkgid.Scoop, id, true
	case strings.HasSuffix(p, `\choco.exe`) && len(args) > 1 && args[0] == "install":
		return pkgid.Choco, args[1], true
	case path == manager.AptPath && len(args) > 0 && args[0] == "install":
		return pkgid.Apt, last, true
	case path == manager.DnfPath && len(args) > 0 && args[0] == "install":
		return pkgid.Dnf, last, true
	case path == manager.PacmanPath && len(args) > 0 && args[0] == "-S":
		return pkgid.Pacman, last, true
	}
	return "", "", false
}

// files is the probe of the Windows queries.
type files struct{ r *Runner }

type info struct {
	name string
	dir  bool
	exec bool
}

func (i info) Name() string { return i.name }
func (i info) Size() int64  { return 1 }
func (i info) Mode() fs.FileMode {
	switch {
	case i.dir:
		return fs.ModeDir | 0o755
	case i.exec:
		return 0o755
	}
	return 0o644
}
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.dir }
func (i info) Sys() any           { return nil }

func (p files) Stat(path string) (fs.FileInfo, error) {
	p.r.mu.Lock()
	defer p.r.mu.Unlock()
	if dir, ok := p.r.files[path]; ok {
		return info{name: path, dir: dir}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}
func (p files) ReadDir(path string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: path, Err: fs.ErrNotExist}
}
func (p files) ReadFile(path string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrNotExist}
}
func (p files) Drive(byte) (platform.DriveInfo, error) {
	return platform.DriveInfo{Device: `\Device\HarddiskVolume3`, Global: `\Device\HarddiskVolume3`, Type: platform.DriveFixed}, nil
}

// Environments of the fixtures (the cleaned environment of a person).
var (
	UnixEnv    = []string{"PATH=/home/ana/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/home/ana", "TERM=xterm-256color"}
	WindowsEnv = []string{`Path=C:\Windows\System32;C:\Users\ana\bin`, `USERPROFILE=C:\Users\ana`, `SystemRoot=C:\Windows`, `ProgramData=C:\ProgramData`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}
)

// World is one test's machine.
type World struct {
	T       testing.TB
	Fixture Fixture
	Runner  *Runner
	Service *packages.Service
	Host    *install.Host
	// Bins are binaries found on PATH (presence), by full path.
	Bins map[string]bool
	// Before is gopass as checked before anything ran; AfterStatus once an
	// install of gopass ran (default: Before).
	Before      secretcheck.StoreStatus
	AfterStatus *secretcheck.StoreStatus

	mu     sync.Mutex
	checks int
}

// NewWorld is fx with nothing installed and no gopass.
func NewWorld(t testing.TB, fx Fixture) *World {
	t.Helper()
	w := &World{T: t, Fixture: fx, Bins: map[string]bool{}, Before: secretcheck.StoreStatus{State: secretcheck.NotInstalled}}
	w.Runner = &Runner{t: t, Installed: map[string]bool{}, InstallExit: map[string]int{}, NotInRepos: map[string]bool{}, files: map[string]bool{}, ScoopRoot: scoopRoot(fx)}
	env := UnixEnv
	if fx.Machine.OS == "windows" {
		env = WindowsEnv
	}
	machine := fx.Machine
	w.Service = &packages.Service{
		HomeDir: t.TempDir(),
		Environ: append([]string(nil), env...),
		Detect:  func(context.Context) platform.Machine { return machine },
		Probe:   files{w.Runner},
		Stat: func(p string) (fs.FileInfo, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if machine.OS != "windows" {
				// A Unix machine described on a Windows host may be looked up
				// with the host's separator.
				p = strings.ReplaceAll(p, `\`, "/")
			}
			if w.Bins[p] {
				return info{name: p, exec: true}, nil
			}
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		},
		DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
			return append([]platform.ManagerInfo(nil), w.Fixture.Managers...)
		},
	}
	n := 0
	w.Host = &install.Host{
		Runner:     w.Runner,
		Now:        func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
		Files:      files{w.Runner},
		CheckChoco: func(platform.Probe) error { return nil },
		// The Windows machine is described, not read: on any OS.
		WinDirs: func() (install.WinDirs, error) {
			return install.WinDirs{SystemRoot: `C:\Windows`, ProgramFiles: `C:\Program Files`, ProgramFilesX86: `C:\Program Files (x86)`}, nil
		},
		WorkDir: func(bool) (string, func(), error) {
			n++
			if machine.OS == "windows" {
				return fmt.Sprintf(`C:\Users\ana\AppData\Local\Temp\envmgr-run-%d`, n), func() {}, nil
			}
			return fmt.Sprintf("/tmp/envmgr-run-%d", n), func() {}, nil
		},
	}
	return w
}

func scoopRoot(fx Fixture) string {
	for _, m := range fx.Managers {
		if m.Manager == pkgid.Scoop && m.Path != "" {
			return strings.TrimSuffix(m.Path, `\apps\scoop\current\bin\scoop.ps1`)
		}
	}
	return `C:\Users\ana\scoop`
}

// Status is the gopass check of the world.
func (w *World) Status(context.Context) secretcheck.StoreStatus {
	w.mu.Lock()
	w.checks++
	w.mu.Unlock()
	if w.AfterStatus != nil {
		for k := range w.Runner.installedCopy() {
			if strings.HasSuffix(k, ":gopass") || strings.HasSuffix(k, ":gopass.gopass") {
				return *w.AfterStatus
			}
		}
	}
	return w.Before
}

// Checks is how often gopass was checked.
func (w *World) Checks() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.checks
}

func (r *Runner) installedCopy() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]bool{}
	for k, v := range r.Installed {
		if v {
			out[k] = true
		}
	}
	return out
}

// InstalledKeys lists what is installed, sorted.
func (r *Runner) InstalledKeys() []string {
	var out []string
	for k := range r.installedCopy() {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
