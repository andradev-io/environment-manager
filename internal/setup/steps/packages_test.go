package steps

import (
	"context"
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
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// fakePM plays brew (macOS) and winget (Windows) for the Packages step's
// engine. It never starts a process: an unknown program fails the test, and
// with panics set any program at all panics (Detect must start none).
type fakePM struct {
	t      *testing.T
	mu     sync.Mutex
	panics bool

	installed map[string]bool // "manager:id"
	exit      map[string]int  // "manager:id": exit code of its install
	// binsAfter: "manager:id" -> binary path that appears on PATH once it is
	// installed.
	binsAfter map[string]string
	bins      map[string]bool // binaries on PATH (presence)

	queries, attaches []string
	specs             []proc.Spec
	onAttach          func(proc.Spec)
	// query and attach play other programs first (the probe build's apt and
	// sudo); false: not theirs.
	query  func(s proc.Spec) (proc.Result, bool)
	attach func(s proc.Spec) (int, bool)
}

func newFakePM(t *testing.T) *fakePM {
	return &fakePM{t: t, installed: map[string]bool{}, exit: map[string]int{}, binsAfter: map[string]string{}, bins: map[string]bool{}}
}

func specLine(s proc.Spec) string { return strings.Join(append([]string{s.Path}, s.Args...), " ") }

// wingetNotFound is 0x8A150014 as Go reports it on a 32-bit int.
const wingetNotFound = -1978335212

func (p *fakePM) Query(ctx context.Context, s proc.Spec, limit time.Duration) (proc.Result, error) {
	if p.panics {
		panic("a program was started where none may be: " + specLine(s))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queries = append(p.queries, specLine(s))
	if err := ctx.Err(); err != nil {
		return proc.Result{}, fmt.Errorf("%w: %w", proc.ErrCanceled, err)
	}
	if limit <= 0 {
		p.t.Errorf("query without a time limit: %s", specLine(s))
	}
	if p.query != nil {
		if r, ok := p.query(s); ok {
			return r, nil
		}
	}
	a := s.Args
	switch {
	// brew list --formula -1: every installed formula.
	case strings.HasSuffix(s.Path, "/brew") && len(a) == 3 && a[0] == "list" && a[1] == "--formula":
		out := ""
		for k, ok := range p.installed {
			if id, isBrew := strings.CutPrefix(k, "brew:"); isBrew && ok {
				out += id + "\n"
			}
		}
		return proc.Result{Stdout: []byte(out)}, nil
	case strings.HasSuffix(s.Path, `\winget.exe`) && len(a) > 2 && a[0] == "list":
		if p.installed["winget:"+a[2]] {
			return proc.Result{Stdout: []byte("Name Id Version\nX " + a[2] + " 1.0\n")}, nil
		}
		return proc.Result{ExitCode: wingetNotFound}, nil
	}
	p.t.Errorf("unexpected query %s", specLine(s))
	return proc.Result{}, errors.New("unexpected query")
}

func (p *fakePM) Attach(s proc.Spec) (int, error) {
	if p.panics {
		panic("a program was started where none may be: " + specLine(s))
	}
	if p.onAttach != nil {
		p.onAttach(s)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attaches = append(p.attaches, specLine(s))
	p.specs = append(p.specs, s)
	if p.attach != nil {
		if code, ok := p.attach(s); ok {
			return code, nil
		}
	}
	a := s.Args
	key := ""
	switch {
	case strings.HasSuffix(s.Path, "/brew") && len(a) == 3 && a[0] == "install":
		key = "brew:" + a[2]
	case strings.HasSuffix(s.Path, `\winget.exe`) && len(a) > 2 && a[0] == "install":
		key = "winget:" + a[2]
	default:
		p.t.Errorf("unexpected program %s", specLine(s))
		return 127, nil
	}
	code := p.exit[key]
	if code == 0 {
		p.installed[key] = true
		if b := p.binsAfter[key]; b != "" {
			p.bins[b] = true
		}
	}
	return code, nil
}

func (p *fakePM) counts() (queries, attaches int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queries), len(p.attaches)
}

func (p *fakePM) hasBin(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bins[path]
}

type fakeFileInfo struct{ name string }

func (i fakeFileInfo) Name() string       { return filepath.Base(i.name) }
func (i fakeFileInfo) Size() int64        { return 1 }
func (i fakeFileInfo) Mode() fs.FileMode  { return 0o755 }
func (i fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (i fakeFileInfo) IsDir() bool        { return false }
func (i fakeFileInfo) Sys() any           { return nil }

// noFiles is the engine's file access: nothing exists (scoop and choco are
// not used here).
type noFiles struct{}

func (noFiles) Stat(p string) (fs.FileInfo, error) {
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}
func (noFiles) ReadDir(p string) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: p, Err: fs.ErrNotExist}
}
func (noFiles) ReadFile(p string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: p, Err: fs.ErrNotExist}
}

