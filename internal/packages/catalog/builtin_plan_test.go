package catalog_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// machineFixture is one of internal/platform's machine fixtures: the machine
// and what platform.DetectManagers reported for it.
type machineFixture struct {
	name     string
	machine  platform.Machine
	managers []platform.ManagerInfo
}

func loadMachines(t *testing.T) map[string]machineFixture {
	t.Helper()
	dir := filepath.Join("..", "..", "platform", "testdata", "machines")
	paths, err := filepath.Glob(filepath.Join(dir, "*.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) < 20 {
		t.Fatalf("found %d machine fixtures in %s", len(paths), dir)
	}
	out := map[string]machineFixture{}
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
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&g); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		name := strings.TrimSuffix(filepath.Base(p), ".golden.json")
		out[name] = machineFixture{
			name:     name,
			machine:  platform.Machine{OS: g.OS, Arch: g.Arch, Distro: g.Distro, WSL: g.WSL},
			managers: g.Managers,
		}
	}
	return out
}

// planBuiltin plans every built-in package for fx with the real planner and
// manager drivers, simulated (nothing is looked up on this machine).
func planBuiltin(t *testing.T, c *catalog.Catalog, fx machineFixture) plan.Plan {
	t.Helper()
	var names []string
	for n := range c.Packages {
		names = append(names, n)
	}
	sort.Strings(names)
	items := make([]pkgfile.Item, len(names))
	for i, n := range names {
		items[i] = pkgfile.Item{Name: n}
	}
	p, err := plan.Build(plan.Input{
		Items:     items,
		Catalog:   c,
		Machine:   fx.machine,
		Managers:  fx.managers,
		Drivers:   manager.Config{SystemRoot: `C:\Windows`},
		Simulated: true,
	})
	if err != nil {
		t.Fatalf("%s: plan.Build: %v", fx.name, err)
	}
	if len(p.Entries) != len(names) {
		t.Fatalf("%s: %d entries for %d packages", fx.name, len(p.Entries), len(names))
	}
	return p
}

// TestBuiltinPlansOnEveryMachine runs the planner and every manager driver
// over the whole built-in catalog for each machine fixture: no error, no
// unknown name, and every install has a command whose id passes CheckID.
func TestBuiltinPlansOnEveryMachine(t *testing.T) {
	c := catalog.Builtin()
	for _, fx := range loadMachines(t) {
		p := planBuiltin(t, c, fx)
		installs := 0
		for _, e := range p.Entries {
			switch e.Status {
			case plan.Unknown, plan.Skipped:
				t.Errorf("%s: %s is %s: %s", fx.name, e.Name, e.Status, e.Reason)
			case plan.Install:
				installs++
				if e.Action == nil || e.Action.Kind != plan.ActionCommand || e.Action.Command == nil || e.Action.Command.Path == "" {
					t.Errorf("%s: %s: install without a command: %+v", fx.name, e.Name, e.Action)
					continue
				}
				if err := pkgid.CheckID(e.Manager, e.ID); err != nil {
					t.Errorf("%s: %s: %v", fx.name, e.Name, err)
				}
				if e.Source != plan.SourceCatalog {
					t.Errorf("%s: %s: source %q", fx.name, e.Name, e.Source)
				}
			}
		}
		usable := false
		for _, m := range fx.managers {
			// The built-in catalog has no flatpak ids (none confirmed), and its
			// dnf ids are for Fedora only (TestBuiltinRHELNeverUsesDnf).
			fedoraOnly := m.Manager == pkgid.Dnf && fx.machine.Distro.ID != "fedora"
			usable = usable || (m.Usable && m.Manager != pkgid.Flatpak && !fedoraOnly)
		}
		if usable && installs == 0 {
			t.Errorf("%s: a manager is usable but nothing would be installed", fx.name)
		}
	}
}

