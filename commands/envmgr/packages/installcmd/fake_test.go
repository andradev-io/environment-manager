package installcmd

import (
	"bytes"
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/spf13/cobra"
)

// fakeRunner plays brew, winget and choco. It never starts a process: any
// other program fails the test. Installers write a marker to their stdout
// and stderr so the tests can see where installer output goes.
type fakeRunner struct {
	t  *testing.T
	mu sync.Mutex

	installed   map[string]bool // "brew:jq"
	installExit map[string]int
	files       map[string]bool // Windows folders that exist
	queries     []proc.Spec
	attaches    []proc.Spec
	// onQuery runs before a query is answered (outside the lock).
	onQuery func(s proc.Spec)
	// onAttach runs before an installer "runs" (outside the lock).
	onAttach func(s proc.Spec)
}

const (
	installerOut = "INSTALLER-STDOUT"
	installerErr = "INSTALLER-STDERR"
	chocoExe     = `C:\ProgramData\chocolatey\bin\choco.exe`
	chocoLib     = `C:\ProgramData\chocolatey\lib\`
)

func newRunner(t *testing.T) *fakeRunner {
	return &fakeRunner{t: t, installed: map[string]bool{}, installExit: map[string]int{}, files: map[string]bool{}}
}

func res(code int, out string) proc.Result { return proc.Result{ExitCode: code, Stdout: []byte(out)} }

func (f *fakeRunner) Query(ctx gocontext.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	if f.onQuery != nil {
		f.onQuery(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, s)
	if err := ctx.Err(); err != nil {
		return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrCanceled, err)
	}
	args := s.Args
	if len(args) == 0 {
		f.t.Errorf("query %s without arguments", s.Path)
		return proc.Result{}, errors.New("unexpected query")
	}
	switch {
	case strings.HasSuffix(s.Path, "/brew") && args[0] == "list":
		// brew list --formula -1: every installed formula.
		out := ""
		for k, ok := range f.installed {
			if id, isBrew := strings.CutPrefix(k, "brew:"); isBrew && ok {
				out += id + "\n"
			}
		}
		return res(0, out), nil
	case strings.HasSuffix(s.Path, `\winget.exe`) && args[0] == "list":
		id := args[2]
		if f.installed["winget:"+id] {
			return res(0, "Name Id Version\nX "+id+" 1.0\n"), nil
		}
		return res(int(int32(-1978335212)), ""), nil
	case s.Path == chocoExe && args[0] == "--version":
		return res(0, "2.2.2\n"), nil
	case s.Path == chocoExe && args[0] == "list":
		id := args[1]
		if f.installed["choco:"+id] {
			return res(0, id+"|1.0\n"), nil
		}
		return res(0, ""), nil
	}
	f.t.Errorf("unexpected query %s %q", s.Path, s.Args)
	return proc.Result{}, errors.New("unexpected query")
}

func (f *fakeRunner) Attach(s proc.Spec) (int, error) {
	if f.onAttach != nil {
		f.onAttach(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attaches = append(f.attaches, s)
	if s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, installerOut+"\n")
	}
	if s.Stderr != nil {
		_, _ = io.WriteString(s.Stderr, installerErr+"\n")
	}
	m, id := installTarget(s)
	if m == "" {
		f.t.Errorf("unexpected program %s %q", s.Path, s.Args)
		return 127, nil
	}
	code := f.installExit[m+":"+id]
	if code == 0 {
		f.installed[m+":"+id] = true
		if m == "choco" {
			f.files[chocoLib+id] = true
		}
	}
	return code, nil
}

func installTarget(s proc.Spec) (string, string) {
	a := s.Args
	switch {
	case strings.HasSuffix(s.Path, "/brew") && len(a) == 3 && a[0] == "install":
		return "brew", a[2]
	case strings.HasSuffix(s.Path, `\winget.exe`) && len(a) > 2 && a[0] == "install":
		return "winget", a[2]
	case s.Path == chocoExe && len(a) > 1 && a[0] == "install":
		return "choco", a[1]
	}
	return "", ""
}

func (f *fakeRunner) counts() (queries, attaches int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries), len(f.attaches)
}

func (f *fakeRunner) attached() []proc.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proc.Spec(nil), f.attaches...)
}

// fakeProbe is the file access of the Windows queries.
type fakeProbe struct{ r *fakeRunner }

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

func (p fakeProbe) Stat(path string) (fs.FileInfo, error) {
	p.r.mu.Lock()
	defer p.r.mu.Unlock()
	if dir, ok := p.r.files[path]; ok {
		return fakeInfo{name: filepath.Base(path), dir: dir}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}
func (p fakeProbe) ReadDir(path string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: path, Err: fs.ErrNotExist}
}
func (p fakeProbe) ReadFile(path string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrNotExist}
}
func (p fakeProbe) Drive(byte) (platform.DriveInfo, error) {
	return platform.DriveInfo{Device: `\Device\HarddiskVolume3`, Global: `\Device\HarddiskVolume3`, Type: platform.DriveFixed}, nil
}

// Machines and their managers.
var (
	macos      = platform.Machine{OS: "darwin", Arch: "arm64"}
	ubuntu     = platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}
	winElev    = platform.Machine{OS: "windows", Arch: "amd64", Privilege: platform.Privilege{Elevated: true}}
	brewMac    = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}
	aptInfo    = platform.ManagerInfo{Manager: pkgid.Apt, Path: "/usr/bin/apt-get", Usable: true}
	wingetInfo = platform.ManagerInfo{Manager: pkgid.Winget, Path: `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, Usable: true}
	chocoInfo  = platform.ManagerInfo{Manager: pkgid.Choco, Path: chocoExe, Usable: true}
	unixEnv    = []string{"PATH=/opt/homebrew/bin:/usr/bin:/bin", "HOME=/Users/ana", "TERM=xterm-256color"}
	windowsEnv = []string{`Path=C:\Windows\System32`, `USERPROFILE=C:\Users\ana`, `SystemRoot=C:\Windows`, `ProgramData=C:\ProgramData`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}
)

