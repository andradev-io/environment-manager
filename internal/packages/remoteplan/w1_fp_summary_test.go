package remoteplan

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Follow-up fp of work package F-2: the summaries the planner builds and the
// hub's ValidateReport agree, and a present item names the manager that
// found it.

const fpRequestID = "0123456789abcdef0123456789abcdef"

// Pretend machines and managers of the shapes below.
var (
	macMachine = platform.Machine{OS: "darwin", Arch: "arm64"}
	caskInfo   = platform.ManagerInfo{Manager: pkgid.BrewCask, Path: "/opt/homebrew/bin/brew", Usable: true}
	macBrew    = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true}
	scoopInfo  = platform.ManagerInfo{Manager: pkgid.Scoop, Path: `C:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`, Usable: true, Buckets: []string{"extras", "main"}}
	linuxBrew  = platform.ManagerInfo{Manager: pkgid.Brew, Path: "/home/linuxbrew/.linuxbrew/bin/brew", Usable: true}
)

// shape is one summary the planner built, by what it shows.
type shape struct {
	name string
	pl   pkgrequest.Plan
}

// summaryShapes plans every shape of summary the planner builds: through the
// engine on pretend machines (Debian, Windows, macOS), and from made-up
// prepared plans for decided items the pretend machines cannot reach.
func summaryShapes(t *testing.T) []shape {
	t.Helper()
	var out []shape
	add := func(name string, pl pkgrequest.Plan) { out = append(out, shape{name, pl}) }

	// Debian: an apt install through sudo, a present item found by apt (its
	// chosen source), one apt cannot tell, one found by its binary, manual,
	// blocked, skipped and unknown entries.
	w := debianWorld(t)
	w.m.installed[key(pkgid.Apt, "git")] = true
	w.m.failing[key(pkgid.Apt, "curl")] = true
	w.bins["/usr/bin/tmux"] = true
	w.writeFile("version: 1\ngroups:\n  base:\n    - jq\n    - git\n    - curl\n    - tmux\n    - gnupg\n" +
		"    - ripgrep: {via: choco}\n    - zsh: {os: [darwin]}\n    - notapkg\n")
	add("debian, every status", w.plan(groups("base")))

	// Debian with apt and brew: jq installed with brew only (present, with
	// no source), ripgrep installed with apt.
	w = newWorld(t, debian, aptInfo, linuxBrew)
	w.m.known["jq"], w.m.known["ripgrep"] = true, true
	w.m.installed[key(pkgid.Brew, "jq")] = true
	w.m.installed[key(pkgid.Apt, "ripgrep")] = true
	add("debian, present by another manager", w.plan(names("jq", "ripgrep")))

	// Zero-step plans: all present or skipped, one for a person, one failed.
	w = debianWorld(t)
	w.m.installed[key(pkgid.Apt, "jq")] = true
	w.writeFile("version: 1\ngroups:\n  base:\n    - jq\n    - zsh: {os: [darwin]}\n")
	add("zero steps, nothing to install", w.plan(groups("base")))
	w = debianWorld(t)
	w.m.installed[key(pkgid.Apt, "jq")] = true
	add("zero steps, needs a person", w.plan(names("jq", "gnupg")))
	w = debianWorld(t)
	w.m.failing[key(pkgid.Apt, "jq")] = true
	add("zero steps, failed", w.plan(names("jq", "gnupg")))
	w = debianWorld(t)
	w.sudo = install.Sudo{Why: "sudo is not installed"}
	add("zero steps, root without sudo", w.plan(names("jq")))

	// Windows: choco for a person, winget beside it, scoop with its bucket.
	add("windows, choco for a person", newWorld(t, winMachine, chocoInfo).plan(names("jq")))
	w = newWorld(t, winMachine, wingetInfo, chocoInfo)
	w.writeFile("version: 1\ngroups:\n  tools:\n    - git\n    - jq: {via: choco}\n")
	add("windows, winget and choco", w.plan(groups("tools")))
	add("windows, a scoop install with a bucket", newWorld(t, winMachine, scoopInfo).plan(names("bat")))

	// macOS: a brew-cask install.
	add("macos, a brew-cask install", newWorld(t, macMachine, macBrew, caskInfo).plan(names("firefox")))

	// Decided items with a source the pretend machines do not reach.
	scoopFd := plan.Entry{Name: "fd", Status: plan.Install, Manager: pkgid.Scoop, ID: "fd", Bucket: "extras"}
	cask := plan.Entry{Name: "firefox", Status: plan.Install, Manager: pkgid.BrewCask, ID: "firefox"}
	winget := plan.Entry{Name: "git", Status: plan.Install, Manager: pkgid.Winget, ID: "Git.Git"}
	for name, items := range map[string][]install.Item{
		"decided, scoop for a person and others failed": {
			{Name: "fd", Outcome: install.NeedsPerson}, {Name: "firefox", Outcome: install.Failed}, {Name: "git", Outcome: install.Skipped}},
		"decided, each present by its own manager": {
			{Name: "fd", Outcome: install.Already, Reason: "installed with scoop"},
			{Name: "firefox", Outcome: install.Already, Reason: "installed with brew-cask"},
			{Name: "git", Outcome: install.Already, Reason: "installed with winget"}},
		"decided, each present by another manager": {
			{Name: "fd", Outcome: install.Already, Reason: "installed with winget"},
			{Name: "firefox", Outcome: install.Already, Reason: "installed with brew"},
			{Name: "git", Outcome: install.Already, Reason: "found it"}},
	} {
		pl, err := summarize(&fakePrepared{id: someID, plan: plan.Plan{Machine: winMachine, Entries: []plan.Entry{scoopFd, cask, winget}}, items: items})
		if err != nil {
			t.Fatalf("%s: %s", name, describe(err))
		}
		add(name, pl)
	}
	// An install step with a bucket beside a decided one.
	pl, err := summarize(&fakePrepared{id: someID,
		plan:  plan.Plan{Machine: winMachine, Entries: []plan.Entry{scoopFd, cask}},
		steps: []install.Step{{Kind: install.StepInstall, Entry: scoopFd}, {Kind: install.StepInstall, Entry: cask}},
	})
	if err != nil {
		t.Fatalf("made-up scoop and cask steps: %s", describe(err))
	}
	add("made-up scoop and brew-cask steps", pl)
	return out
}

