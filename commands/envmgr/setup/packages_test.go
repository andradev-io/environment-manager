package setup

import (
	gocontext "context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/setup/steps"
)

// fakePM plays brew for the Packages step: it never starts a process, and
// any other program fails the test.
type fakePM struct {
	t         *testing.T
	mu        sync.Mutex
	installed map[string]bool
	programs  []string
}

func newFakePM(t *testing.T) *fakePM { return &fakePM{t: t, installed: map[string]bool{}} }

func (p *fakePM) record(s proc.Spec) {
	p.programs = append(p.programs, strings.Join(append([]string{s.Path}, s.Args...), " "))
}

func (p *fakePM) Query(ctx gocontext.Context, s proc.Spec, _ time.Duration) (proc.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.record(s)
	// brew list --formula -1: every installed formula.
	if strings.HasSuffix(s.Path, "/brew") && len(s.Args) == 3 && s.Args[0] == "list" && s.Args[1] == "--formula" {
		out := ""
		for name, ok := range p.installed {
			if ok {
				out += name + "\n"
			}
		}
		return proc.Result{Stdout: []byte(out)}, nil
	}
	p.t.Errorf("unexpected query %v", p.programs[len(p.programs)-1])
	return proc.Result{}, errors.New("unexpected query")
}

func (p *fakePM) Attach(s proc.Spec) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.record(s)
	if strings.HasSuffix(s.Path, "/brew") && len(s.Args) == 3 && s.Args[0] == "install" {
		p.installed[s.Args[2]] = true
		return 0, nil
	}
	p.t.Errorf("unexpected program %v", p.programs[len(p.programs)-1])
	return 127, nil
}

func (p *fakePM) ran() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.programs...)
}

// packagesStep is the Packages step on the fixture's described machine: a
// package service over the run's ENVMGR_HOME with the fixture's managers
// (none by default), nothing on PATH, and an engine host whose programs are
// the fake ones.
func (f *fixture) packagesStep() *steps.Packages {
	n := 0
	return &steps.Packages{
		Service: func(e *isetup.Env) *packages.Service {
			return &packages.Service{
				HomeDir: e.Store.Dir,
				Environ: []string{"PATH=/opt/homebrew/bin:/usr/bin:/bin", "HOME=/Users/ana"},
				Detect:  func(gocontext.Context) platform.Machine { return e.Machine },
				Stat: func(p string) (fs.FileInfo, error) {
					return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
				},
				DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
					return append([]platform.ManagerInfo(nil), f.managers...)
				},
			}
		},
		Host: &install.Host{
			Runner: f.pm,
			Sudo:   func() install.Sudo { return install.Sudo{Why: "no sudo in this test"} },
			WorkDir: func(bool) (string, func(), error) {
				n++
				return fmt.Sprintf("/tmp/envmgr-run-%d", n), func() {}, nil
			},
		},
	}
}

func (f *fixture) onMac() {
	f.machine = platform.Machine{OS: "darwin", Arch: "arm64"}
	f.managers = []platform.ManagerInfo{{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}}
}