// TestBuiltinPlansRepresentative pins what the built-in catalog plans on a
// few machines (section 5 of the phase 4 plan).
func TestBuiltinPlansRepresentative(t *testing.T) {
	c := catalog.Builtin()
	machines := loadMachines(t)
	type want struct {
		machine, pkg string
		status       plan.Status
		mgr          pkgid.Manager
		id, bucket   string
	}
	cases := []want{
		{"debian-13", "bat", plan.Install, pkgid.Apt, "bat", ""},
		{"debian-13", "firefox", plan.Install, pkgid.Apt, "firefox-esr", ""},
		{"debian-13", "go", plan.Install, pkgid.Apt, "golang-go", ""},
		{"ubuntu-26.04", "firefox", plan.Install, pkgid.Apt, "firefox", ""},
		{"ubuntu-26.04", "fd", plan.Install, pkgid.Apt, "fd-find", ""},
		{"mint-22", "firefox", plan.Install, pkgid.Apt, "firefox", ""},
		{"fedora-43", "gopass", plan.Install, pkgid.Dnf, "gopass", ""},
		{"fedora-43", "wget", plan.Install, pkgid.Dnf, "wget2-wget", ""},
		{"arch", "gh", plan.Install, pkgid.Pacman, "github-cli", ""},
		{"macos-arm64", "firefox", plan.Install, pkgid.BrewCask, "firefox", ""},
		{"macos-arm64", "node", plan.Install, pkgid.Brew, "node", ""},
		{"windows-winget", "git", plan.Install, pkgid.Winget, "Git.Git", ""},
		{"windows-winget", "node", plan.Install, pkgid.Winget, "OpenJS.NodeJS.LTS", ""},
		{"windows-choco", "age", plan.Install, pkgid.Choco, "age.portable", ""},
		{"windows-scoop", "nushell", plan.Install, pkgid.Scoop, "nu", "main"},
	}
	plans := map[string]plan.Plan{}
	get := func(machine, pkg string) plan.Entry {
		fx, ok := machines[machine]
		if !ok {
			t.Fatalf("no machine fixture %s", machine)
		}
		p, ok := plans[machine]
		if !ok {
			p = planBuiltin(t, c, fx)
			plans[machine] = p
		}
		for _, e := range p.Entries {
			if e.Name == pkg {
				return e
			}
		}
		t.Fatalf("%s: no entry %s", machine, pkg)
		return plan.Entry{}
	}
	for _, w := range cases {
		e := get(w.machine, w.pkg)
		if e.Status != w.status || e.Manager != w.mgr || e.ID != w.id || e.Bucket != w.bucket {
			t.Errorf("%s %s: got %s %s %s/%s (%s), want %s %s %s/%s", w.machine, w.pkg, e.Status, e.Manager, e.Bucket, e.ID, e.Reason, w.status, w.mgr, w.bucket, w.id)
		}
	}

	// gopass: never apt; the setup docs on Debian and Ubuntu; RHEL is not
	// Fedora.
	for _, m := range []string{"debian-13", "ubuntu-26.04", "mint-22", "wsl2-ubuntu"} {
		e := get(m, "gopass")
		if e.Manager == pkgid.Apt {
			t.Errorf("%s: gopass planned with apt", m)
		}
		if e.Status == plan.Manual && (len(e.Manual) != 1 || e.Manual[0].URL != "https://www.gopass.pw/docs/setup") {
			t.Errorf("%s: gopass manual notes %+v", m, e.Manual)
		}
	}
	if e := get("rhel-9", "gopass"); e.Manager == pkgid.Dnf {
		t.Errorf("rhel-9: gopass planned with dnf")
	}
	// gnupg has no source anywhere: a manual note.
	for _, m := range []string{"debian-13", "windows-all", "macos-arm64"} {
		if e := get(m, "gnupg"); e.Status != plan.Manual || len(e.Manual) != 1 {
			t.Errorf("%s: gnupg %s %+v", m, e.Status, e.Manual)
		}
	}
	// bat on Debian is looked for as batcat: a simulated plan does not look,
	// so check the catalog the planner reads.
	if b := c.Packages["bat"].Sources[pkgid.Apt][0].Binaries; len(b) != 1 || b[0] != "batcat" {
		t.Errorf("bat apt binaries %v", b)
	}
}

// TestBuiltinRHELNeverUsesDnf: on RHEL-family machines (fedora only in
// ID_LIKE) the built-in catalog plans no dnf command; what it plans instead
// comes from nix or brew when one is usable, else a blocked or manual entry
// that never names dnf as the way out.
func TestBuiltinRHELNeverUsesDnf(t *testing.T) {
	c := catalog.Builtin()
	rhel := loadMachines(t)["rhel-9"]
	if rhel.machine.Distro.ID != "rhel" {
		t.Fatalf("rhel-9 fixture: %+v", rhel.machine.Distro)
	}
	withNix := rhel
	withNix.name = "rhel-9 with nix"
	withNix.managers = nil
	for _, m := range rhel.managers {
		if m.Manager == pkgid.Nix {
			m = platform.ManagerInfo{Manager: pkgid.Nix, Path: "/nix/var/nix/profiles/default/bin/nix", Usable: true}
		}
		withNix.managers = append(withNix.managers, m)
	}
	rocky := rhel
	rocky.name = "rocky-9"
	rocky.machine.Distro = platform.Distro{ID: "rocky", IDLike: []string{"rhel", "centos", "fedora"}, VersionID: "9.5"}
	for _, fx := range []machineFixture{rhel, rocky, withNix} {
		counts := map[string]int{}
		for _, e := range planBuiltin(t, c, fx).Entries {
			counts[string(e.Status)+" "+string(e.Manager)]++
			if e.Manager == pkgid.Dnf {
				t.Errorf("%s: %s planned with dnf (%s)", fx.name, e.Name, e.Status)
			}
			if strings.Contains(e.HowTo, "dnf") {
				t.Errorf("%s: %s: how-to names dnf: %s", fx.name, e.Name, e.HowTo)
			}
			if e.Status == plan.Install && e.Manager != pkgid.Nix {
				t.Errorf("%s: %s installs with %s", fx.name, e.Name, e.Manager)
			}
			t.Logf("%s: %-8s %-8s %s %s | %s | %s", fx.name, e.Name, e.Status, e.Manager, e.ID, e.Reason, e.HowTo)
		}
		t.Logf("%s: %v", fx.name, counts)
	}
}
