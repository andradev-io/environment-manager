package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

func planID(t *testing.T, w *world, req packages.Request, o Options) string {
	t.Helper()
	o.PlanOnly = true
	id := w.prepare(req, o).ID()
	if !isHex64(id) {
		t.Fatalf("id %q", id)
	}
	return id
}

// The id covers every step and what the run depends on.
func TestPlanIDSensitivity(t *testing.T) {
	w := debianWorld(t)
	w.m.noPassword = true
	base := planID(t, w, names("jq"), Options{})
	if again := planID(t, w, names("jq"), Options{}); again != base {
		t.Fatal("the same plan gives another id")
	}
	for name, o := range map[string]Options{
		"--refresh":           {Refresh: true},
		"--yes (sudo -n)":     {Unattended: true},
		"--ask (no -y)":       {Ask: true},
		"--accept-agreements": {AcceptAgreements: true},
		"--allow-elevated":    {AllowElevated: true},
	} {
		if planID(t, w, names("jq"), o) == base {
			t.Errorf("%s does not change the id", name)
		}
	}
	if planID(t, w, names("jq", "ripgrep"), Options{}) == base {
		t.Error("another entry does not change the id")
	}
	// ExpectPlan and Save are not part of it.
	if planID(t, w, names("jq"), Options{Save: true}) != base {
		t.Error("Save changes the id")
	}
	// The Plan.ID of phase 4 is another value.
	p := w.prepare(names("jq"), Options{PlanOnly: true})
	if p.Plan().ID() == p.ID() {
		t.Error("Prepared.ID equals Plan.ID")
	}
}

// Any field of a step's action changes the id; an action that cannot be
// encoded gives no id at all.
func TestComputeIDCoversEveryActionField(t *testing.T) {
	cmd := &manager.Command{Path: "/usr/bin/apt-get", Args: []string{"install", "--", "jq"}, Elevate: true, Notes: []string{"n"}}
	st := Step{Kind: StepInstall, Entry: plan.Entry{Name: "jq", Manager: pkgid.Apt, ID: "jq"},
		Action: plan.Action{Kind: plan.ActionCommand, Command: cmd}, Argv: []string{"/usr/bin/sudo", "--", "/usr/bin/apt-get", "install", "--", "jq"}, Elevated: true, Sudo: true}
	base := computeID(idHeader{OS: "linux"}, []Step{st})
	mutations := map[string]func(s *Step){
		"path":     func(s *Step) { s.Action.Command.Path = "/usr/bin/apt" },
		"args":     func(s *Step) { s.Action.Command.Args = []string{"install", "jq"} },
		"env":      func(s *Step) { s.Action.Command.Env = []string{"A=1"} },
		"elevate":  func(s *Step) { s.Action.Command.Elevate = false },
		"notes":    func(s *Step) { s.Action.Command.Notes = nil },
		"argv":     func(s *Step) { s.Argv = []string{"/bin/sudo", "--", "/usr/bin/apt-get", "install", "--", "jq"} },
		"name":     func(s *Step) { s.Entry.Name = "jq2" },
		"kind":     func(s *Step) { s.Kind = StepRefresh },
		"sudo":     func(s *Step) { s.Sudo = false },
		"elevated": func(s *Step) { s.Elevated = false },
		"marker":   func(s *Step) { s.Marker = markerRoot },
	}
	for name, mut := range mutations {
		s := cloneStep(st)
		mut(&s)
		if computeID(idHeader{OS: "linux"}, []Step{s}) == base {
			t.Errorf("changing %s keeps the id", name)
		}
	}
	for name, h := range map[string]idHeader{
		"root": {OS: "linux", Root: true}, "third party": {OS: "linux", ThirdParty: true},
		"repo file": {OS: "linux", RepoFile: true}, "hash": {OS: "linux", FileHash: "x"},
	} {
		if computeID(h, []Step{st}) == base {
			t.Errorf("%s does not change the id", name)
		}
	}
	bad := cloneStep(st)
	bad.Action.Kind = "release"
	if computeID(idHeader{}, []Step{bad}) != "" {
		t.Error("an unknown action kind has an id")
	}
}

