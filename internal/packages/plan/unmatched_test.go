package plan

import (
	"bytes"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

const dnfUnmatched = "the catalog has no dnf entry for this machine (its dnf entries are limited by distro version)"

func rhelLike(id, version string, like ...string) platform.Machine {
	return platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: id, IDLike: like, VersionID: version}}
}

func dnfManagers() []platform.ManagerInfo {
	return []platform.ManagerInfo{
		{Manager: pkgid.Apt, Why: "apt is used on Debian or Ubuntu based distributions only"},
		usableInfo(pkgid.Dnf, "/usr/bin/dnf"),
		{Manager: pkgid.Pacman, Why: "pacman is used on Arch based distributions only"},
		missingInfo(pkgid.Brew, "https://brew.sh"),
		missingInfo(pkgid.Nix, "https://nixos.org/download/"),
		missingInfo(pkgid.Flatpak, "https://flathub.org/setup"),
	}
}

var fedoraOnly = []catalog.Source{{ID: "tool", When: catalog.When{MinVersion: map[string]string{"fedora": "1"}}}}

// TestUnmatchedUsableManagerIsNamed: dnf is usable, but every dnf entry is
// limited to Fedora; the reason says so before the alternatives.
func TestUnmatchedUsableManagerIsNamed(t *testing.T) {
	c := pkgs(
		catalog.Package{Name: "tool", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: fedoraOnly, pkgid.Nix: {{ID: "tool"}}}},
		catalog.Package{Name: "dnfonly", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: fedoraOnly}},
		catalog.Package{Name: "noted", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: fedoraOnly},
			Manual: []catalog.Manual{{Note: "See the site.", URL: "https://example.org/x"}}},
	)
	for _, m := range []platform.Machine{
		rhelLike("rhel", "9.6", "fedora"),
		rhelLike("rocky", "9.5", "rhel", "centos", "fedora"),
		rhelLike("nobara", "41", "rhel", "centos", "fedora"),
		rhelLike("fedora", ""), // no VERSION_ID
	} {
		in := Input{Catalog: c, Items: names("tool", "dnfonly", "noted"), Machine: m, Managers: dnfManagers()}
		p := mustBuild(t, in)
		e := entry(t, p, "tool")
		if e.Status != Blocked || e.Reason != dnfUnmatched+"; needs nix, which is not installed" || e.HowTo != "https://nixos.org/download/" {
			t.Errorf("%s tool: %s %q %q", m.Distro.ID, e.Status, e.Reason, e.HowTo)
		}
		if e := entry(t, p, "dnfonly"); e.Status != Manual || e.Reason != dnfUnmatched {
			t.Errorf("%s dnfonly: %s %q", m.Distro.ID, e.Status, e.Reason)
		}
		e = entry(t, p, "noted")
		if e.Status != Manual || e.Reason != dnfUnmatched+"; "+ReasonNotRun || len(e.Manual) != 1 {
			t.Errorf("%s noted: %s %q", m.Distro.ID, e.Status, e.Reason)
		}
		var buf bytes.Buffer
		if err := RenderText(&buf, p); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), dnfUnmatched+"; not run by envmgr: See the site. https://example.org/x") {
			t.Errorf("%s: rendered:\n%s", m.Distro.ID, buf.String())
		}
	}
	// On Fedora with a version the entry applies: installed, no such reason.
	in := Input{Catalog: c, Items: names("tool"), Machine: rhelLike("fedora", "43"), Managers: dnfManagers()}
	if e := entry(t, mustBuild(t, in), "tool"); e.Status != Install || e.Manager != pkgid.Dnf {
		t.Errorf("fedora 43: %+v", e)
	}
}

func TestUnmatchedNamesTheConditions(t *testing.T) {
	c := pkgs(catalog.Package{Name: "tool", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: {
		{ID: "tool", When: catalog.When{Arch: []string{"arm64"}}},
		{ID: "tool", When: catalog.When{Distro: []string{"fedora"}, OS: []string{"linux"}}},
	}}})
	in := Input{Catalog: c, Items: names("tool"), Machine: rhelLike("rocky", "9", "rhel", "centos"), Managers: dnfManagers()}
	e := entry(t, mustBuild(t, in), "tool")
	if e.Reason != "the catalog has no dnf entry for this machine (its dnf entries are limited by arch, distro)" {
		t.Errorf("%q", e.Reason)
	}
}