// Every summary the planner builds is a plan the hub accepts: each shape,
// as an awaiting_approval report with its plan, passes
// pkgrequest.ValidateReport, and a zero-step plan also in the state the
// agent decides it with.
func TestEverySummaryShapePassesValidateReport(t *testing.T) {
	statuses := map[string]bool{}
	sources := map[string]bool{}
	for _, s := range summaryShapes(t) {
		pl := s.pl
		r := pkgrequest.Report{RequestID: fpRequestID, Rev: 2, State: pkgrequest.StateAwaitingApproval, Plan: &pl}
		if err := pkgrequest.ValidateReport(r, nil); err != nil {
			t.Errorf("%s: the hub refuses the summary: %v (items %+v)", s.name, err, pl.Items)
		}
		if state, reason, ok := pl.ZeroStepDecision(); ok {
			d := pkgrequest.Report{RequestID: fpRequestID, Rev: 2, State: state, Reason: reason, Plan: &pl}
			if err := pkgrequest.ValidateReport(d, nil); err != nil {
				t.Errorf("%s: the hub refuses the decided report %s %s: %v", s.name, state, reason, err)
			}
		}
		for _, it := range pl.Items {
			if err := checkItem(it); err != nil {
				t.Errorf("%s: %s: the planner's own check refuses it", s.name, it.Name)
			}
			statuses[it.Status] = true
			if it.Manager != "" {
				sources[it.Status+" "+it.Manager+bucketMark(it)] = true
			}
		}
	}
	// The shapes cover what the task names.
	for _, st := range pkgrequest.PlanStatuses {
		if !statuses[st] {
			t.Errorf("no shape has a %s item", st)
		}
	}
	for _, want := range []string{
		"install apt", "present apt", "failed apt", "needs_person choco", "needs_person apt",
		"install winget", "install scoop+bucket", "install brew-cask",
		"needs_person scoop+bucket", "present scoop+bucket", "present brew-cask", "skipped winget",
	} {
		if !sources[want] {
			t.Errorf("no shape has a %q item (have %v)", want, keysOf(sources))
		}
	}
}

func bucketMark(it pkgrequest.PlanItem) string {
	if it.Bucket != "" {
		return "+bucket"
	}
	return ""
}

