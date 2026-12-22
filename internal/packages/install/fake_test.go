package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// fakeMachine is a proc.Runner that plays the package managers and sudo of a
// pretend machine. It never starts a process: every program it does not know
// fails the test. It keeps what is installed per manager, which exact names
// the root managers know, and sudo's cached credential ("ticket").
type fakeMachine struct {
	t  *testing.T
	mu sync.Mutex

	installed map[string]bool // "manager:id"
	known     map[string]bool // "manager:id" names apt-cache/dnf/pacman know exactly
	lists     bool            // apt has package lists (else apt-cache knows nothing)

	installExit  map[string]int // "manager:id": exit code of its install (default 0)
	noEffect     map[string]bool
	queryErr     map[string]error // "manager:id": the Installed query fails
	queryCount   map[string]int
	presentAfter map[string]int // "manager:id": becomes installed at the n-th query (n>=1)

	sudoPath         string
	ticket           bool // sudo has a cached credential for this terminal
	noPassword       bool // NOPASSWD: sudo -n works without a ticket
	validateExit     int  // sudo -v
	dropExit         int  // sudo -k
	escalations      []string
	unelevatedSaw    []bool // per unelevated install: could it have used sudo -n?
	onAttach         func(s proc.Spec)
	queries, attachs []proc.Spec
	events           []string
	files            map[string]bool // Windows: paths that exist (true: folder)
}

func newMachine(t *testing.T) *fakeMachine {
	return &fakeMachine{t: t, installed: map[string]bool{}, known: map[string]bool{}, lists: true,
		installExit: map[string]int{}, noEffect: map[string]bool{}, queryErr: map[string]error{},
		queryCount: map[string]int{}, presentAfter: map[string]int{}, sudoPath: "/usr/bin/sudo", files: map[string]bool{}}
}

func key(m pkgid.Manager, id string) string { return string(m) + ":" + id }

func (f *fakeMachine) has(m pkgid.Manager, id string) bool {
	k := key(m, id)
	f.queryCount[k]++
	if n := f.presentAfter[k]; n > 0 && f.queryCount[k] >= n {
		f.installed[k] = true
	}
	return f.installed[k]
}

func (f *fakeMachine) log(format string, a ...any) {
	f.events = append(f.events, fmt.Sprintf(format, a...))
}