// TestUnmatchedOnlyForUsableCandidates: nothing is claimed for a manager
// that is not usable, not a candidate, mapped by the file, or whose entry
// does apply.
func TestUnmatchedOnlyForUsableCandidates(t *testing.T) {
	c := pkgs(catalog.Package{Name: "tool", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: fedoraOnly, pkgid.Nix: {{ID: "tool"}}}})
	rhel := rhelLike("rhel", "9.6", "fedora")

	// dnf not usable (not found): the old reason.
	mgrs := dnfManagers()
	mgrs[1] = platform.ManagerInfo{Manager: pkgid.Dnf, Why: "/usr/bin/dnf not found"}
	in := Input{Catalog: c, Items: names("tool"), Machine: rhel, Managers: mgrs}
	if e := entry(t, mustBuild(t, in), "tool"); strings.Contains(e.Reason, "catalog has no") {
		t.Errorf("unusable dnf: %q", e.Reason)
	}

	// A mapping for dnf replaces the catalog entry: it is used.
	it := pkgfile.Item{Name: "tool", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Dnf: {ID: "tool-mine"}}}
	in = Input{File: privateFile(nil, it), Items: []pkgfile.Item{it}, Catalog: c, Machine: rhel, Managers: dnfManagers()}
	if e := entry(t, mustBuild(t, in), "tool"); e.Status != Install || e.ID != "tool-mine" {
		t.Errorf("dnf mapping: %+v", e)
	}
	// A mapping for another manager that cannot be used: dnf is still named.
	it = pkgfile.Item{Name: "tool", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "tool"}}}
	in.File, in.Items = privateFile(nil, it), []pkgfile.Item{it}
	if e := entry(t, mustBuild(t, in), "tool"); e.Status != Blocked || !strings.HasPrefix(e.Reason, dnfUnmatched+"; ") || !strings.Contains(e.Reason, "apt cannot be used here") {
		t.Errorf("apt mapping: %q", e.Reason)
	}

	// via nix: dnf is not a candidate, so it is not named.
	it = pkgfile.Item{Name: "tool", Via: pkgid.Nix}
	in.File, in.Items = privateFile(nil, it), []pkgfile.Item{it}
	if e := entry(t, mustBuild(t, in), "tool"); strings.Contains(e.Reason, "dnf") {
		t.Errorf("via nix: %q", e.Reason)
	}
	// via dnf: the via reason says why.
	it = pkgfile.Item{Name: "tool", Via: pkgid.Dnf, Line: 4}
	in.File, in.Items = privateFile(nil, it), []pkgfile.Item{it}
	if e := entry(t, mustBuild(t, in), "tool"); e.Status != Blocked || e.Reason != "the file says via dnf, but "+dnfUnmatched {
		t.Errorf("via dnf: %q", e.Reason)
	}

	// A manager not listed for this OS is never named.
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	in = Input{Catalog: c, Items: names("tool"), Machine: mac, Managers: []platform.ManagerInfo{missingInfo(pkgid.Brew, "https://brew.sh")}}
	if e := entry(t, mustBuild(t, in), "tool"); strings.Contains(e.Reason, "dnf") {
		t.Errorf("darwin: %q", e.Reason)
	}
}

// TestUnmatchedBuiltin reproduces the report: the built-in catalog on
// RHEL-family machines and on Fedora without VERSION_ID.
func TestUnmatchedBuiltin(t *testing.T) {
	c := catalog.Builtin()
	gitPkg, ok := c.Packages["git"]
	if !ok || len(gitPkg.Sources[pkgid.Dnf]) == 0 {
		t.Skip("the built-in catalog has no dnf source for git")
	}
	for _, m := range []platform.Machine{
		rhelLike("rhel", "9.6", "fedora"),
		rhelLike("rocky", "9.5", "rhel", "centos", "fedora"),
		rhelLike("nobara", "41", "rhel", "centos", "fedora"),
		rhelLike("fedora", ""),
	} {
		p := mustBuild(t, Input{Catalog: c, Items: names("git"), Machine: m, Managers: dnfManagers()})
		e := entry(t, p, "git")
		if e.Status != Blocked || !strings.HasPrefix(e.Reason, "the catalog has no dnf entry for this machine") || !strings.Contains(e.Reason, "needs ") {
			t.Errorf("%s: %s %q", m.Distro.ID, e.Status, e.Reason)
		}
	}
}

// TestUnmatchedKeepsTheID: only reasons change, never actions.
func TestUnmatchedKeepsTheID(t *testing.T) {
	c := pkgs(
		catalog.Package{Name: "tool", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: fedoraOnly}},
		catalog.Package{Name: "ok", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Dnf: {{ID: "ok"}}}},
	)
	rhel := rhelLike("rhel", "9.6", "fedora")
	with := mustBuild(t, Input{Catalog: c, Items: names("tool", "ok"), Machine: rhel, Managers: dnfManagers()})
	without := mustBuild(t, Input{Catalog: c, Items: names("ok"), Machine: rhel, Managers: dnfManagers()})
	if with.ID() != without.ID() {
		t.Error("a reason changed the plan id")
	}
}