func keysOf(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// The scoop and brew-cask shapes, pinned: scoop names its bucket, a
// brew-cask install names brew-cask, and neither runs through sudo.
func TestSummaryOfScoopAndCaskInstalls(t *testing.T) {
	w := newWorld(t, winMachine, scoopInfo)
	pl := w.plan(names("bat"))
	if it := itemOf(t, pl, "bat"); it != (pkgrequest.PlanItem{Name: "bat", Status: pkgrequest.StatusInstall, Manager: "scoop", ID: "bat", Bucket: "main"}) {
		t.Errorf("bat %+v", it)
	}
	if pl.Steps != (pkgrequest.PlanSteps{Install: 1}) {
		t.Errorf("scoop steps %+v", pl.Steps)
	}
	w = newWorld(t, macMachine, macBrew, caskInfo)
	pl = w.plan(names("firefox"))
	if it := itemOf(t, pl, "firefox"); it != (pkgrequest.PlanItem{Name: "firefox", Status: pkgrequest.StatusInstall, Manager: "brew-cask", ID: "firefox"}) {
		t.Errorf("firefox %+v", it)
	}
	if pl.Steps != (pkgrequest.PlanSteps{Install: 1}) {
		t.Errorf("brew-cask steps %+v", pl.Steps)
	}
	if n := w.m.attachCount(); n != 0 {
		t.Fatalf("planning started %d programs", n)
	}
}

// A present item names the manager that found it: on Debian with apt and
// brew, jq chosen from apt but installed with brew is present with no
// source (the summary cannot say which brew id found it); installed with
// apt it is present with apt's source. The engine's own reason text, which
// the planner reads, is pinned on the same machine.
func TestPresentItemNamesItsFinder(t *testing.T) {
	plan := func(installed ...string) (pkgrequest.Plan, *world) {
		w := newWorld(t, debian, aptInfo, linuxBrew)
		w.m.known["jq"] = true
		for _, k := range installed {
			w.m.installed[k] = true
		}
		return w.plan(names("jq")), w
	}
	pl, w := plan(key(pkgid.Brew, "jq"))
	if it := itemOf(t, pl, "jq"); it != (pkgrequest.PlanItem{Name: "jq", Status: pkgrequest.StatusPresent}) {
		t.Errorf("jq installed with brew only: %+v, want present with no source", it)
	}
	p := w.prepareAttended(names("jq"))
	if e := p.Plan().Entries[0]; e.Manager != pkgid.Apt {
		t.Fatalf("control: jq's chosen source is %s, want apt", e.Manager)
	}
	if it := p.Items(); len(it) != 1 || it[0].Outcome != install.Already || it[0].Reason != "installed with brew" {
		t.Fatalf("control: the engine's decision changed (%d items)", len(it))
	}
	_ = p.Close()

	pl, w = plan(key(pkgid.Apt, "jq"))
	if it := itemOf(t, pl, "jq"); it != (pkgrequest.PlanItem{Name: "jq", Status: pkgrequest.StatusPresent, Manager: "apt", ID: "jq"}) {
		t.Errorf("jq installed with apt: %+v, want present with apt's source", it)
	}
	p = w.prepareAttended(names("jq"))
	if it := p.Items(); len(it) != 1 || it[0].Reason != "installed with apt" {
		t.Fatal("control: the engine's step-1 reason changed")
	}
	_ = p.Close()

	pl, _ = plan(key(pkgid.Apt, "jq"), key(pkgid.Brew, "jq"))
	if it := itemOf(t, pl, "jq"); it.Manager != "apt" {
		t.Errorf("jq installed with both: %+v, want apt's source", it)
	}
}

// foundBy reads only the engine's "installed with <manager>" decision.
func TestFoundBy(t *testing.T) {
	for _, c := range []struct {
		it   install.Item
		want pkgid.Manager
	}{
		{install.Item{Outcome: install.Already, Reason: "installed with apt"}, pkgid.Apt},
		{install.Item{Outcome: install.Already, Reason: "installed with brew-cask"}, pkgid.BrewCask},
		{install.Item{Outcome: install.Already, Reason: "installed with zypper"}, ""},
		{install.Item{Outcome: install.Already, Reason: "installed with apt and more"}, ""},
		{install.Item{Outcome: install.Already, Reason: "found /usr/bin/jq"}, ""},
		{install.Item{Outcome: install.Already, Reason: "Installed with apt"}, ""},
		{install.Item{Outcome: install.NeedsPerson, Reason: "installed with apt"}, ""},
		{install.Item{Outcome: install.Already}, ""},
	} {
		if got := foundBy(c.it); got != c.want {
			t.Errorf("%q (%v): %q, want %q", c.it.Reason, c.it.Outcome, got, c.want)
		}
	}
}

// checkItem and ValidateReport agree on every plan item: whatever checkItem
// lets through, the hub accepts. The matrix crosses statuses, sources and
// sudo flags.
func TestCheckItemImpliesValidateReport(t *testing.T) {
	type src struct{ manager, id, bucket string }
	srcs := []src{
		{}, {"apt", "jq", ""}, {"apt", "", ""}, {"", "jq", ""}, {"", "", "main"},
		{"scoop", "fd", "main"}, {"scoop", "fd", ""}, {"scoop", "", "main"}, {"scoop", "fd", "../main"},
		{"apt", "jq", "main"}, {"winget", "Git.Git", ""}, {"winget", "Git.Git", "main"},
		{"brew-cask", "firefox", ""}, {"choco", "7zip", ""}, {"choco", "-y", ""}, {"zypper", "jq", ""},
		{"flatpak", "org.example.App", ""}, {"apt", strings.Repeat("a", 300), ""},
	}
	accepted := 0
	for _, status := range append(slices.Clone(pkgrequest.PlanStatuses), "manual") {
		for _, s := range srcs {
			for _, flags := range [][2]bool{{false, false}, {true, true}, {true, false}, {false, true}} {
				it := pkgrequest.PlanItem{Name: "pkg", Status: status, Manager: s.manager, ID: s.id, Bucket: s.bucket, Elevated: flags[0], Sudo: flags[1]}
				if checkItem(it) != nil {
					continue
				}
				accepted++
				pl := pkgrequest.Plan{PlanID: someID, Items: []pkgrequest.PlanItem{it}, Steps: fxStepsOf(it)}
				r := pkgrequest.Report{RequestID: fpRequestID, Rev: 2, State: pkgrequest.StateAwaitingApproval, Plan: &pl}
				if err := pkgrequest.ValidateReport(r, nil); err != nil {
					t.Errorf("checkItem accepts %+v, the hub refuses it: %v", it, err)
				}
			}
		}
	}
	if accepted == 0 {
		t.Fatal("control: checkItem accepted nothing")
	}
	// The other way round on the same matrix: the hub refuses what checkItem
	// refuses (checkItem is no looser, and no stricter but on length).
	for _, status := range pkgrequest.PlanStatuses {
		for _, s := range srcs {
			for _, flags := range [][2]bool{{false, false}, {true, true}, {true, false}, {false, true}} {
				it := pkgrequest.PlanItem{Name: "pkg", Status: status, Manager: s.manager, ID: s.id, Bucket: s.bucket, Elevated: flags[0], Sudo: flags[1]}
				pl := pkgrequest.Plan{PlanID: someID, Items: []pkgrequest.PlanItem{it}, Steps: fxStepsOf(it)}
				r := pkgrequest.Report{RequestID: fpRequestID, Rev: 2, State: pkgrequest.StateAwaitingApproval, Plan: &pl}
				hub := pkgrequest.ValidateReport(r, nil) == nil
				if mine := checkItem(it) == nil; mine != hub {
					t.Errorf("%+v: checkItem accepts %v, the hub %v", it, mine, hub)
				}
			}
		}
	}
}

// A made-up summary pins the decided-item rules on one plan.
func TestDecidedItemSources(t *testing.T) {
	scoopFd := plan.Entry{Name: "fd", Status: plan.Install, Manager: pkgid.Scoop, ID: "fd", Bucket: "extras"}
	manual := plan.Entry{Name: "gnupg", Status: plan.Manual}
	pl, err := summarize(&fakePrepared{id: someID, plan: plan.Plan{Machine: winMachine, Entries: []plan.Entry{scoopFd, manual}},
		items: []install.Item{{Name: "fd", Outcome: install.NeedsPerson}, {Name: "gnupg", Outcome: install.NeedsPerson}}})
	if err != nil {
		t.Fatalf("summarize: %s", describe(err))
	}
	want := []pkgrequest.PlanItem{
		{Name: "fd", Status: pkgrequest.StatusNeedsPerson, Manager: "scoop", ID: "fd", Bucket: "extras"},
		{Name: "gnupg", Status: pkgrequest.StatusNeedsPerson},
	}
	if !reflect.DeepEqual(pl.Items, want) {
		t.Fatalf("items %+v, want %+v", pl.Items, want)
	}
}

// fxStepsOf is the step count the hub expects for a one-item plan: one
// install step (and the sudo validate and drop steps when the item uses
// sudo) for an item to install, none for any other item.
func fxStepsOf(it pkgrequest.PlanItem) pkgrequest.PlanSteps {
	if it.Status != pkgrequest.StatusInstall {
		return pkgrequest.PlanSteps{}
	}
	return pkgrequest.PlanSteps{Install: 1, SudoValidate: it.Sudo, SudoDrop: it.Sudo}
}