var (
	macMachine  = platform.Machine{OS: "darwin", Arch: "arm64"}
	brewManager = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}
	winElevated = platform.Machine{OS: "windows", Arch: "amd64", Privilege: platform.Privilege{Elevated: true}}
	wingetMgr   = platform.ManagerInfo{Manager: pkgid.Winget, Path: `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, Usable: true}
)

const (
	jqBrew = "/opt/homebrew/bin/brew install --formula jq"
	rgBrew = "/opt/homebrew/bin/brew install --formula ripgrep"
	jqBin  = "/opt/homebrew/bin/jq"
	rgBin  = "/opt/homebrew/bin/rg"
)

// pkgWorld is one test's machine for the Packages step: the fixture's temp
// home and ENVMGR_HOME, a described machine and its managers, the fake
// managers and a step wired to them.
type pkgWorld struct {
	f    *fixture
	pm   *fakePM
	step *Packages
}

func newPkgWorld(t *testing.T, machine platform.Machine, managers ...platform.ManagerInfo) *pkgWorld {
	t.Helper()
	f := newFixture(t)
	f.env.Machine = machine
	w := &pkgWorld{f: f, pm: newFakePM(t)}
	environ := []string{"PATH=/opt/homebrew/bin:/usr/bin:/bin", "HOME=/Users/ana", "TERM=xterm"}
	if machine.OS == "windows" {
		environ = []string{`Path=C:\Windows\System32`, `USERPROFILE=C:\Users\ana`, `SystemRoot=C:\Windows`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}
	}
	var mu sync.Mutex
	n := 0
	w.step = &Packages{
		Service: func(e *setup.Env) *packages.Service {
			return &packages.Service{
				HomeDir: e.Store.Dir,
				Environ: append([]string(nil), environ...),
				Detect:  func(context.Context) platform.Machine { return e.Machine },
				Stat: func(p string) (fs.FileInfo, error) {
					if w.pm.hasBin(p) {
						return fakeFileInfo{p}, nil
					}
					return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
				},
				DetectManagers: func(platform.Machine, []string) []platform.ManagerInfo {
					return append([]platform.ManagerInfo(nil), managers...)
				},
			}
		},
		Host: &install.Host{
			Runner:     w.pm,
			Now:        func() time.Time { return fixedNow },
			Files:      noFiles{},
			CheckChoco: func(platform.Probe) error { return nil },
			Sudo:       func() install.Sudo { return install.Sudo{Path: "/usr/bin/sudo", RootDir: "/"} },
			WorkDir: func(bool) (string, func(), error) {
				mu.Lock()
				n++
				k := n
				mu.Unlock()
				if machine.OS == "windows" {
					return fmt.Sprintf(`C:\Users\ana\AppData\Local\Temp\envmgr-run-%d`, k), func() {}, nil
				}
				return fmt.Sprintf("/tmp/envmgr-run-%d", k), func() {}, nil
			},
		},
	}
	return w
}

const twoGroups = "version: 1\ngroups:\n  base: [jq]\n  dev: [ripgrep]\n"

// homeFile writes the package file in ENVMGR_HOME.
func (w *pkgWorld) homeFile(content string) string {
	w.f.t.Helper()
	return writeFileAt(w.f.t, filepath.Join(w.f.em, pkgfile.FileName), content)
}

func writeFileAt(t *testing.T, p, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func (w *pkgWorld) remember(groups ...string) {
	w.f.t.Helper()
	writeFileAt(w.f.t, filepath.Join(w.f.em, install.GroupsFile), `{"version":1,"groups":["`+strings.Join(groups, `","`)+`"]}`+"\n")
}

func (w *pkgWorld) env(mode runMode, groups ...string) *setup.Env {
	env := w.f.newEnv(nil)
	env.Unattended = mode == yesRun || mode == planYesRun
	env.PlanOnly = mode == planRun || mode == planYesRun
	if len(groups) > 0 {
		env.Inputs.Packages = &packages.Request{Groups: groups}
	}
	return env
}

func (w *pkgWorld) detect(env *setup.Env) setup.Status {
	w.f.t.Helper()
	st, err := w.step.Detect(context.Background(), env)
	if err != nil {
		w.f.t.Fatalf("Detect: %v", err)
	}
	return st
}

type pkgRun struct {
	runResult
	exits []int
}

// run goes through the real setup.Run with the Packages step only.
func (w *pkgWorld) run(env *setup.Env, input string, sigs chan os.Signal) pkgRun {
	w.f.t.Helper()
	if sigs == nil {
		sigs = make(chan os.Signal)
	}
	var stdout, stderr safeBuffer
	var mu sync.Mutex
	var exits []int
	opts := setup.Options{Steps: []setup.Step{w.step}, Env: env, Out: &stdout, Err: &stderr, Signals: sigs,
		Exit: func(c int) { mu.Lock(); exits = append(exits, c); mu.Unlock() }}
	if !env.Unattended && !env.PlanOnly {
		r, wp, err := os.Pipe()
		if err != nil {
			w.f.t.Fatal(err)
		}
		defer r.Close()
		if _, err := wp.WriteString(input); err != nil {
			w.f.t.Fatal(err)
		}
		wp.Close()
		opts.In, opts.Terminal = r, true
	}
	rep, err := setup.Run(context.Background(), opts)
	code := exitcode.Code(err)
	if code == exitcode.Refused {
		w.f.t.Fatalf("refused: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	return pkgRun{runResult: runResult{rep: rep, code: code, stdout: stdout.String(), stderr: stderr.String()}, exits: append([]int(nil), exits...)}
}

func (r pkgRun) want(t *testing.T, outcome setup.Outcome, code int) {
	t.Helper()
	r.outcome(t, setup.IDPackages, outcome)
	if r.code != code {
		t.Errorf("exit %d, want %d\nstderr:\n%s\nstdout:\n%s", r.code, code, r.stderr, r.stdout)
	}
}

// --- Detect ---------------------------------------------------------------

// Detect starts no program (a runner that panics), opens no connection and
// writes nothing, in every state of the table of plan section 4.
func TestPackagesDetectStartsNothing(t *testing.T) {
	cases := []struct {
		name  string
		file  string
		bins  []string
		want  setup.State
		check func(t *testing.T, st setup.Status)
	}{
		{name: "no file", want: setup.StateNotApplicable, check: func(t *testing.T, st setup.Status) {
			if !strings.Contains(findingText(st), pkgfile.FileName) || !strings.Contains(findingText(st), "base: [git, ripgrep, fzf]") {
				t.Errorf("no example: %s", findingText(st))
			}
		}},
		{name: "invalid file", file: "version: 1\ngroups:\n  base: [jq]\n  bogus key here\n", want: setup.StateBlocked, check: func(t *testing.T, st setup.Status) {
			txt := findingText(st)
			if !strings.Contains(txt, "line") || !strings.Contains(txt, "envmgr packages check --file") {
				t.Errorf("fix does not name the line and the check command: %s", txt)
			}
		}},
		{name: "unknown version", file: "version: 9\ngroups:\n  base: [jq]\n", want: setup.StateBlocked},
		{name: "empty groups", file: "version: 1\ngroups: {}\n", want: setup.StateBlocked},
		{name: "none found", file: twoGroups, want: setup.StateTodo},
		{name: "some found", file: twoGroups, bins: []string{jqBin}, want: setup.StatePartial},
		{name: "all found", file: twoGroups, bins: []string{jqBin, rgBin}, want: setup.StateDone},
		{name: "not for this machine", file: "version: 1\ngroups:\n  base:\n    - jq: {os: [linux]}\n", want: setup.StateDone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newPkgWorld(t, macMachine, brewManager)
			if c.file != "" {
				w.homeFile(c.file)
			}
			for _, b := range c.bins {
				w.pm.bins[b] = true
			}
			w.pm.panics = true
			before := snapshot(t, w.f.home, w.f.em)
			for _, mode := range []runMode{attendedRun, yesRun, planRun} {
				st := w.detect(w.env(mode))
				wantState(t, st, c.want)
				if c.check != nil {
					c.check(t, st)
				}
			}
			if after := snapshot(t, w.f.home, w.f.em); after != before {
				t.Errorf("Detect wrote:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// Detect reports on --groups, else the remembered groups the file still has,
// else every group; an unknown --groups name fails the step.
func TestPackagesDetectSelection(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	w.pm.bins[jqBin] = true
	w.pm.panics = true
	wantState(t, w.detect(w.env(yesRun)), setup.StatePartial)
	wantState(t, w.detect(w.env(yesRun, "base")), setup.StateDone)
	wantState(t, w.detect(w.env(yesRun, "dev")), setup.StateTodo)
	w.remember("base", "gone")
	st := w.detect(w.env(attendedRun))
	wantState(t, st, setup.StateDone)
	if !strings.Contains(findingText(st), `"gone" is no longer in the package file`) {
		t.Errorf("the vanished remembered group is not named: %s", findingText(st))
	}
	if _, err := w.step.Detect(context.Background(), w.env(yesRun, "nope")); err == nil || !strings.Contains(err.Error(), "base, dev") {
		t.Errorf("unknown --groups: %v", err)
	}
}

// --- Prepare and Run --------------------------------------------------------

// Attended: the groups question offers the remembered groups first; the
// preview is one action per engine step with the exact argv; packages.run is
// not answerable by --yes for groups chosen at the question; a yes runs the
// install holding IO.Hold, saves the groups and reports what changed.
func TestPackagesAttendedGroupsQuestionAndRun(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	w.remember("dev")
	w.pm.binsAfter["brew:ripgrep"] = rgBin
	env := w.env(attendedRun)
	st := w.detect(env)
	wantState(t, st, setup.StateTodo)
	ask := &scripted{t: w.f.t, many: map[string][]string{qPackagesGroups: {"r"}}}
	op, err := w.step.Prepare(context.Background(), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	if q, _ := w.pm.counts(); q == 0 {
		t.Error("Prepare ran no query")
	}
	acts := op.Preview()
	if len(acts) != 1 || strings.Join(acts[0].Runs, " ") != rgBrew {
		t.Fatalf("preview %+v", acts)
	}
	a := acts[0]
	if a.Elevated || a.NeedsElevation || !a.Network || strings.Join(a.Command, " ") != "envmgr packages install ripgrep" {
		t.Errorf("action %+v", a)
	}
	if q := op.Confirmation(); q.ID != qPackagesRun || q.Unattended {
		t.Errorf("confirmation %+v", q)
	}
	holds := 0
	var heldDuring bool
	w.pm.onAttach = func(proc.Spec) { heldDuring = holds > 0 }
	var out safeBuffer
	res := op.Run(context.Background(), setup.IO{Out: &out, Err: &out, In: os.Stdin, Hold: func(string) func() {
		holds++
		return func() { holds-- }
	}})
	if res.Outcome != setup.Done || len(res.Changed) != 1 || !strings.Contains(res.Changed[0], "ripgrep") {
		t.Fatalf("result %+v\n%s", res, out.String())
	}
	if !heldDuring || holds != 0 {
		t.Errorf("installer not held (%v) or a hold left (%d)", heldDuring, holds)
	}
	if got := readFile(t, filepath.Join(w.f.em, install.GroupsFile)); !strings.Contains(got, `"dev"`) {
		t.Errorf("groups not saved: %s", got)
	}
	// The menu: r first (the remembered groups), then the groups, then skip.
	_ = op.(setup.Closer).Close()
	// dev is done now, so only --step packages asks again.
	env.Explicit = map[setup.ID]bool{setup.IDPackages: true}
	if op, err := w.step.Prepare(context.Background(), w.env(attendedRun), w.detect(w.env(attendedRun)), failAsker{t}); op != nil || err != nil {
		t.Fatalf("Prepare after done: %v %v", op, err)
	}
	ask2 := &scripted{t: w.f.t, many: map[string][]string{qPackagesGroups: {"1"}}}
	op2, err := w.step.Prepare(context.Background(), env, w.detect(env), ask2)
	if err != nil || op2 == nil {
		t.Fatalf("second Prepare (the lock must be free): %v %v", op2, err)
	}
	if strings.Join(op2.Preview()[0].Runs, " ") != jqBrew {
		t.Errorf("key 1 is not the first group: %+v", op2.Preview())
	}
	_ = op2.(setup.Closer).Close()
}

// The groups menu through the real terminal asker: remembered groups as
// "r", one key per group, "s" skips.
func TestPackagesGroupsMenuThroughTheRunner(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	w.remember("base")
	r := w.run(w.env(attendedRun), "s\n", nil)
	r.want(t, setup.Skipped, 0)
	if !strings.Contains(r.stderr, "the remembered groups: base") || !strings.Contains(r.stderr, "dev (1 package)") {
		t.Errorf("menu:\n%s", r.stderr)
	}
	if _, a := w.pm.counts(); a != 0 {
		t.Error("an installer ran after skip")
	}
	// "2" then "y": dev is installed; Enter at the confirmation would be no.
	r = w.run(w.env(attendedRun), "2\n\n", nil)
	r.want(t, setup.Skipped, 0)
	if _, a := w.pm.counts(); a != 0 {
		t.Error("Enter at the confirmation ran an installer")
	}
	r = w.run(w.env(attendedRun), "2\ny\n", nil)
	r.want(t, setup.Done, 0)
	if got := strings.Join(w.pm.attaches, "\n"); got != rgBrew {
		t.Errorf("ran %q", got)
	}
	if !strings.Contains(r.stderr, "Runs:     /opt/homebrew/bin/brew install --formula ripgrep") {
		t.Errorf("preview does not show what runs:\n%s", r.stderr)
	}
}

// --yes: without --groups the step is skipped even with remembered groups;
// with --groups packages.run is answered and the groups install.
func TestPackagesUnattended(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	w.remember("base")
	r := w.run(w.env(yesRun), "", nil)
	r.want(t, setup.Skipped, 0)
	if q, a := w.pm.counts(); q+a != 0 {
		t.Errorf("--yes without --groups ran %d programs", q+a)
	}
	r = w.run(w.env(yesRun, "base", "dev"), "", nil)
	r.want(t, setup.Done, 0)
	if got := strings.Join(w.pm.attaches, "\n"); got != jqBrew+"\n"+rgBrew {
		t.Errorf("ran %q", got)
	}
	for _, s := range w.pm.specs {
		if s.Stdin != nil {
			t.Errorf("%s got stdin under --yes", specLine(s))
		}
	}
	// A second run: already done (the binaries are not on PATH, but brew
	// says both are installed), nothing runs.
	before := len(w.pm.attaches)
	r = w.run(w.env(yesRun, "base", "dev"), "", nil)
	r.want(t, setup.AlreadyDone, 0)
	if len(w.pm.attaches) != before {
		t.Error("the second run ran an installer")
	}
}

// --from without --groups under --yes needs a person; with --groups it uses
// the file (Private, origin path) and the retry names it.
func TestPackagesFromFile(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	p := writeFileAt(t, filepath.Join(w.f.root, "mine.yaml"), twoGroups)
	from := func(mode runMode, groups ...string) *setup.Env {
		env := w.env(mode)
		env.Inputs.Packages = &packages.Request{File: p, Groups: groups, Policy: pkgfile.Private, Origin: pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: p}}
		return env
	}
	r := w.run(from(yesRun), "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	if !strings.Contains(r.stderr, "--from without --groups") {
		t.Errorf("reason:\n%s", r.stderr)
	}
	w.pm.exit["brew:jq"] = 1
	r = w.run(from(yesRun, "base"), "", nil)
	r.want(t, setup.Failed, exitcode.Failed)
	if !strings.Contains(r.stderr, "envmgr packages install --file "+p+" jq") {
		t.Errorf("retry does not name the file:\n%s", r.stderr)
	}
}

// --plan: no groups given or remembered needs a person naming --groups;
// remembered groups are planned; nothing runs, nothing is written, exit 0.
func TestPackagesPlan(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	before := snapshot(t, w.f.home, w.f.em)
	r := w.run(w.env(planRun), "", nil)
	r.want(t, setup.NeedsPerson, 0)
	if !strings.Contains(r.stdout, "--groups") {
		t.Errorf("plan does not name --groups:\n%s", r.stdout)
	}
	r = w.run(w.env(planRun, "base"), "", nil)
	if r.code != 0 || !strings.Contains(r.stdout, "brew install --formula jq") || !strings.Contains(r.stdout, "Would ask: Install 1 package now?") {
		t.Errorf("plan exit %d:\n%s", r.code, r.stdout)
	}
	if e := r.entry(t, setup.IDPackages); e.Ran {
		t.Error("Run was called under --plan")
	}
	if _, a := w.pm.counts(); a != 0 {
		t.Error("an installer ran under --plan")
	}
	if after := snapshot(t, w.f.home, w.f.em); after != before {
		t.Errorf("--plan wrote:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	w.remember("dev")
	before = snapshot(t, w.f.home, w.f.em)
	r = w.run(w.env(planYesRun), "", nil)
	if r.code != 0 || !strings.Contains(r.stdout, "ripgrep") {
		t.Errorf("--plan with remembered groups exit %d:\n%s", r.code, r.stdout)
	}
	if after := snapshot(t, w.f.home, w.f.em); after != before {
		t.Error("--plan --yes wrote")
	}
}

// Someone else's file (an origin key) at the default location: --yes
// installs nothing and runs no program (needs a person, exit 3); attended,
// remembered groups are not offered, packages.run is never answerable by
// --yes, and nothing is saved or approved.
func TestPackagesSomeoneElsesFile(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile("version: 1\norigin: {ref: \"hub:ana/work\"}\ngroups:\n  base: [jq]\n  dev: [ripgrep]\n")
	w.remember("base")
	r := w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	if q, a := w.pm.counts(); q+a != 0 {
		t.Errorf("%d programs ran for someone else's file under --yes", q+a)
	}
	env := w.env(attendedRun)
	st := w.detect(env)
	if !strings.Contains(findingText(st), "hub:ana/work") {
		t.Errorf("Detect does not name the origin: %s", findingText(st))
	}
	ask := &scripted{t: t, many: map[string][]string{qPackagesGroups: {"1"}}}
	op, err := w.step.Prepare(context.Background(), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("Prepare: %v %v", op, err)
	}
	if q := op.Confirmation(); q.Unattended || !strings.Contains(q.Text, "someone else's setup") {
		t.Errorf("confirmation %+v", q)
	}
	// Even with --groups the question stays for a person.
	op.(setup.Closer).Close()
	op, err = w.step.Prepare(context.Background(), w.env(attendedRun, "base"), st, failAsker{t})
	if err != nil || op.Confirmation().Unattended {
		t.Fatalf("with --groups: %v %+v", err, op)
	}
	groupsBefore := readFile(t, filepath.Join(w.f.em, install.GroupsFile))
	var out safeBuffer
	res := op.Run(context.Background(), setup.IO{Out: &out, Err: &out, Hold: func(string) func() { return func() {} }})
	if res.Outcome != setup.Done {
		t.Fatalf("result %+v\n%s", res, out.String())
	}
	if readFile(t, filepath.Join(w.f.em, install.GroupsFile)) != groupsBefore {
		t.Error("groups were saved for someone else's file")
	}
	if _, err := os.Stat(filepath.Join(w.f.em, "packages-approved.json")); err == nil {
		t.Error("an approval was recorded for someone else's file")
	}
}

// A repository file: --yes installs only approved entries (none: needs a
// person, nothing runs); an attended yes records the approval; then --yes
// installs; a source registered in the same run installs nothing.
func TestPackagesRepositoryFileApprovals(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	repo := w.f.localRepo("repo")
	writeFileAt(t, filepath.Join(repo, pkgfile.FileName), twoGroups)
	w.f.register(repo, "")

	r := w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	if _, a := w.pm.counts(); a != 0 {
		t.Error("an unapproved repository entry was installed")
	}
	if !strings.Contains(r.stderr, "review it once") {
		t.Errorf("no review command:\n%s", r.stderr)
	}

	// Attended, a person says no: nothing recorded.
	r = w.run(w.env(attendedRun, "base"), "n\n", nil)
	r.want(t, setup.Skipped, 0)
	if _, err := os.Stat(filepath.Join(w.f.em, "packages-approved.json")); err == nil {
		t.Error("a no recorded an approval")
	}
	// A yes records it (and installs).
	r = w.run(w.env(attendedRun, "base"), "y\n", nil)
	r.want(t, setup.Done, 0)
	if got := readFile(t, filepath.Join(w.f.em, "packages-approved.json")); !strings.Contains(got, `"jq"`) {
		t.Errorf("approval: %s", got)
	}

	// Approved, but the repository was registered in this run: nothing.
	delete(w.pm.installed, "brew:jq")
	env := w.env(yesRun, "base")
	env.NewDotfilesSource = true
	r = w.run(env, "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	if _, a := w.pm.counts(); a != 1 {
		t.Errorf("a new source installed something: %v", w.pm.attaches)
	}
	// A later --yes run installs the approved entry.
	r = w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.Done, 0)
	if _, a := w.pm.counts(); a != 2 {
		t.Errorf("approved entry not installed: %v", w.pm.attaches)
	}
	// Changing the file asks again.
	writeFileAt(t, filepath.Join(repo, pkgfile.FileName), twoGroups+"# changed\n")
	delete(w.pm.installed, "brew:jq")
	r = w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
}

// An invalid package file under --yes: blocked, exit 3; --plan exits 0.
func TestPackagesInvalidFile(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile("version: 1\ngroups:\n  base: [jq\n")
	w.pm.panics = true
	w.run(w.env(yesRun, "base"), "", nil).want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	w.run(w.env(planRun, "base"), "", nil).want(t, setup.NeedsPerson, 0)
	// An unknown --groups name fails the step (exit 1).
	w.homeFile(twoGroups)
	r := w.run(w.env(yesRun, "nope"), "", nil)
	r.want(t, setup.Failed, exitcode.Failed)
}

// Elevated Windows terminal: packages.elevated is asked before any query
// (never answered by --yes); no: nothing of winget runs and the step needs a
// person; yes: every action is marked elevated. --yes without
// --allow-elevated checks nothing and writes nothing.
func TestPackagesElevatedWindows(t *testing.T) {
	w := newPkgWorld(t, winElevated, wingetMgr)
	w.homeFile(twoGroups)
	env := w.env(attendedRun, "base")
	st := w.detect(env)
	queriesAtQuestion := -1
	ask := &recordingConfirm{failAsker: failAsker{t}, answer: false, onAsk: func(q setup.Question) {
		queriesAtQuestion, _ = w.pm.counts()
		if q.Unattended {
			t.Error("packages.elevated is answerable by --yes")
		}
	}}
	_, err := w.step.Prepare(context.Background(), env, st, ask)
	if ask.asked != qPackagesElevated || queriesAtQuestion != 0 {
		t.Errorf("asked %q with %d queries before it", ask.asked, queriesAtQuestion)
	}
	if !isPersonNeeded(err) {
		t.Errorf("no: %v, want needs a person", err)
	}
	if q, a := w.pm.counts(); q+a != 0 {
		t.Errorf("winget ran %d times after a no", q+a)
	}

	ask = &recordingConfirm{failAsker: failAsker{t}, answer: true}
	op, err := w.step.Prepare(context.Background(), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("yes: %v %v", op, err)
	}
	for _, a := range op.Preview() {
		if !a.Elevated || a.NeedsElevation {
			t.Errorf("action %+v: every line runs as administrator; winget does not need it", a)
		}
	}
	op.(setup.Closer).Close()

	// --yes without --allow-elevated: no query, no lock file, exit 3.
	before := snapshot(t, w.f.home, w.f.em)
	q0, _ := w.pm.counts()
	r := w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.NeedsPerson, exitcode.NeedsPerson)
	if q, _ := w.pm.counts(); q != q0 {
		t.Error("--yes in an elevated terminal ran a query")
	}
	if after := snapshot(t, w.f.home, w.f.em); after != before {
		t.Errorf("wrote:\n%s\n%s", before, after)
	}
	// --yes --allow-elevated: the question is not asked; winget runs.
	env = w.env(yesRun, "base")
	env.AllowElevated = true
	r = w.run(env, "", nil)
	r.want(t, setup.Done, 0)
	if !strings.Contains(r.stderr, "runs as administrator") {
		t.Errorf("lines not marked:\n%s", r.stderr)
	}
}

// recordingConfirm answers one confirmation and refuses everything else.
type recordingConfirm struct {
	failAsker
	answer bool
	asked  string
	onAsk  func(setup.Question)
}

func (a *recordingConfirm) Confirm(_ context.Context, q setup.Question) (bool, error) {
	a.asked = q.ID
	if a.onAsk != nil {
		a.onAsk(q)
	}
	return a.answer, nil
}

// A held installer survives two signals: the second Ctrl-C only says envmgr
// waits; nothing else starts after the first; exit 130 after the report.
func TestPackagesHeldInstallerSurvivesTwoSignals(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	sigs := make(chan os.Signal, 4)
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	w.pm.onAttach = func(proc.Spec) {
		started <- struct{}{}
		<-release
	}
	done := make(chan pkgRun, 1)
	go func() { done <- w.run(w.env(yesRun, "base", "dev"), "", sigs) }()
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the installer did not start")
	}
	sigs <- os.Interrupt
	sigs <- os.Interrupt
	time.Sleep(200 * time.Millisecond) // let the signal goroutine handle both
	close(release)
	var r pkgRun
	select {
	case r = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not end")
	}
	if len(r.exits) != 0 {
		t.Errorf("envmgr exited (%v) while the installer was held", r.exits)
	}
	if got := strings.Join(w.pm.attaches, "\n"); got != jqBrew {
		t.Errorf("after the interrupt something else started: %q", got)
	}
	r.want(t, setup.Interrupted, exitcode.Interrupted)
	if !strings.Contains(r.stderr, "Waiting for installing jq") {
		t.Errorf("no waiting note:\n%s", r.stderr)
	}
}

// --- pure parts -------------------------------------------------------------

// One action per step, in order, with the exact argv: sudo -v and sudo -k
// included, elevation and network as the step says.
func TestPackagesPreviewActions(t *testing.T) {
	apt := "/usr/bin/apt-get"
	steps := []install.Step{
		{Kind: install.StepSudoValidate, Argv: []string{"/usr/bin/sudo", "-v"}, Elevated: true, Sudo: true},
		{Kind: install.StepRefresh, Argv: []string{"/usr/bin/sudo", "--", apt, "update"}, Elevated: true, Sudo: true},
		{Kind: install.StepInstall, Entry: entryOf("fd", pkgid.Apt, "fd-find"), Argv: []string{"/usr/bin/sudo", "--", apt, "install", "--no-remove", "-y", "--", "fd-find"}, Elevated: true, Sudo: true},
		{Kind: install.StepSudoDrop, Argv: []string{"/usr/bin/sudo", "-k"}, Elevated: true, Sudo: true},
		{Kind: install.StepInstall, Entry: entryOf("jq", pkgid.Brew, "jq"), Argv: []string{"/home/linuxbrew/.linuxbrew/bin/brew", "install", "--formula", "jq"}, Env: []string{"HOMEBREW_NO_ASK=1"}},
	}
	acts := previewActions(steps, packagesCommand(packages.Request{}))
	if len(acts) != len(steps) {
		t.Fatalf("%d actions for %d steps", len(acts), len(steps))
	}
	for i, a := range acts {
		if strings.Join(a.Runs, " ") != strings.Join(steps[i].Argv, " ") {
			t.Errorf("action %d runs %q, want %q", i, a.Runs, steps[i].Argv)
		}
		if a.Elevated != steps[i].Elevated {
			t.Errorf("action %d elevated %v", i, a.Elevated)
		}
	}
	want := []struct{ needs, network bool }{{true, false}, {true, true}, {true, true}, {true, false}, {false, true}}
	for i, wnt := range want {
		if acts[i].NeedsElevation != wnt.needs || acts[i].Network != wnt.network {
			t.Errorf("action %d: needs %v network %v", i, acts[i].NeedsElevation, acts[i].Network)
		}
	}
	if !strings.Contains(acts[0].Summary, "password") || !strings.Contains(acts[3].Summary, "drop") {
		t.Errorf("sudo summaries: %q %q", acts[0].Summary, acts[3].Summary)
	}
	if strings.Join(acts[2].Command, " ") != "envmgr packages install fd" || acts[0].Command != nil {
		t.Errorf("commands %q %q", acts[2].Command, acts[0].Command)
	}
	if !strings.Contains(acts[4].Summary, "HOMEBREW_NO_ASK=1") {
		t.Errorf("the driver's environment is not shown: %q", acts[4].Summary)
	}
	if c := packagesCommand(packages.Request{File: "/x/p.yaml"})("jq"); strings.Join(c, " ") != "envmgr packages install --file /x/p.yaml jq" {
		t.Errorf("command with a file: %q", c)
	}
}

// Result mapping of plan section 4.
func TestPackagesResultMapping(t *testing.T) {
	item := func(name string, o install.Outcome) install.Item {
		return install.Item{Name: name, Outcome: o, Manager: pkgid.Brew, Reason: "why", Retry: "envmgr packages install " + name}
	}
	cases := []struct {
		name string
		rep  install.Report
		want setup.Outcome
	}{
		{"interrupted", install.Report{Interrupted: true, Items: []install.Item{item("a", install.Installed), item("b", install.NotRun)}}, setup.Interrupted},
		{"interrupted item", install.Report{Items: []install.Item{item("a", install.Interrupted), item("b", install.Failed)}}, setup.Interrupted},
		{"failed", install.Report{Items: []install.Item{item("a", install.Failed), item("b", install.NeedsPerson)}}, setup.Failed},
		{"manual", install.Report{Items: []install.Item{item("a", install.Installed), item("b", install.NeedsPerson)}}, setup.NeedsPerson},
		{"not run", install.Report{Items: []install.Item{item("a", install.NotRun)}}, setup.NeedsPerson},
		{"done", install.Report{Items: []install.Item{item("a", install.Installed), item("b", install.Already), item("c", install.Skipped)}}, setup.Done},
		{"already", install.Report{Items: []install.Item{item("a", install.Already)}}, setup.AlreadyDone},
	}
	for _, c := range cases {
		res := reportResult(c.rep)
		if res.Outcome != c.want {
			t.Errorf("%s: %s, want %s", c.name, res.Outcome, c.want)
		}
	}
	res := reportResult(install.Report{Reboot: true, NewShell: []string{"gopass"}, Items: []install.Item{item("gopass", install.Installed), item("x", install.NeedsPerson)}})
	if len(res.Restarts) != 2 || res.Restarts[0].Kind != setup.RestartReboot || res.Restarts[1].Kind != setup.RestartTerminal || res.Restarts[1].Tools[0] != "gopass" {
		t.Errorf("restarts %+v", res.Restarts)
	}
	if len(res.Leftovers) != 1 || res.Leftovers[0].Command != "envmgr packages install x" || !strings.Contains(res.Leftovers[0].Text, "x (brew): why") {
		t.Errorf("leftovers %+v", res.Leftovers)
	}
}

// A new shell is needed for a tool installed in this run that is not on
// PATH; the secrets step then says "open a new terminal".
func TestPackagesRestartForToolsNotOnPath(t *testing.T) {
	w := newPkgWorld(t, macMachine, brewManager)
	w.homeFile(twoGroups)
	r := w.run(w.env(yesRun, "base"), "", nil)
	r.want(t, setup.Done, 0)
	if len(r.rep.Restarts) != 1 || r.rep.Restarts[0].Kind != setup.RestartTerminal || len(r.rep.Restarts[0].Tools) != 1 || r.rep.Restarts[0].Tools[0] != "jq" {
		t.Errorf("restarts %+v", r.rep.Restarts)
	}
}

func entryOf(name string, m pkgid.Manager, id string) plan.Entry {
	return plan.Entry{Name: name, Status: plan.Install, Manager: m, ID: id}
}