func (f *fakeMachine) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, s)
	if err := ctx.Err(); err != nil {
		return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrCanceled, err)
	}
	if limit <= 0 {
		f.t.Errorf("query %s without a limit", s.Path)
	}
	f.checkSpec("query", s)
	args := s.Args
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	answer := func(m pkgid.Manager, id string, yes, no proc.Result) (proc.Result, error) {
		f.log("query %s %s", m, id)
		if err := f.queryErr[key(m, id)]; err != nil {
			return proc.Result{}, err
		}
		if f.has(m, id) {
			return yes, nil
		}
		return no, nil
	}
	// stderr writes text to the query's standard error, as the tool would.
	stderr := func(text string) {
		if s.Stderr != nil {
			_, _ = s.Stderr.Write([]byte(text))
		}
	}
	// listing answers a query that lists every installed name of m (pacman
	// -Qq, brew list, flatpak list): the ids this machine has for m. The
	// event names each id the listing reports on, as a per-id query did.
	listing := func(m pkgid.Manager) (proc.Result, error) {
		ids := map[string]bool{}
		for _, set := range []map[string]bool{f.installed, f.noEffect} {
			for k := range set {
				ids[k] = true
			}
		}
		for k := range f.presentAfter {
			ids[k] = true
		}
		for k := range f.queryErr {
			ids[k] = true
		}
		var keys []string
		for k := range ids {
			if strings.HasPrefix(k, string(m)+":") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		// A filler line: a real listing is never empty. Every line must be a
		// valid id of the manager, so flatpak's is an application id.
		out := "base-tool\n"
		if m == pkgid.Flatpak {
			out = "org.example.BaseTool\n"
		}
		for _, k := range keys {
			id := strings.TrimPrefix(k, string(m)+":")
			f.log("query %s %s", m, id)
			if err := f.queryErr[k]; err != nil {
				return proc.Result{}, err
			}
			if f.has(m, id) {
				out += id + "\n"
			}
		}
		return res(0, out), nil
	}
	switch {
	case s.Path == manager.DpkgQueryPath:
		r, err := answer(pkgid.Apt, last, res(0, last+" installed\n"), res(1, ""))
		if err == nil && r.ExitCode == 1 {
			stderr("dpkg-query: no packages found matching " + last + "\n")
		}
		return r, err
	case s.Path == manager.AptCachePath:
		f.log("preflight apt %s", last)
		if f.lists && f.known[key(pkgid.Apt, last)] {
			return res(0, last+"\n"), nil
		}
		return res(0, ""), nil
	case s.Path == manager.RpmPath:
		return answer(pkgid.Dnf, last, res(0, last+"\n"), res(1, "package "+last+" is not installed\n"))
	case s.Path == manager.DnfPath && args[0] == "repoquery":
		f.log("preflight dnf %s", last)
		if f.known[key(pkgid.Dnf, last)] {
			return res(0, last+"\n"), nil
		}
		return res(0, ""), nil
	case s.Path == manager.PacmanPath && args[0] == "-Qq":
		return listing(pkgid.Pacman)
	case s.Path == manager.PacmanPath && args[0] == "-Si":
		f.log("preflight pacman %s", last)
		if f.known[key(pkgid.Pacman, last)] {
			return res(0, "Repository : extra\nName : "+last+"\n"), nil
		}
		stderr("error: package '" + last + "' was not found\n")
		return res(1, ""), nil
	case strings.HasSuffix(s.Path, "/brew") && args[0] == "list":
		m := pkgid.Brew
		if args[1] == "--cask" {
			m = pkgid.BrewCask
		}
		return listing(m)
	case strings.HasSuffix(s.Path, "/flatpak") && args[0] == "list":
		return listing(pkgid.Flatpak)
	case strings.HasSuffix(s.Path, `\winget.exe`) && args[0] == "list":
		id := args[2]
		return answer(pkgid.Winget, id, res(0, "Name Id Version\nX "+id+" 1.0\n"), res(int(int32(-1978335212)), ""))
	case s.Path == `C:\ProgramData\chocolatey\bin\choco.exe` && args[0] == "--version":
		return res(0, "2.2.2\n"), nil
	case s.Path == `C:\ProgramData\chocolatey\bin\choco.exe` && args[0] == "list":
		id := args[1]
		if f.has(pkgid.Choco, id) {
			f.log("query choco %s", id)
			f.files[`C:\ProgramData\chocolatey\lib\`+id] = true
			return res(0, id+"|1.0\n"), nil
		}
		f.log("query choco %s", id)
		return res(0, ""), nil
	case strings.HasSuffix(s.Path, "/nix") && len(args) >= 5 && args[2] == "profile" && args[3] == "list":
		// version 3 layout: one element per installed nix package.
		f.log("query /usr/bin/nix profile list")
		var elems []string
		for k := range f.installed {
			if id, ok := strings.CutPrefix(k, "nix:"); ok && f.installed[k] {
				elems = append(elems, fmt.Sprintf(`"%s":{"active":true,"attrPath":"legacyPackages.x86_64-linux.%s","storePaths":["/nix/store/x-%s"]}`, id, id, id))
			}
		}
		return res(0, `{"version":3,"elements":{`+strings.Join(elems, ",")+`}}`), nil
	case s.Path == f.sudoPath && len(args) >= 3 && args[0] == "-n" && args[1] == "-l":
		f.log("query sudo -n -l %s", strings.Join(args[3:], " "))
		// A detached query sees no ticket of the terminal: only NOPASSWD.
		if f.noPassword {
			return res(0, strings.Join(args[3:], " ")+"\n"), nil
		}
		return res(1, ""), nil
	}
	f.t.Errorf("unexpected query %s %q", s.Path, s.Args)
	return proc.Result{}, errors.New("unexpected query")
}

func res(code int, out string) proc.Result { return proc.Result{ExitCode: code, Stdout: []byte(out)} }

// checkSpec: every program has an absolute path, a non-nil environment and a
// working directory.
func (f *fakeMachine) checkSpec(kind string, s proc.Spec) {
	if !(strings.HasPrefix(s.Path, "/") || len(s.Path) > 2 && s.Path[1] == ':') {
		f.t.Errorf("%s %s: not an absolute path", kind, s.Path)
	}
	if s.Env == nil {
		f.t.Errorf("%s %s: nil environment", kind, s.Path)
	}
	if s.Dir == "" {
		f.t.Errorf("%s %s: no working directory", kind, s.Path)
	}
}

func (f *fakeMachine) Attach(s proc.Spec) (int, error) {
	if f.onAttach != nil {
		f.onAttach(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachs = append(f.attachs, s)
	f.checkSpec("attach", s)
	args := s.Args
	if s.Path == f.sudoPath {
		switch {
		case len(args) == 1 && args[0] == "-v":
			f.log("sudo -v")
			if f.validateExit == 0 {
				f.ticket = true
			}
			return f.validateExit, nil
		case len(args) == 1 && args[0] == "-k":
			f.log("sudo -k")
			if f.dropExit == 0 {
				f.ticket = false
			}
			return f.dropExit, nil
		}
		i := 0
		nonInteractive := false
		for ; i < len(args) && args[i] != "--"; i++ {
			if args[i] == "-n" {
				nonInteractive = true
			} else {
				f.t.Errorf("sudo got the option %q", args[i])
			}
		}
		if i >= len(args)-1 {
			f.t.Errorf("sudo without -- and a command: %q", args)
			return 1, nil
		}
		if s.Dir != "/" {
			f.t.Errorf("sudo runs in %s, not /", s.Dir)
		}
		if !f.ticket && !f.noPassword {
			if nonInteractive {
				f.log("sudo -n refused (password required)")
				return 1, nil
			}
			f.t.Errorf("sudo would prompt in the middle of the run: no sudo -v first")
		}
		f.ticket = f.ticket || !f.noPassword
		f.escalations = append(f.escalations, strings.Join(args[i+1:], " "))
		return f.install(args[i+1], args[i+2:], true), nil
	}
	return f.install(s.Path, args, false), nil
}

// install plays one install command (path and args), as root or not.
func (f *fakeMachine) install(path string, args []string, root bool) int {
	m, id, ok := installTarget(path, args)
	if !ok {
		if path == manager.AptPath && len(args) == 1 && args[0] == "update" {
			f.log("apt-get update")
			f.lists = true
			return 0
		}
		f.t.Errorf("unexpected program %s %q", path, args)
		return 127
	}
	needsRoot := m == pkgid.Apt || m == pkgid.Dnf || m == pkgid.Pacman
	if needsRoot && !root {
		f.log("unelevated %s", path)
	}
	if !needsRoot {
		// An unelevated installer that tries sudo -n would succeed only while a
		// ticket is cached.
		f.unelevatedSaw = append(f.unelevatedSaw, f.ticket || f.noPassword)
	}
	f.log("install %s %s", m, id)
	code := f.installExit[key(m, id)]
	if !f.noEffect[key(m, id)] && (code == 0 || code == 3010 || code == 1641) {
		f.installed[key(m, id)] = true
		if m == pkgid.Scoop {
			app := `C:\Users\ana\scoop\apps\` + id
			f.files[app], f.files[app+`\current`], f.files[app+`\current\scoop-manifest.json`] = true, true, false
		}
	}
	return code
}

func installTarget(path string, args []string) (pkgid.Manager, string, bool) {
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	switch {
	case path == manager.AptPath && len(args) > 0 && args[0] == "install":
		return pkgid.Apt, last, true
	case path == manager.DnfPath && len(args) > 0 && args[0] == "install":
		return pkgid.Dnf, last, true
	case path == manager.PacmanPath && len(args) > 0 && args[0] == "-S":
		return pkgid.Pacman, last, true
	case strings.HasSuffix(path, "/brew") && len(args) > 1 && args[0] == "install":
		if args[1] == "--cask" {
			return pkgid.BrewCask, last, true
		}
		return pkgid.Brew, last, true
	case strings.HasSuffix(path, "/flatpak") && len(args) > 0 && args[0] == "install":
		return pkgid.Flatpak, last, true
	case strings.HasSuffix(path, "/nix"):
		return pkgid.Nix, strings.TrimPrefix(last, "nixpkgs#"), true
	case strings.HasSuffix(path, `\winget.exe`) && len(args) > 2 && args[0] == "install":
		return pkgid.Winget, args[2], true
	case strings.HasSuffix(path, `\powershell.exe`):
		_, id, _ := strings.Cut(last, "/")
		return pkgid.Scoop, id, true
	case path == `C:\ProgramData\chocolatey\bin\choco.exe` && len(args) > 1 && args[0] == "install":
		return pkgid.Choco, args[1], true
	}
	return "", "", false
}

func (f *fakeMachine) eventLog() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.events, "\n")
}

func (f *fakeMachine) attachCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.attachs)
}

// The probe of the Windows queries (scoop's apps, choco's lib) and of
// CheckChoco's drive check.
type fakeFiles struct{ m *fakeMachine }

type fakeInfo struct {
	name string
	dir  bool
}

func (i fakeInfo) Name() string { return i.name }
func (i fakeInfo) Size() int64  { return 1 }
func (i fakeInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any           { return nil }

func (p fakeFiles) Stat(path string) (fs.FileInfo, error) {
	if dir, ok := p.m.files[path]; ok {
		return fakeInfo{name: filepath.Base(path), dir: dir}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}
func (p fakeFiles) ReadDir(path string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: path, Err: fs.ErrNotExist}
}
func (p fakeFiles) ReadFile(path string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrNotExist}
}
func (p fakeFiles) Drive(letter byte) (platform.DriveInfo, error) {
	return platform.DriveInfo{Device: `\Device\HarddiskVolume3`, Global: `\Device\HarddiskVolume3`, Type: platform.DriveFixed}, nil
}

// Machines.
var (
	debian     = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "debian", VersionID: "13"}}
	fedora     = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "fedora", VersionID: "41"}}
	arch       = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "arch"}}
	macos      = platform.Machine{OS: "darwin", Arch: "arm64"}
	winMachine = platform.Machine{OS: "windows", Arch: "amd64"}
)

func asRoot(m platform.Machine) platform.Machine { m.Privilege.Root = true; return m }
func elevated(m platform.Machine) platform.Machine {
	m.Privilege.Elevated = true
	return m
}

// Managers as detection would report them.
var (
	aptInfo     = platform.ManagerInfo{Manager: pkgid.Apt, Path: manager.AptPath, Usable: true}
	dnfInfo     = platform.ManagerInfo{Manager: pkgid.Dnf, Path: manager.DnfPath, Usable: true}
	pacmanInfo  = platform.ManagerInfo{Manager: pkgid.Pacman, Path: manager.PacmanPath, Usable: true}
	brewLinux   = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/home/linuxbrew/.linuxbrew/bin/brew", Usable: true}
	brewMac     = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}
	caskMac     = platform.ManagerInfo{Manager: pkgid.BrewCask, Path: "/opt/homebrew/bin/brew", Usable: true}
	flatpakInfo = platform.ManagerInfo{Manager: pkgid.Flatpak, Path: "/usr/bin/flatpak", Usable: true, FlatpakScope: "user"}
	nixInfo     = platform.ManagerInfo{Manager: pkgid.Nix, Path: "/nix/var/nix/profiles/default/bin/nix", Usable: true}
	wingetInfo  = platform.ManagerInfo{Manager: pkgid.Winget, Path: `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, Usable: true}
	scoopInfo   = platform.ManagerInfo{Manager: pkgid.Scoop, Path: `C:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`, Usable: true, Buckets: []string{"main"}}
	chocoInfo   = platform.ManagerInfo{Manager: pkgid.Choco, Path: `C:\ProgramData\chocolatey\bin\choco.exe`, Usable: true}
)

var (
	unixEnv    = []string{"PATH=/home/ana/bin:/usr/bin:/bin", "HOME=/home/ana", "TERM=xterm-256color", "APT_CONFIG=/home/ana/evil.conf", "SECRET_TOKEN=abc"}
	windowsEnv = []string{`Path=C:\Windows\System32`, `USERPROFILE=C:\Users\ana`, `SystemRoot=C:\Windows`, `ProgramData=C:\ProgramData`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}
)

// world is one test's machine: the service, the fake programs and a Host.
type world struct {
	t            *testing.T
	m            *fakeMachine
	svc          *packages.Service
	host         *Host
	bins         map[string]bool // binaries found on PATH (presence step 3)
	workDirs     []string
	elevatedDirs []bool // per working folder: made admin-only (elevated Windows)
	removed      []string
	chocoErr     error
	home         string
}

func newWorld(t *testing.T, machine platform.Machine, managers []platform.ManagerInfo) *world {
	t.Helper()
	w := &world{t: t, m: newMachine(t), bins: map[string]bool{}, home: t.TempDir()}
	env := unixEnv
	if machine.OS == "windows" {
		env = windowsEnv
	}
	w.svc = &packages.Service{
		HomeDir: w.home,
		Environ: append([]string(nil), env...),
		Detect:  func(context.Context) platform.Machine { return machine },
		Probe:   fakeFiles{w.m},
		Stat: func(p string) (fs.FileInfo, error) {
			if w.bins[p] {
				return fakeInfo{name: p}, nil
			}
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		},
		DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
			out := make([]platform.ManagerInfo, len(managers))
			copy(out, managers)
			return out
		},
	}
	n := 0
	w.host = &Host{
		Runner:     w.m,
		Now:        func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
		Files:      fakeFiles{w.m},
		CheckChoco: func(platform.Probe) error { return w.chocoErr },
		Sudo:       func() Sudo { return Sudo{Path: w.m.sudoPath, RootDir: "/"} },
		WorkDir: func(elevated bool) (string, func(), error) {
			n++
			var dir string
			switch {
			case machine.OS == "windows" && elevated:
				dir = fmt.Sprintf(`C:\Windows\Temp\envmgr-admin-%d`, n)
			case machine.OS == "windows":
				dir = fmt.Sprintf(`C:\Users\ana\AppData\Local\Temp\envmgr-run-%d`, n)
			default:
				dir = fmt.Sprintf("/tmp/envmgr-run-%d", n)
			}
			w.workDirs = append(w.workDirs, dir)
			w.elevatedDirs = append(w.elevatedDirs, elevated)
			return dir, func() { w.removed = append(w.removed, dir) }, nil
		},
		testProven: true,
		WinDirs:    func() (winDirs, error) { return testDirs, nil },
	}
	return w
}

// testDirs are the system folders of the pretend Windows machines.
var testDirs = winDirs{SystemRoot: `C:\Windows`, ProgramFiles: `C:\Program Files`, ProgramFilesX86: `C:\Program Files (x86)`}

// file writes a private package file and returns the request for it.
func (w *world) file(content string, groups ...string) packages.Request {
	w.t.Helper()
	p := filepath.Join(w.t.TempDir(), "packages.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return packages.Request{File: p, Groups: groups, Policy: pkgfile.Private, Origin: pkgfile.Origin{Kind: pkgfile.OriginPath}}
}

func names(n ...string) packages.Request { return packages.Request{Names: n} }

func (w *world) prepare(req packages.Request, o Options) *Prepared {
	w.t.Helper()
	p, err := w.host.Prepare(context.Background(), w.svc, req, o)
	if err != nil {
		w.t.Fatalf("Prepare: %v", err)
	}
	w.t.Cleanup(func() { _ = p.Close() })
	return p
}

func (w *world) run(p *Prepared) Report {
	return p.Run(context.Background(), Terminal{})
}

func itemOf(t *testing.T, items []Item, name string) Item {
	t.Helper()
	for _, it := range items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", name, items)
	return Item{}
}

func argvs(p *Prepared) []string {
	var out []string
	for _, s := range p.Steps() {
		out = append(out, strings.Join(s.Argv, " "))
	}
	return out
}

// tempFile is an open file standing in for a terminal.
func tempFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func attached(m *fakeMachine) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, s := range m.attachs {
		out = append(out, strings.Join(append([]string{s.Path}, s.Args...), " "))
	}
	return out
}