// --expect-plan: a match runs; a mismatch is exit 2 with the new plan.
func TestExpectPlan(t *testing.T) {
	w := debianWorld(t)
	id := planID(t, w, names("jq"), Options{})
	p := w.prepare(names("jq"), Options{ExpectPlan: id})
	if rep := w.run(p); itemOf(t, rep.Items, "jq").Outcome != Installed {
		t.Errorf("%+v", rep.Items)
	}
	w2 := debianWorld(t)
	id = planID(t, w2, names("jq"), Options{})
	w2.m.installed[key(pkgid.Apt, "git")] = false
	p, err := w2.host.Prepare(context.Background(), w2.svc, names("jq", "git"), Options{ExpectPlan: id})
	if !errors.Is(err, ErrPlanChanged) || ErrorCode(err) != exitcode.Refused || p == nil {
		t.Fatalf("err %v p %v", err, p)
	}
	if len(p.Steps()) == 0 {
		t.Error("the new plan is not shown")
	}
	if rep := p.Run(context.Background(), Terminal{}); len(w2.m.attachs) != 0 || rep.ExitCode() == 0 {
		t.Errorf("a changed plan ran %q", attached(w2.m))
	}
	// The lock was released: another Prepare works.
	w2.prepare(names("jq"), Options{}).Close()
}

