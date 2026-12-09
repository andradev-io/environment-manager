package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Host is everything the engine asks of the real machine besides planning
// (which the packages.Service describes): which programs it starts, the
// clock, file access for queries, how sudo is found and where working
// folders are made. The zero value is the real machine.
//
// It is a test seam for this package and for the commands that call it: only
// Go code can set it (no flag, file or environment variable reaches it). In a
// test binary (testing.Testing) a nil Runner refuses every program and a nil
// Sudo reports that there is no sudo, so no test can start a real package
// manager or sudo by forgetting a fake.
type Host struct {
	// Runner starts every program; nil is proc.OS() (outside tests).
	Runner proc.Runner
	// Now is the clock of approval records; nil is time.Now.
	Now func() time.Time
	// Files is the file access of the scoop and choco queries and of
	// CheckChoco; nil is Service.FileProbe(). On Windows the engine passes it
	// to the queries only behind its own guard (plain drive paths on a local
	// drive).
	Files platform.Probe
	// CheckChoco judges choco's folder before every choco query and command;
	// nil is platform.CheckChoco.
	CheckChoco func(platform.Probe) error
	// Sudo finds sudo (Unix, when envmgr is not root); nil is the fixed
	// /usr/bin/sudo or /bin/sudo, root-owned and not writable by others.
	Sudo func() Sudo
	// WorkDir makes the new, empty working folder of one program and returns
	// how to remove it. elevated is true for a program that runs as
	// administrator on Windows. nil is a new 0700 temporary folder (on
	// Windows, for an elevated program, one only SYSTEM and Administrators
	// may change).
	WorkDir func(elevated bool) (dir string, remove func(), err error)

	// WinDirs gives the Windows system folders choco's environment is built
	// from (tests that describe a Windows machine from any OS); nil reads them
	// from the system (GetSystemWindowsDirectory and HKLM; elsewhere there are
	// none, so choco and its queries are refused). What it returns is checked
	// like the system's values, but that check only requires plain drive
	// paths: any such folder is accepted and ends up in choco's PATH,
	// PSModulePath and ComSpec. It is safe only because only Go code can set
	// it (no flag, file or environment variable reaches it).
	WinDirs func() (WinDirs, error)

	// testProven treats every preflight as proven; testUnproven treats every
	// required preflight as not proven (and wins over testProven). Unexported
	// and honoured only in a test binary (testing.Testing): only this
	// package's own tests can set them, to exercise the proven and unproven
	// paths with fakes; release code never does.
	testProven, testUnproven bool
}

// Sudo is how sudo is run. Path "" means there is no usable sudo; Why says
// why. RootDir is the working directory of everything run through sudo: a
// folder only root may change ("/"), because a folder the person owns could
// be filled by any of their programs while root runs there.
type Sudo struct {
	Path    string
	RootDir string
	Why     string
}

// Prepare is Host{}.Prepare: the real machine.
func Prepare(ctx context.Context, s *packages.Service, req packages.Request, o Options) (*Prepared, error) {
	return (&Host{}).Prepare(ctx, s, req, o)
}

// host is a Host with every default filled in.
type host struct {
	runner     proc.Runner
	now        func() time.Time
	files      platform.Probe
	checkChoco func(platform.Probe) error
	sudo       func() Sudo
	workDir    func(elevated bool) (string, func(), error)
	winDirs    func() (winDirs, error)

	testProven, testUnproven bool
}

// driver is manager.For (wrapped only in this package's tests).
func (h host) driver(m pkgid.Manager, cfg manager.Config) (manager.Driver, error) {
	d, err := manager.For(m, cfg)
	if err != nil || !testing.Testing() {
		return d, err
	}
	switch {
	case h.testUnproven:
		return unprovenDriver{d}, nil
	case h.testProven:
		return provenDriver{d}, nil
	}
	return d, nil
}

// provenDriver reports its preflight as proven (tests only).
type provenDriver struct{ manager.Driver }

func (provenDriver) PreflightProven() bool { return true }

// unprovenDriver reports a required preflight as not proven (tests only).
type unprovenDriver struct{ manager.Driver }

func (d unprovenDriver) PreflightProven() bool { return !d.PreflightRequired() }

func (h *Host) resolve(s *packages.Service) host {
	out := host{runner: h.Runner, now: h.Now, files: h.Files, checkChoco: h.CheckChoco, sudo: h.Sudo, workDir: h.WorkDir,
		winDirs: h.WinDirs, testProven: h.testProven, testUnproven: h.testUnproven}
	if out.winDirs == nil {
		out.winDirs = systemWinDirs
	}
	inTest := testing.Testing()
	if out.runner == nil {
		if inTest {
			out.runner = refuseRunner{}
		} else {
			out.runner = proc.OS()
		}
	}
	if out.now == nil {
		out.now = time.Now
	}
	if out.files == nil {
		out.files = s.FileProbe()
	}
	if out.checkChoco == nil {
		out.checkChoco = platform.CheckChoco
	}
	if out.sudo == nil {
		if inTest {
			out.sudo = func() Sudo { return Sudo{Why: "a test gave no sudo"} }
		} else {
			out.sudo = lookupSudo
		}
	}
	if out.workDir == nil {
		out.workDir = newWorkDir
	}
	return out
}

// errNoRunner is what a test binary gets when it gave the engine no Runner.
var errNoRunner = errors.New("no Runner was given in a test binary: the engine never starts a real program in tests")

// refuseRunner is the Runner of a test binary that gave none.
type refuseRunner struct{}

func (refuseRunner) Query(context.Context, proc.Spec, time.Duration) (proc.Result, error) {
	return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrInvalidSpec, errNoRunner)
}

func (refuseRunner) Attach(proc.Spec) (int, error) {
	return -1, fmt.Errorf("%w: %w", proc.ErrInvalidSpec, errNoRunner)
}

// errQueryOnly is what Attach answers in a plan-only Prepare (Options.PlanOnly).
var errQueryOnly = errors.New("this plan only asks the package managers read-only questions: it starts no installer")

// queryOnlyRunner is the Runner of a plan-only Prepare (Options.PlanOnly):
// the queries go to the runner the engine resolved (the real one outside
// tests, refuseRunner in a test binary that gave none, else the one given),
// and Attach is refused without starting anything. So no plan-only path
// (`envmgr packages install --plan` or `--print`, the agent's plan of a
// package request) can start an installer, whatever code after Prepare
// asks of it.
type queryOnlyRunner struct{ queries proc.Runner }

func (r queryOnlyRunner) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	return r.queries.Query(ctx, s, limit)
}

func (queryOnlyRunner) Attach(proc.Spec) (int, error) {
	return -1, fmt.Errorf("%w: %w", proc.ErrInvalidSpec, errQueryOnly)
}

// newWorkDir is the default Host.WorkDir.
func newWorkDir(elevated bool) (string, func(), error) {
	dir, err := makeWorkDir(elevated)
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}