type answer struct {
	yes bool
	err error
}

// world is one test's machine, terminal and person.
type world struct {
	t        *testing.T
	home     string
	machine  platform.Machine
	managers []platform.ManagerInfo
	env      []string
	r        *fakeRunner
	stdin    *os.File

	terminal   bool
	answers    []answer
	asked      []string
	discards   int
	discardErr error
	// confirmHook replaces the answer queue for one question.
	confirmHook func(ctx gocontext.Context) (bool, error)

	serviceCalls int
	exits        []int
	sigs         chan os.Signal
	handled      chan int
}

func newWorld(t *testing.T) *world {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return &world{t: t, home: t.TempDir(), machine: macos, managers: []platform.ManagerInfo{brewMac},
		env: append([]string(nil), unixEnv...), r: newRunner(t), stdin: f, terminal: true}
}

func (w *world) windowsElevated() *world {
	w.machine = winElev
	w.managers = []platform.ManagerInfo{wingetInfo, chocoInfo}
	w.env = append([]string(nil), windowsEnv...)
	return w
}

// sibling is another terminal on the same machine (same home, same
// managers).
func (w *world) sibling() *world {
	s := *w
	s.answers, s.asked, s.discards, s.exits, s.confirmHook = nil, nil, 0, nil, nil
	return &s
}

func (w *world) service() *ipkg.Service {
	machine, managers := w.machine, w.managers
	return &ipkg.Service{
		HomeDir: w.home,
		Environ: append([]string(nil), w.env...),
		Detect:  func(gocontext.Context) platform.Machine { return machine },
		Probe:   fakeProbe{w.r},
		Stat: func(p string) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		},
		DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
			return append([]platform.ManagerInfo(nil), managers...)
		},
	}
}

func (w *world) host() *install.Host {
	n := 0
	win := w.machine.OS == "windows"
	return &install.Host{
		Runner:     w.r,
		Now:        func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
		Files:      fakeProbe{w.r},
		CheckChoco: func(platform.Probe) error { return nil },
		// The Windows machine is described, not read: on any OS.
		WinDirs: func() (install.WinDirs, error) {
			return install.WinDirs{SystemRoot: `C:\Windows`, ProgramFiles: `C:\Program Files`, ProgramFilesX86: `C:\Program Files (x86)`}, nil
		},
		WorkDir: func(bool) (string, func(), error) {
			n++
			if win {
				return fmt.Sprintf(`C:\Users\ana\AppData\Local\Temp\envmgr-run-%d`, n), func() {}, nil
			}
			return fmt.Sprintf("/tmp/envmgr-run-%d", n), func() {}, nil
		},
	}
}

func (w *world) deps() deps {
	return deps{
		service: func() (*ipkg.Service, error) { w.serviceCalls++; return w.service(), nil },
		host:    w.host,
		terminal: func() bool {
			return w.terminal
		},
		stdin: func() *os.File { return w.stdin },
		discard: func(io.Writer) error {
			w.discards++
			return w.discardErr
		},
		confirm: func(ctx gocontext.Context, out io.Writer, q string) (bool, error) {
			if w.discards != len(w.asked)+1 {
				w.t.Errorf("question %q asked without discarding typed-ahead input first (%d discards, %d questions before)", q, w.discards, len(w.asked))
			}
			w.asked = append(w.asked, q)
			_, _ = io.WriteString(out, "  "+q+" [y/N] ")
			if h := w.confirmHook; h != nil {
				w.confirmHook = nil
				return h(ctx)
			}
			if len(w.answers) == 0 {
				return false, nil // Enter: the default, no
			}
			a := w.answers[0]
			w.answers = w.answers[1:]
			return a.yes, a.err
		},
		signals: w.sigs,
		exit:    func(code int) { w.exits = append(w.exits, code) },
		handled: w.handled,
	}
}

// signal sends one signal to the running command and waits until it was
// handled.
func (w *world) signal() {
	w.t.Helper()
	w.sigs <- os.Interrupt
	select {
	case <-w.handled:
	case <-time.After(5 * time.Second):
		w.t.Fatal("the signal was not handled")
	}
}

type result struct {
	code           int
	stdout, stderr string
	err            error
}

func (r result) msg() string {
	if r.err == nil {
		return ""
	}
	return r.err.Error()
}

func (w *world) run(args ...string) result {
	w.t.Helper()
	w.sigs = make(chan os.Signal, 4)
	w.handled = make(chan int, 8)
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true, SilenceUsage: true}
	parent := &cobra.Command{Use: "packages", SilenceErrors: true, SilenceUsage: true}
	parent.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exitcode.New(exitcode.Refused, err) })
	root.AddCommand(parent)
	attach(parent, w.deps())
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"packages", "install"}, args...))
	err := root.Execute()
	return result{code: exitcode.Code(err), stdout: out.String(), stderr: errb.String(), err: err}
}

func (w *world) yes(n int) {
	for i := 0; i < n; i++ {
		w.answers = append(w.answers, answer{yes: true})
	}
}

func writeFile(t *testing.T, p, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const homeFile = `version: 1
groups:
  base: [jq, ripgrep]
  work: [fd]
`

func (w *world) withFile(content string) string {
	return writeFile(w.t, filepath.Join(w.home, ".envmgr.packages.yaml"), content)
}
