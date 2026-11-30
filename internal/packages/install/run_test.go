package install

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

func debianWorld(t *testing.T, extra ...platform.ManagerInfo) *world {
	w := newWorld(t, debian, append([]platform.ManagerInfo{aptInfo}, extra...))
	for _, id := range []string{"jq", "ripgrep", "git", "fd-find", "bat"} {
		w.m.known[key(pkgid.Apt, id)] = true
	}
	return w
}

// An attended apt run as a normal user: sudo -v, the installs through sudo
// with fixed paths, sudo -k; each command checked before and after.
func TestAptAttendedRun(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq", "ripgrep"), Options{})
	want := []string{
		"/usr/bin/sudo -v",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- jq",
		"/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- ripgrep",
		"/usr/bin/sudo -k",
	}
	if got := argvs(p); !slices.Equal(got, want) {
		t.Fatalf("steps:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rep := w.run(p)
	if got := attached(w.m); !slices.Equal(got, want) {
		t.Fatalf("ran:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, n := range []string{"jq", "ripgrep"} {
		if it := itemOf(t, rep.Items, n); it.Outcome != Installed || !it.Elevated {
			t.Errorf("%s: %+v", n, it)
		}
	}
	if rep.ExitCode() != exitcode.OK {
		t.Errorf("exit %d", rep.ExitCode())
	}
	for _, s := range w.m.attachs {
		if s.Dir != "/" {
			t.Errorf("%s %q ran in %s, not /", s.Path, s.Args, s.Dir)
		}
		if !slices.Equal(s.Env, []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color"}) {
			t.Errorf("sudo got the environment %q", s.Env)
		}
		if s.Path != "/usr/bin/sudo" {
			t.Errorf("ran %s", s.Path)
		}
	}
	// Presence was asked in Prepare, again just before, and after each install.
	if n := strings.Count(w.m.eventLog(), "query apt jq"); n != 3 {
		t.Errorf("jq presence asked %d times:\n%s", n, w.m.eventLog())
	}
	// The preflight ran in Prepare and again before the install.
	if n := strings.Count(w.m.eventLog(), "preflight apt jq"); n != 2 {
		t.Errorf("jq preflight ran %d times", n)
	}
	if w.m.ticket {
		t.Error("the sudo ticket is still valid after the run")
	}
}

// A second run starts no install command (I2).
func TestSecondRunInstallsNothing(t *testing.T) {
	w := debianWorld(t)
	w.run(w.prepare(names("jq"), Options{}))
	before := w.m.attachCount()
	p := w.prepare(names("jq"), Options{})
	if len(p.Steps()) != 0 {
		t.Fatalf("steps on the second run: %q", argvs(p))
	}
	rep := w.run(p)
	if w.m.attachCount() != before {
		t.Errorf("the second run started %v", attached(w.m)[before:])
	}
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Already || rep.ExitCode() != 0 {
		t.Errorf("%+v exit %d", it, rep.ExitCode())
	}
}

// Presence step 2: installed by another usable manager with a source.
func TestPresentThroughAnotherManager(t *testing.T) {
	w := debianWorld(t, brewLinux)
	w.m.installed[key(pkgid.Brew, "jq")] = true
	p := w.prepare(names("jq"), Options{})
	if len(p.Steps()) != 0 {
		t.Fatalf("steps: %q", argvs(p))
	}
	if it := itemOf(t, p.Items(), "jq"); it.Outcome != Already || !strings.Contains(it.Reason, "brew") {
		t.Errorf("%+v", it)
	}
}

// Presence unknown runs nothing for that entry; the others go on.
func TestUnknownPresenceRunsNothing(t *testing.T) {
	w := debianWorld(t)
	w.m.queryErr[key(pkgid.Apt, "jq")] = errors.New("dpkg is locked")
	p := w.prepare(names("jq", "ripgrep"), Options{})
	if got := argvs(p); slices.ContainsFunc(got, func(s string) bool { return strings.HasSuffix(s, " jq") }) {
		t.Fatalf("jq has a step: %q", got)
	}
	rep := w.run(p)
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed || !strings.Contains(it.Reason, "could not tell") {
		t.Errorf("jq: %+v", it)
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Installed {
		t.Errorf("ripgrep: %+v", it)
	}
	if rep.ExitCode() != exitcode.Failed {
		t.Errorf("exit %d", rep.ExitCode())
	}
}

// What changes while a person reads the plan is checked again just before
// each command: unknown presence, installed meanwhile, the name gone.
func TestRecheckJustBeforeEachInstall(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq", "ripgrep", "git"), Options{})
	if len(p.Steps()) != 5 {
		t.Fatalf("steps: %q", argvs(p))
	}
	w.m.queryErr[key(pkgid.Apt, "jq")] = errors.New("dpkg is locked")
	w.m.installed[key(pkgid.Apt, "ripgrep")] = true
	delete(w.m.known, key(pkgid.Apt, "git"))
	rep := w.run(p)
	for _, a := range attached(w.m) {
		if strings.Contains(a, "apt-get install") {
			t.Errorf("ran %s", a)
		}
	}
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed {
		t.Errorf("jq: %+v", it)
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Already {
		t.Errorf("ripgrep: %+v", it)
	}
	if it := itemOf(t, rep.Items, "git"); it.Outcome != Failed || !strings.Contains(it.Reason, "no such package") {
		t.Errorf("git: %+v", it)
	}
}

func TestPreflightRefusesAnUnknownName(t *testing.T) {
	w := debianWorld(t)
	delete(w.m.known, key(pkgid.Apt, "jq"))
	p := w.prepare(names("jq"), Options{})
	if len(p.Steps()) != 0 {
		t.Fatalf("steps: %q", argvs(p))
	}
	it := itemOf(t, p.Items(), "jq")
	if it.Outcome != Failed || !strings.Contains(it.Reason, "--refresh") {
		t.Errorf("%+v", it)
	}
}

// rootManagers are the managers whose installs need an exact-name preflight.
var rootManagers = []struct {
	m    platform.Machine
	info platform.ManagerInfo
}{{debian, aptInfo}, {fedora, dnfInfo}, {arch, pacmanInfo}}

// A required preflight that is not proven: the entry needs a person, its
// planned command is shown as text and no process starts at all, not even a
// query, although the name is known and sudo is there. The drivers are
// proven in every build now (manager.TestPreflightsProvenInNormalBuilds), so
// the test switch testUnproven stands in for a driver that is not.
func TestUnprovenPreflightStartsNoProcess(t *testing.T) {
	for _, mc := range rootManagers {
		w := newWorld(t, mc.m, []platform.ManagerInfo{mc.info})
		w.m.known[key(mc.info.Manager, "jq")] = true
		w.host.testUnproven = true
		p := w.prepare(names("jq"), Options{})
		if len(p.Steps()) != 0 || p.Runnable() {
			t.Errorf("%s: steps %q", mc.info.Manager, argvs(p))
		}
		rep := w.run(p)
		if len(w.m.queries)+len(w.m.attachs) != 0 {
			t.Errorf("%s: started %d queries and %d programs", mc.info.Manager, len(w.m.queries), len(w.m.attachs))
		}
		it := itemOf(t, rep.Items, "jq")
		if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "not proven") || !strings.Contains(it.Command, "jq") {
			t.Errorf("%s: %+v", mc.info.Manager, it)
		}
		if rep.ExitCode() != exitcode.NeedsPerson {
			t.Errorf("%s: exit %d", mc.info.Manager, rep.ExitCode())
		}
	}
}

// The drivers themselves (no test switch): apt, dnf and pacman are proven in
// every build, so a known name is checked by its exact-name preflight and
// installed through sudo; a name the preflight does not find starts no
// install, and only the presence query and the preflight ran.
func TestProvenPreflightGatesTheInstall(t *testing.T) {
	for _, mc := range rootManagers {
		mg := mc.info.Manager
		w := newWorld(t, mc.m, []platform.ManagerInfo{mc.info})
		w.host.testProven = false
		w.m.known[key(mg, "jq")] = true
		rep := w.run(w.prepare(names("jq"), Options{}))
		if it := itemOf(t, rep.Items, "jq"); it.Outcome != Installed || !it.Elevated {
			t.Errorf("%s known: %+v", mg, it)
		}
		if n := strings.Count(w.m.eventLog(), fmt.Sprintf("preflight %s jq", mg)); n != 2 {
			t.Errorf("%s: jq preflight ran %d times:\n%s", mg, n, w.m.eventLog())
		}

		w2 := newWorld(t, mc.m, []platform.ManagerInfo{mc.info})
		w2.host.testProven = false
		p := w2.prepare(names("jq"), Options{})
		if len(p.Steps()) != 0 {
			t.Errorf("%s unknown: steps %q", mg, argvs(p))
		}
		rep = w2.run(p)
		if len(w2.m.attachs) != 0 {
			t.Errorf("%s unknown: ran %v", mg, attached(w2.m))
		}
		if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed || !strings.Contains(it.Reason, "no such package") {
			t.Errorf("%s unknown: %+v", mg, it)
		}
		if !strings.Contains(w2.m.eventLog(), fmt.Sprintf("preflight %s jq", mg)) {
			t.Errorf("%s unknown: the preflight did not run:\n%s", mg, w2.m.eventLog())
		}
	}
}

// The verification after the command decides, whatever the exit code.
func TestVerificationOverridesTheExitCode(t *testing.T) {
	w := debianWorld(t)
	w.m.noEffect[key(pkgid.Apt, "jq")] = true // exits 0, installs nothing
	rep := w.run(w.prepare(names("jq"), Options{}))
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed || !strings.Contains(it.Reason, "not installed") {
		t.Errorf("jq: %+v", it)
	}
	// Exits 100, but the verification finds it installed.
	w2 := debianWorld(t)
	w2.m.installExit[key(pkgid.Apt, "jq")] = 100
	w2.m.presentAfter[key(pkgid.Apt, "jq")] = 3 // Prepare, the re-check, then verification
	rep = w2.run(w2.prepare(names("jq"), Options{}))
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Installed {
		t.Errorf("jq after exit 100 but installed: %+v", it)
	}
	if len(rep.Warnings) == 0 || !strings.Contains(strings.Join(rep.Warnings, "\n"), "reports it installed") {
		t.Errorf("warnings: %q", rep.Warnings)
	}
}

// One failure does not stop the rest; exit 1.
func TestOneFailureThenTheRest(t *testing.T) {
	w := debianWorld(t)
	w.m.installExit[key(pkgid.Apt, "jq")] = 100
	rep := w.run(w.prepare(names("jq", "ripgrep"), Options{}))
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed || !strings.Contains(it.Reason, "apt-get exited 100") || it.Retry != "envmgr packages install jq" {
		t.Errorf("jq: %+v", it)
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Installed {
		t.Errorf("ripgrep: %+v", it)
	}
	if rep.ExitCode() != exitcode.Failed {
		t.Errorf("exit %d", rep.ExitCode())
	}
}

// dnf's lock error stops dnf for the run; other managers go on.
func TestManagerWideStop(t *testing.T) {
	w := newWorld(t, fedora, []platform.ManagerInfo{dnfInfo, flatpakInfo})
	for _, id := range []string{"jq", "ripgrep", "git"} {
		w.m.known[key(pkgid.Dnf, id)] = true
	}
	w.m.installExit[key(pkgid.Dnf, "jq")] = 200
	req := w.file("version: 1\ngroups:\n  g:\n    - jq\n    - ripgrep\n    - firefox: {flatpak: org.mozilla.firefox}\n", "g")
	rep := w.run(w.prepare(req, Options{}))
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed {
		t.Errorf("jq: %+v", it)
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NotRun || !strings.Contains(it.Reason, "dnf cannot work now") {
		t.Errorf("ripgrep: %+v", it)
	}
	if it := itemOf(t, rep.Items, "firefox"); it.Outcome != Installed {
		t.Errorf("firefox: %+v", it)
	}
	for _, a := range attached(w.m) {
		if strings.Contains(a, "-- ripgrep") {
			t.Errorf("ran %s after dnf stopped", a)
		}
	}
}

// A program that cannot be started stops its manager.
func TestExecutableGoneStopsTheManager(t *testing.T) {
	w := debianWorld(t, brewLinux)
	req := w.file("version: 1\ngroups:\n  g:\n    - jq: {via: brew}\n    - ripgrep: {via: brew}\n    - git\n", "g")
	runner := &startFails{fakeMachine: w.m, match: func(s proc.Spec) bool { return s.Path == brewLinux.Path }}
	w.host.Runner = runner
	rep := w.run(w.prepare(req, Options{}))
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed {
		t.Errorf("jq: %+v", it)
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NotRun || !strings.Contains(it.Reason, "could not be started") {
		t.Errorf("ripgrep: %+v", it)
	}
	if it := itemOf(t, rep.Items, "git"); it.Outcome != Installed {
		t.Errorf("git: %+v", it)
	}
	if runner.starts != 1 {
		t.Errorf("brew started %d times", runner.starts)
	}
}

type startFails struct {
	*fakeMachine
	match  func(proc.Spec) bool
	starts int
}

func (s *startFails) Attach(spec proc.Spec) (int, error) {
	if s.match(spec) {
		s.starts++
		return -1, fmt.Errorf("%w: %s: no such file", proc.ErrStart, spec.Path)
	}
	return s.fakeMachine.Attach(spec)
}

// Interactive installs get the terminal; unattended ones the null device.
func TestStdinOnlyWhenAttended(t *testing.T) {
	w := debianWorld(t, brewLinux)
	req := w.file("version: 1\ngroups:\n  g:\n    - jq: {via: brew}\n", "g")
	in := tempFile(t)
	w.run2(w.prepare(req, Options{}), Terminal{In: in})
	if s := w.m.attachs[len(w.m.attachs)-1]; s.Stdin != in {
		t.Errorf("attended brew got stdin %v", s.Stdin)
	}
	w2 := debianWorld(t, brewLinux)
	req = w2.file("version: 1\ngroups:\n  g:\n    - jq: {via: brew}\n", "g")
	w2.run2(w2.prepare(req, Options{Unattended: true}), Terminal{In: in})
	if s := w2.m.attachs[len(w2.m.attachs)-1]; s.Stdin != nil {
		t.Errorf("unattended brew got stdin %v", s.Stdin)
	}
}

func (w *world) run2(p *Prepared, t Terminal) Report { return p.Run(context.Background(), t) }

// Every program gets a new working folder, removed afterwards; programs run
// through sudo run in "/".
func TestWorkingFolders(t *testing.T) {
	w := debianWorld(t, brewLinux)
	req := w.file("version: 1\ngroups:\n  g:\n    - jq\n    - ripgrep: {via: brew}\n", "g")
	w.run(w.prepare(req, Options{}))
	seen := map[string]bool{}
	for _, s := range append(append([]proc.Spec(nil), w.m.queries...), w.m.attachs...) {
		if s.Path == "/usr/bin/sudo" {
			if s.Dir != "/" {
				t.Errorf("sudo in %s", s.Dir)
			}
			continue
		}
		if seen[s.Dir] {
			t.Errorf("working folder %s used twice", s.Dir)
		}
		seen[s.Dir] = true
		if !strings.HasPrefix(s.Dir, "/tmp/envmgr-run-") {
			t.Errorf("%s ran in %s", s.Path, s.Dir)
		}
	}
	if len(w.removed) != len(w.workDirs) {
		t.Errorf("made %d folders, removed %d", len(w.workDirs), len(w.removed))
	}
}

// The child environment is the cleaned one plus the driver's variables;
// root programs get nothing from the person's environment.
func TestChildEnvironment(t *testing.T) {
	w := debianWorld(t, brewLinux)
	w.svc.Environ = append(w.svc.Environ, "ENVMGR_PROFILE=dev", "ENVMGR_VARS=PATH", "ENVMGR_PREV_PATH=/usr/bin:/bin", "PATH=/evil/bin")
	req := w.file("version: 1\ngroups:\n  g:\n    - jq: {via: brew}\n", "g")
	w.run(w.prepare(req, Options{}))
	s := w.m.attachs[len(w.m.attachs)-1]
	if slices.Contains(s.Env, "PATH=/evil/bin") || !slices.Contains(s.Env, "PATH=/usr/bin:/bin") {
		t.Errorf("the active profile's PATH reached brew: %q", s.Env)
	}
	for _, v := range []string{"HOMEBREW_NO_INSTALL_UPGRADE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_ASK=1"} {
		if !slices.Contains(s.Env, v) {
			t.Errorf("brew is missing %s", v)
		}
	}
	for _, q := range w.m.queries {
		if q.Path == manager.DpkgQueryPath && slices.ContainsFunc(q.Env, func(e string) bool { return strings.HasPrefix(e, "APT_CONFIG") }) {
			t.Errorf("dpkg-query got APT_CONFIG")
		}
	}
}

func TestExitCodePrecedence(t *testing.T) {
	cases := []struct {
		items []Outcome
		intr  bool
		want  int
	}{
		{nil, false, 0},
		{[]Outcome{Installed, Already, Skipped}, false, 0},
		{[]Outcome{Installed, NeedsPerson}, false, 3},
		{[]Outcome{Installed, NotRun}, false, 3},
		{[]Outcome{NeedsPerson, Failed}, false, 1},
		{[]Outcome{Failed, Interrupted}, false, 130},
		{[]Outcome{Failed, NotRun}, true, 130},
		{[]Outcome{Installed}, true, 130},
	}
	for _, c := range cases {
		var r Report
		r.Interrupted = c.intr
		for _, o := range c.items {
			r.Items = append(r.Items, Item{Outcome: o})
		}
		if got := r.ExitCode(); got != c.want {
			t.Errorf("%v interrupted=%v: exit %d, want %d", c.items, c.intr, got, c.want)
		}
	}
	if (Item{}).Outcome != Failed {
		t.Error("the zero outcome is not Failed")
	}
}

func TestErrorCode(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{nil, 0},
		{refuse(ErrLocked, "x"), 2},
		{refuse(ErrNeedsReview, "x"), 2},
		{fmt.Errorf("wrapped: %w", refuse(ErrPlanChanged, "x")), 2},
		{context.Canceled, 130},
		{fmt.Errorf("q: %w", context.Canceled), 130},
		{errors.New("invalid file"), 1},
	} {
		if got := ErrorCode(c.err); got != c.want {
			t.Errorf("%v: %d, want %d", c.err, got, c.want)
		}
	}
	if !errors.Is(refuse(ErrLocked, "x"), ErrRefused) || errors.Is(refuse(ErrLocked, "x"), ErrNeedsReview) {
		t.Error("refusal matching")
	}
}