func (f *fixture) packageFile(name, content string) string {
	f.t.Helper()
	p := filepath.Join(f.root, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

const groupsFile = "version: 1\ngroups:\n  base: [jq]\n  dev: [ripgrep]\n"

// --step packages is a step of this version: with no package file it is not
// needed, and --plan exits 0.
func TestStepPackagesAvailable(t *testing.T) {
	f := newFixture(t)
	res := f.run(nil, "--step", "packages", "--plan")
	res.want(t, exitcode.OK)
	if !strings.Contains(res.stdout, "Packages") || !strings.Contains(res.stdout, "not needed") {
		t.Errorf("plan:\n%s", res.stdout)
	}
	if len(f.pm.ran()) != 0 {
		t.Errorf("programs ran: %v", f.pm.ran())
	}
}

// --yes --groups with --from installs those groups from that file; the
// summary goes to stderr, stdout stays empty.
func TestYesGroupsFromFileInstalls(t *testing.T) {
	f := newFixture(t)
	f.onMac()
	p := f.packageFile("mine.yaml", groupsFile)
	res := f.run(nil, "--yes", "--step", "packages", "--groups", "base", "--from", p)
	res.want(t, exitcode.OK)
	got := f.pm.ran()
	installs := 0
	for _, g := range got {
		if strings.Contains(g, " install ") {
			installs++
		}
	}
	if installs != 1 || !strings.Contains(strings.Join(got, "\n"), "/opt/homebrew/bin/brew install --formula jq") {
		t.Errorf("programs %v", got)
	}
	for _, g := range got {
		if strings.Contains(g, "ripgrep") {
			t.Errorf("a group that was not named ran: %v", got)
		}
	}
	if res.stdout != "" {
		t.Errorf("stdout %q", res.stdout)
	}
	if b, err := os.ReadFile(filepath.Join(f.em, install.GroupsFile)); err != nil || !strings.Contains(string(b), `"base"`) {
		t.Errorf("groups not remembered: %s %v", b, err)
	}
	// --yes without --groups: nothing runs, even with remembered groups.
	before := len(f.pm.ran())
	f.run(nil, "--yes", "--step", "packages", "--from", p).want(t, exitcode.NeedsPerson)
	f.run(nil, "--yes", "--step", "packages").want(t, exitcode.OK) // no default file: not needed
	if len(f.pm.ran()) != before {
		t.Errorf("programs ran without --groups: %v", f.pm.ran()[before:])
	}
}

// --from someone else's file (an origin line) with --yes: exit 2 before any
// step, nothing written, no program run. --plan still shows it.
func TestFromSomeoneElsesFileRefusedUnderYes(t *testing.T) {
	f := newFixture(t)
	f.onMac()
	p := f.packageFile("copied.yaml", "version: 1\norigin: {ref: \"hub:ana/work\"}\ngroups:\n  base: [jq]\n")
	res := f.run(nil, "--yes", "--groups", "base", "--from", p)
	res.want(t, exitcode.Refused)
	if !strings.Contains(res.err.Error(), "someone else's setup") || !strings.Contains(res.err.Error(), "hub:ana/work") {
		t.Errorf("message %q", res.err)
	}
	if _, err := os.Stat(f.em); err == nil {
		t.Error("ENVMGR_HOME was created by a refused run")
	}
	if len(f.pm.ran()) != 0 {
		t.Errorf("programs ran: %v", f.pm.ran())
	}
	res = f.run(nil, "--plan", "--yes", "--step", "packages", "--groups", "base", "--from", p)
	res.want(t, exitcode.OK)
	if !strings.Contains(res.stdout, "someone else's setup") {
		t.Errorf("plan:\n%s", res.stdout)
	}
	for _, g := range f.pm.ran() {
		if strings.Contains(g, " install ") {
			t.Errorf("--plan ran an installer: %s", g)
		}
	}
}

// The same file found at the default location (not --from): the run is not
// refused, the Packages step needs a person and installs nothing.
func TestSomeoneElsesDefaultFileNeedsAPerson(t *testing.T) {
	f := newFixture(t)
	f.onMac()
	if err := os.MkdirAll(f.em, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.em, pkgfile.FileName), []byte("version: 1\norigin: {ref: \"hub:ana/work\"}\ngroups:\n  base: [jq]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := f.run(nil, "--yes", "--step", "packages", "--groups", "base")
	res.want(t, exitcode.NeedsPerson)
	if len(f.pm.ran()) != 0 {
		t.Errorf("programs ran: %v", f.pm.ran())
	}
}

// An invalid package file: the step is blocked (exit 3 under --yes, 0 with
// --plan); the fix names the check command.
func TestInvalidPackageFileIsBlocked(t *testing.T) {
	f := newFixture(t)
	f.onMac()
	p := f.packageFile("broken.yaml", "version: 1\ngroups:\n  base: [jq\n")
	res := f.run(nil, "--yes", "--step", "packages", "--groups", "base", "--from", p)
	res.want(t, exitcode.NeedsPerson)
	if !strings.Contains(res.stderr, "envmgr packages check --file") {
		t.Errorf("no check command:\n%s", res.stderr)
	}
	f.run(nil, "--plan", "--step", "packages", "--groups", "base", "--from", p).want(t, exitcode.OK)
}

// The command's registry puts the Packages step after dotfiles and before
// secrets (whose After names it).
func TestRegistryOrderWithPackages(t *testing.T) {
	reg, err := isetup.NewRegistry(append(steps.New(steps.Options{}), &steps.Packages{})...)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range reg.Steps() {
		ids = append(ids, string(s.ID()))
	}
	if got := strings.Join(ids, ","); got != "check,dotfiles,packages,secrets,link,profiles,hook" {
		t.Errorf("order %s", got)
	}
}