// Run starts nothing but the steps, even after the caller changed what it
// was given; and only once.
func TestRunExecutesOnlyTheSteps(t *testing.T) {
	w := debianWorld(t, brewLinux)
	req := aptBrewRequest(w)
	p := w.prepare(req, Options{})
	id := p.ID()
	// Run never reads the package file (or the catalog) again.
	if err := os.WriteFile(req.File, []byte("version: 1\ngroups:\n  g: [bat]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := argvs(p)
	steps := p.Steps()
	steps[1].Argv[2] = "/bin/sh"
	steps[1].Action.Command.Args[0] = "remove"
	pl := p.Plan()
	pl.Entries[0].Action.Command.Path = "/bin/sh"
	pl.Entries[0].Action.Command.Args[0] = "remove"
	pl.Managers[0].Path = "/bin/sh"
	if p.ID() != id || !slices.Equal(argvs(p), want) {
		t.Fatal("a copy changed the Prepared")
	}
	w.run(p)
	if got := attached(w.m); !slices.Equal(got, want) {
		t.Errorf("ran:\n%s\nsteps:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	n := len(w.m.attachs)
	rep := p.Run(context.Background(), Terminal{})
	if len(w.m.attachs) != n || rep.ExitCode() != exitcode.NeedsPerson {
		t.Errorf("a second Run started %d programs", len(w.m.attachs)-n)
	}
}

// An unknown action kind runs nothing: in Prepare no step is made, and a
// step of an unknown kind reaching Run starts nothing.
func TestUnknownActionKindRunsNothing(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq"), Options{})
	release := plan.Entry{Name: "tool", Status: plan.Install, Manager: pkgid.Apt, ID: "tool", Action: &plan.Action{Kind: "release"}}
	b := &builder{p: p, ctx: context.Background(), basis: packages.Basis{}, fails: map[pkgid.Manager]int{}, broken: map[pkgid.Manager]bool{}}
	p.plan.Entries = append(p.plan.Entries, release)
	p.entries = append(p.entries, entryState{item: Item{Name: "tool"}})
	before := len(w.m.queries)
	if err := b.entry(len(p.entries)-1, release); err != nil {
		t.Fatal(err)
	}
	if it := p.entries[len(p.entries)-1]; !it.decided || it.item.Outcome != Failed || len(b.pending) != 0 || len(w.m.queries) != before {
		t.Errorf("%+v pending %d", it, len(b.pending))
	}
	// A step whose action kind is unknown.
	for i := range p.steps {
		if p.steps[i].pub.Kind == StepInstall {
			p.steps[i].pub.Action = plan.Action{Kind: "release"}
		}
	}
	rep := w.run(p)
	for _, a := range attached(w.m) {
		if strings.Contains(a, "apt-get") {
			t.Errorf("ran %s", a)
		}
	}
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Failed {
		t.Errorf("%+v", it)
	}
}

// No command line removes or upgrades anything: every driver, every mode.
func TestNoRemoveOrUpgradeVerbs(t *testing.T) {
	for _, bad := range [][]string{
		{"/usr/bin/apt-get", "remove", "jq"}, {"/usr/bin/apt-get", "install", "--", "jq", "purge"},
		{"/usr/bin/pacman", "-R", "jq"}, {"/usr/bin/pacman", "-Rns", "jq"}, {"/usr/bin/pacman", "-Syu"},
		{"/usr/bin/pacman", "-Sy", "jq"}, {"/usr/bin/dnf", "upgrade"}, {"/usr/bin/dnf", "install", "--allowerasing", "jq"},
		{"/x/brew", "uninstall", "jq"}, {"C:\\w\\winget.exe", "upgrade", "--all"}, {"/usr/bin/apt-get", "install", "\x1b[2J"},
	} {
		if checkArgv(bad, nil) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := checkArgv([]string{"/usr/bin/apt-get", "install", "--no-remove", "-y", "--", "jq"}, nil); err != nil {
		t.Errorf("--no-remove refused: %v", err)
	}
	infos := map[pkgid.Manager]platform.ManagerInfo{
		pkgid.Apt: aptInfo, pkgid.Dnf: dnfInfo, pkgid.Pacman: pacmanInfo, pkgid.Brew: brewLinux, pkgid.BrewCask: caskMac,
		pkgid.Winget: wingetInfo, pkgid.Scoop: scoopInfo, pkgid.Choco: chocoInfo, pkgid.Nix: nixInfo, pkgid.Flatpak: flatpakInfo,
	}
	modes := []manager.Mode{{}, {Unattended: true}, {Ask: true}, {AcceptAgreements: true}, {AcceptRepoKeys: true}, {Unattended: true, AcceptAgreements: true, AcceptRepoKeys: true}}
	for _, d := range manager.All(manager.Config{SystemRoot: `C:\Windows`}) {
		info := infos[d.Name()]
		id := "jq"
		src := catalog.Source{ID: id}
		switch d.Name() {
		case pkgid.Winget:
			src.ID = "jqlang.jq"
		case pkgid.Flatpak:
			src.ID = "org.example.App"
		case pkgid.Scoop:
			src.Bucket = "main"
		}
		for _, mode := range modes {
			c, err := d.Install(info, src, mode)
			if err != nil {
				t.Fatalf("%s %+v: %v", d.Name(), mode, err)
			}
			if err := checkArgv(append([]string{c.Path}, c.Args...), c.Env); err != nil {
				t.Errorf("%s %+v: %v", d.Name(), mode, err)
			}
		}
	}
}

// What is shown is safe for a terminal, whatever a manager's reason holds.
func TestShownTextIsTerminalSafe(t *testing.T) {
	bad := platform.ManagerInfo{Manager: pkgid.Brew, Why: "evil \x1b[2J\x1b]0;title\x07 reason", HowTo: ""}
	w := newWorld(t, macos, []platform.ManagerInfo{bad})
	p := w.prepare(names("jq"), Options{})
	var b bytes.Buffer
	if err := p.WritePreview(&b); err != nil {
		t.Fatal(err)
	}
	rep := w.run(p)
	_ = rep.WriteSummary(&b)
	for _, it := range rep.Items {
		for _, s := range []string{it.Name, it.Reason, it.Retry, it.Command} {
			if packages.Safe(s) != s {
				t.Errorf("unsafe item text %q", s)
			}
		}
	}
	if bytes.ContainsAny(b.Bytes(), "\x1b\x07") {
		t.Errorf("control characters printed:\n%q", b.String())
	}
}

// A test binary that gives no Runner starts nothing: the default refuses.
func TestNoRunnerInTestsStartsNothing(t *testing.T) {
	w := debianWorld(t)
	w.host.Runner = nil
	w.host.Sudo = nil
	p := w.prepare(names("jq"), Options{})
	if len(p.Steps()) != 0 {
		t.Fatalf("steps %q", argvs(p))
	}
	it := itemOf(t, p.Items(), "jq")
	if it.Outcome != Failed || !strings.Contains(it.Reason, "no Runner") {
		t.Errorf("%+v", it)
	}
	var r refuseRunner
	if _, err := r.Attach(proc.Spec{Path: "/usr/bin/apt-get"}); !errors.Is(err, errNoRunner) {
		t.Error(err)
	}
}

// dnf and pacman: the yes flags only with --accept-repo-keys; unattended
// without it nothing starts.
func TestRepoKeyOptIn(t *testing.T) {
	for _, c := range []struct {
		m    platform.Machine
		info platform.ManagerInfo
		yes  string
	}{{fedora, dnfInfo, "-y"}, {arch, pacmanInfo, "--noconfirm"}} {
		w := newWorld(t, c.m, []platform.ManagerInfo{c.info})
		w.m.known[key(c.info.Manager, "jq")] = true
		w.m.noPassword = true
		without := w.prepare(names("jq"), Options{PlanOnly: true}).Steps()
		if slices.Contains(without[1].Argv, c.yes) || !slices.Contains(without[1].Notes, manager.NoteRepoKeysAsk) {
			t.Errorf("%s without the flag: %q", c.info.Manager, without[1].Argv)
		}
		with := w.prepare(names("jq"), Options{AcceptRepoKeys: true, PlanOnly: true}).Steps()
		if !slices.Contains(with[1].Argv, c.yes) {
			t.Errorf("%s with the flag: %q", c.info.Manager, with[1].Argv)
		}
		p := w.prepare(names("jq"), Options{Unattended: true})
		rep := w.run(p)
		it := itemOf(t, rep.Items, "jq")
		if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "--accept-repo-keys") || len(w.m.attachs) != 0 {
			t.Errorf("%s unattended: %+v ran %q", c.info.Manager, it, attached(w.m))
		}
		p = w.prepare(names("jq"), Options{Unattended: true, AcceptRepoKeys: true})
		if got := argvs(p); len(got) != 2 || !strings.HasPrefix(got[0], "/usr/bin/sudo -n -- ") {
			t.Errorf("%s unattended with the flag: %q", c.info.Manager, got)
		}
	}
}

// --refresh: a listed apt-get update first; the preflight waits for it.
func TestRefresh(t *testing.T) {
	w := debianWorld(t)
	w.m.lists = false
	p := w.prepare(names("jq"), Options{})
	if len(p.Steps()) != 0 || !strings.Contains(itemOf(t, p.Items(), "jq").Reason, "--refresh") {
		t.Fatalf("without lists: %q %+v", argvs(p), p.Items())
	}
	p.Close()
	p = w.prepare(names("jq"), Options{Refresh: true})
	want := []string{"/usr/bin/sudo -v", "/usr/bin/sudo -- /usr/bin/apt-get update", "/usr/bin/sudo -- /usr/bin/apt-get install --no-remove -y -- jq", "/usr/bin/sudo -k"}
	if got := argvs(p); !slices.Equal(got, want) {
		t.Fatalf("steps %q", got)
	}
	rep := w.run(p)
	if itemOf(t, rep.Items, "jq").Outcome != Installed {
		t.Errorf("%+v", rep.Items)
	}
	// Without an apt install --refresh adds nothing.
	w2 := debianWorld(t, brewLinux)
	w2.m.installed[key(pkgid.Apt, "jq")] = true
	p = w2.prepare(names("jq", "ripgrep"), Options{Refresh: true, PlanOnly: true})
	w2.m.installed[key(pkgid.Apt, "ripgrep")] = true
	p = w2.prepare(names("jq", "ripgrep"), Options{Refresh: true})
	if len(p.Steps()) != 0 {
		t.Errorf("steps %q", argvs(p))
	}
}

// --print lines quote for the shell; what is not plain is never pasted raw.
func TestPrintLineQuoting(t *testing.T) {
	if got := posixLine([]string{"HOMEBREW_NO_ASK=1"}, []string{"/usr/bin/sudo", "--", "/usr/bin/apt-get", "install", "--", "g++x", "a b", "it's"}); got != `HOMEBREW_NO_ASK=1 /usr/bin/sudo -- /usr/bin/apt-get install -- g++x 'a b' 'it'\''s'` {
		t.Errorf("posix: %s", got)
	}
	if got := powershellLine(nil, []string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-File", `C:\Users\Ana O'Neil\scoop.ps1`, "install", "main/git"}); got != `& 'C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe' -NoProfile -File 'C:\Users\Ana O''Neil\scoop.ps1' install main/git` {
		t.Errorf("powershell: %s", got)
	}
	if got := displayArg("a\x1bb"); got != `"a\x1bb"` {
		t.Errorf("display %s", got)
	}
}

// --via (Request.Via): only that manager, no fallback; present by another
// manager still counts.
func TestVia(t *testing.T) {
	w := debianWorld(t, brewLinux)
	req := packages.Request{Names: []string{"jq"}, Via: pkgid.Brew}
	if got := argvs(w.prepare(req, Options{PlanOnly: true})); !slices.Equal(got, []string{"/home/linuxbrew/.linuxbrew/bin/brew install --formula jq"}) {
		t.Errorf("steps %q", got)
	}
	// A manager without a source: blocked, no fallback.
	p := w.prepare(packages.Request{Names: []string{"jq"}, Via: pkgid.Flatpak}, Options{PlanOnly: true})
	if len(p.Steps()) != 0 || itemOf(t, p.Items(), "jq").Outcome != NeedsPerson {
		t.Errorf("steps %q items %+v", argvs(p), p.Items())
	}
	// Installed by apt: present, so brew's source was not exercised.
	w.m.installed[key(pkgid.Apt, "jq")] = true
	p = w.prepare(req, Options{})
	if it := itemOf(t, p.Items(), "jq"); it.Outcome != Already || !strings.Contains(it.Reason, "apt") {
		t.Errorf("%+v", it)
	}
	p.Close()
	// The retry repeats --via.
	w.m.queryErr[key(pkgid.Brew, "jq")] = errors.New("broken")
	if it := itemOf(t, w.prepare(req, Options{}).Items(), "jq"); it.Retry != "envmgr packages install --via brew jq" {
		t.Errorf("retry %q", it.Retry)
	}
}
