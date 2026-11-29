package plan

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

func ubuntuInput(c *catalog.Catalog, items ...pkgfile.Item) Input {
	return Input{Catalog: c, Items: items, Machine: ubuntu(), Managers: ubuntuManagers()}
}

func privateFile(prefer map[string][]string, items ...pkgfile.Item) *pkgfile.File {
	return &pkgfile.File{Version: 1, Effective: pkgfile.Private, Prefer: prefer, Groups: []pkgfile.Group{{Name: "g", Items: items}}}
}

var tool = catalog.Package{Name: "tool", Binaries: []string{"tool"}, Sources: map[pkgid.Manager][]catalog.Source{
	pkgid.Apt:     {{ID: "tool-apt"}},
	pkgid.Nix:     {{ID: "tool"}},
	pkgid.Flatpak: {{ID: "org.example.Tool"}},
	pkgid.Brew:    {{ID: "tool"}},
}}

// Step 1: item filters.
func TestStep1Filters(t *testing.T) {
	c := pkgs(tool)
	for _, tc := range []struct {
		it   pkgfile.Item
		want Status
		why  string
	}{
		{pkgfile.Item{Name: "tool", OS: []string{"darwin"}}, Skipped, "limited to darwin in the file"},
		{pkgfile.Item{Name: "tool", OS: []string{"linux", "darwin"}}, Install, ""},
		{pkgfile.Item{Name: "tool", Arch: []string{"arm64"}}, Skipped, "limited to arm64 in the file"},
		{pkgfile.Item{Name: "tool", Distro: []string{"debian"}}, Install, ""}, // ID_LIKE
		{pkgfile.Item{Name: "tool", Distro: []string{"ubuntu"}}, Install, ""}, // ID
		{pkgfile.Item{Name: "tool", Distro: []string{"fedora", "arch"}}, Skipped, "limited to distro fedora or arch in the file"},
		{pkgfile.Item{Name: "tool", OS: []string{"linux"}, Arch: []string{"amd64"}, Distro: []string{"ubuntu"}}, Install, ""},
	} {
		in := ubuntuInput(c, tc.it)
		in.File = privateFile(nil, tc.it)
		e := entry(t, mustBuild(t, in), "tool")
		if e.Status != tc.want || (tc.why != "" && e.Reason != tc.why) {
			t.Errorf("%+v: %s %q, want %s %q", tc.it, e.Status, e.Reason, tc.want, tc.why)
		}
	}
	// A distro filter never matches off Linux.
	in := Input{Catalog: c, Items: []pkgfile.Item{{Name: "tool", Distro: []string{"ubuntu"}}}, Machine: platform.Machine{OS: "darwin", Arch: "arm64"},
		Managers: []platform.ManagerInfo{usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew")}}
	in.File = privateFile(nil, in.Items...)
	if e := entry(t, mustBuild(t, in), "tool"); e.Status != Skipped {
		t.Errorf("distro on darwin: %s", e.Status)
	}
}

// Step 2: via, only that manager, no fallback.
func TestStep2Via(t *testing.T) {
	c := pkgs(tool, catalog.Package{Name: "app", Sources: map[pkgid.Manager][]catalog.Source{
		pkgid.Flatpak: {{ID: "org.example.App"}}, pkgid.BrewCask: {{ID: "app"}}}})
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	macMgrs := []platform.ManagerInfo{usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew"), usableInfo(pkgid.BrewCask, "/opt/homebrew/bin/brew"), missingInfo(pkgid.Nix, "https://nixos.org/download/")}

	// via apt on macOS: blocked, says apt cannot be used here and suggests os:.
	it := pkgfile.Item{Name: "tool", Via: pkgid.Apt}
	in := Input{File: privateFile(nil, it), Items: []pkgfile.Item{it}, Catalog: c, Machine: mac, Managers: macMgrs}
	e := entry(t, mustBuild(t, in), "tool")
	if e.Status != Blocked || !strings.Contains(e.Reason, "apt cannot be used on darwin") || !strings.Contains(e.Reason, "os:") {
		t.Errorf("via apt on darwin: %s %q", e.Status, e.Reason)
	}
	// With an os filter the hint is not repeated.
	it.OS = []string{"darwin"}
	in.Items, in.File = []pkgfile.Item{it}, privateFile(nil, it)
	if e := entry(t, mustBuild(t, in), "tool"); strings.Contains(e.Reason, "os:") {
		t.Errorf("hint with os filter: %q", e.Reason)
	}

	// via nix, nix missing: blocked, no fallback to brew.
	it = pkgfile.Item{Name: "tool", Via: pkgid.Nix}
	in.Items, in.File = []pkgfile.Item{it}, privateFile(nil, it)
	e = entry(t, mustBuild(t, in), "tool")
	if e.Status != Blocked || e.HowTo != "https://nixos.org/download/" || e.Action != nil {
		t.Errorf("via nix missing: %+v", e)
	}

	// via flatpak on Ubuntu where flatpak is usable: flatpak, though apt comes first.
	it = pkgfile.Item{Name: "tool", Via: pkgid.Flatpak}
	in = ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	e = entry(t, mustBuild(t, in), "tool")
	if e.Status != Install || e.Manager != pkgid.Flatpak {
		t.Errorf("via flatpak: %s %s", e.Status, e.Manager)
	}

	// via a manager the package has no source for: blocked.
	it = pkgfile.Item{Name: "app", Via: pkgid.Apt}
	in = ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	if e := entry(t, mustBuild(t, in), "app"); e.Status != Blocked || !strings.Contains(e.Reason, "no apt source") {
		t.Errorf("via apt without source: %s %q", e.Status, e.Reason)
	}

	// via a mapping uses the mapping.
	it = pkgfile.Item{Name: "tool", Via: pkgid.Apt, Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "tool-mine"}}}
	in = ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	if e := entry(t, mustBuild(t, in), "tool"); e.ID != "tool-mine" || e.Source != SourceFile {
		t.Errorf("via with mapping: %+v", e)
	}
	// via brew means brew only, not the cask.
	it = pkgfile.Item{Name: "app", Via: pkgid.Brew}
	in = Input{File: privateFile(nil, it), Items: []pkgfile.Item{it}, Catalog: c, Machine: mac, Managers: macMgrs}
	if e := entry(t, mustBuild(t, in), "app"); e.Status != Blocked {
		t.Errorf("via brew for a cask: %s %s", e.Status, e.Manager)
	}
}

// Step 3: file mappings come first, replace the catalog source of their
// manager only, and are ordered as step 4.
func TestStep3FileOverride(t *testing.T) {
	c := pkgs(tool)
	it := pkgfile.Item{Name: "tool", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Flatpak: {ID: "org.mine.Tool"}}}
	in := ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	e := entry(t, mustBuild(t, in), "tool")
	if e.Manager != pkgid.Flatpak || e.ID != "org.mine.Tool" || e.Source != SourceFile {
		t.Errorf("mapping first: %+v", e)
	}
	// Two mappings: candidate order (apt before flatpak).
	it.Map[pkgid.Apt] = pkgfile.Mapping{ID: "tool-mine"}
	in.File, in.Items = privateFile(nil, it), []pkgfile.Item{it}
	if e := entry(t, mustBuild(t, in), "tool"); e.Manager != pkgid.Apt || e.ID != "tool-mine" {
		t.Errorf("two mappings: %+v", e)
	}
	// A mapping for an unusable manager falls back to the catalog, but not to
	// the catalog source of the mapped manager.
	it = pkgfile.Item{Name: "tool", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Nix: {ID: "tool-mine"}}}
	in.File, in.Items = privateFile(nil, it), []pkgfile.Item{it}
	if e := entry(t, mustBuild(t, in), "tool"); e.Manager != pkgid.Apt || e.Source != SourceCatalog {
		t.Errorf("unusable mapping: %+v", e)
	}
	// A mapped name outside the catalog has no binaries unless given.
	it = pkgfile.Item{Name: "mine", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "mine"}}}
	in = ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	in.Presence = fakePresence{"mine": "/usr/bin/mine"}
	if e := entry(t, mustBuild(t, in), "mine"); e.Status != Install {
		t.Errorf("mapped name without binaries: %s", e.Status)
	}
	it.Binaries = []string{"mine"}
	in.Items, in.File = []pkgfile.Item{it}, privateFile(nil, it)
	if e := entry(t, mustBuild(t, in), "mine"); e.Status != Present || e.FoundAt != "/usr/bin/mine" {
		t.Errorf("mapped name with binaries: %+v", e)
	}
}

// Step 4: prefer orders, it does not exclude; native, brew and release.
func TestStep4Prefer(t *testing.T) {
	c := pkgs(tool)
	mgrs := ubuntuManagers()
	for i := range mgrs {
		if mgrs[i].Manager == pkgid.Nix {
			mgrs[i] = usableInfo(pkgid.Nix, "/nix/var/nix/profiles/default/bin/nix")
		}
	}
	plan := func(prefer map[string][]string) Entry {
		it := pkgfile.Item{Name: "tool"}
		in := Input{File: privateFile(prefer, it), Items: []pkgfile.Item{it}, Catalog: c, Machine: ubuntu(), Managers: mgrs}
		return entry(t, mustBuild(t, in), "tool")
	}
	cases := []struct {
		prefer []string
		want   pkgid.Manager
	}{
		{nil, pkgid.Apt},                              // default: native first
		{[]string{"flatpak"}, pkgid.Flatpak},          // prefer first
		{[]string{"nix", "native"}, pkgid.Nix},        // order
		{[]string{"release"}, pkgid.Apt},              // release is ignored
		{[]string{"release", "nix"}, pkgid.Nix},       // release is ignored, not a stop
		{[]string{"brew", "native"}, pkgid.Apt},       // brew is missing: next candidate, no error
		{[]string{"winget", "native"}, pkgid.Apt},     // a manager of another OS is never usable
		{[]string{"dnf"}, pkgid.Apt},                  // not usable here: defaults still apply
		{[]string{"nix", "nix", "native"}, pkgid.Nix}, // repeats do not matter
	}
	for _, tc := range cases {
		if e := plan(map[string][]string{"linux": tc.prefer}); e.Manager != tc.want {
			t.Errorf("prefer %v: %s, want %s", tc.prefer, e.Manager, tc.want)
		}
	}
	// prefer only orders: a package with no source for the preferred manager
	// still installs from the default.
	c2 := pkgs(catalog.Package{Name: "tool", Sources: src(pkgid.Apt, "tool")})
	it := pkgfile.Item{Name: "tool"}
	in := Input{File: privateFile(map[string][]string{"linux": {"nix"}}, it), Items: []pkgfile.Item{it}, Catalog: c2, Machine: ubuntu(), Managers: mgrs}
	if e := entry(t, mustBuild(t, in), "tool"); e.Manager != pkgid.Apt {
		t.Errorf("prefer does not exclude: %s", e.Manager)
	}
	// A prefer of another OS has no effect here.
	if e := plan(map[string][]string{"darwin": {"nix"}, "windows": {"scoop"}}); e.Manager != pkgid.Apt {
		t.Errorf("other OS prefer: %s", e.Manager)
	}
}

func TestPreferReleasePlansTheSame(t *testing.T) {
	for _, fx := range loadFixtures(t) {
		in := fixtureInput(t, fx)
		a := mustBuild(t, in)
		in2 := fixtureInput(t, fx)
		for os, list := range in2.File.Prefer {
			in2.File.Prefer[os] = append([]string{"release"}, list...)
		}
		in2.File.Prefer["darwin"] = []string{"release"}
		b := mustBuild(t, in2)
		if a.ID() != b.ID() || !reflect.DeepEqual(a.Entries, b.Entries) {
			t.Errorf("%s: prefer release changed the plan", fx.name)
		}
	}
}

func TestBrewIsFormulaThenCask(t *testing.T) {
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	mgrs := []platform.ManagerInfo{usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew"), usableInfo(pkgid.BrewCask, "/opt/homebrew/bin/brew"), usableInfo(pkgid.Nix, "/nix/var/nix/profiles/default/bin/nix")}
	both := catalog.Package{Name: "both", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Brew: {{ID: "both"}}, pkgid.BrewCask: {{ID: "both-app"}}, pkgid.Nix: {{ID: "both"}}}}
	caskOnly := catalog.Package{Name: "app", Sources: map[pkgid.Manager][]catalog.Source{pkgid.BrewCask: {{ID: "app"}}, pkgid.Nix: {{ID: "app"}}}}
	nixOnly := catalog.Package{Name: "nixy", Sources: src(pkgid.Nix, "nixy")}
	in := Input{Catalog: pkgs(both, caskOnly, nixOnly), Items: names("both", "app", "nixy"), Machine: mac, Managers: mgrs}
	p := mustBuild(t, in)
	if e := entry(t, p, "both"); e.Manager != pkgid.Brew {
		t.Errorf("both: %s", e.Manager)
	}
	if e := entry(t, p, "app"); e.Manager != pkgid.BrewCask {
		t.Errorf("cask only: %s", e.Manager)
	}
	// darwin's default is brew only: nix is used when preferred.
	if e := entry(t, p, "nixy"); e.Status != Manual {
		t.Errorf("nix without prefer on darwin: %s", e.Status)
	}
	in.File = privateFile(map[string][]string{"darwin": {"nix", "brew"}}, names("both", "app", "nixy")...)
	p = mustBuild(t, in)
	if e := entry(t, p, "nixy"); e.Manager != pkgid.Nix {
		t.Errorf("nix preferred: %s", e.Manager)
	}
	if e := entry(t, p, "app"); e.Manager != pkgid.Nix {
		t.Errorf("app with nix preferred: %s", e.Manager)
	}
	// native means nothing off Linux.
	in.File = privateFile(map[string][]string{"darwin": {"native"}}, names("both")...)
	in.Items = names("both")
	if e := entry(t, mustBuild(t, in), "both"); e.Manager != pkgid.Brew {
		t.Errorf("native on darwin: %s", e.Manager)
	}
}

// Step 5: first matching variant, denied and requires.
func TestStep5Variants(t *testing.T) {
	variants := catalog.Package{Name: "v", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Apt: {
		{ID: "v-ubuntu", When: catalog.When{Distro: []string{"ubuntu"}}},
		{ID: "v-other"},
	}}}
	in := ubuntuInput(pkgs(variants), names("v")...)
	if e := entry(t, mustBuild(t, in), "v"); e.ID != "v-ubuntu" {
		t.Errorf("ubuntu variant: %s", e.ID)
	}
	in.Machine.Distro = platform.Distro{ID: "debian", VersionID: "13"}
	if e := entry(t, mustBuild(t, in), "v"); e.ID != "v-other" {
		t.Errorf("debian variant: %s", e.ID)
	}

	// A denied catalog source is not used: the next candidate is.
	denied := catalog.Package{Name: "gopass", Sources: map[pkgid.Manager][]catalog.Source{
		pkgid.Apt:     {{ID: "gopass"}},
		pkgid.Flatpak: {{ID: "org.example.Gopass"}},
	}}
	in = ubuntuInput(pkgs(denied), names("gopass")...)
	if e := entry(t, mustBuild(t, in), "gopass"); e.Manager != pkgid.Flatpak {
		t.Errorf("denied source: %s %s", e.Status, e.Manager)
	}
	// The first matching variant wins even when it is denied: the manager is skipped.
	firstDenied := catalog.Package{Name: "gp", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Apt: {{ID: "gopass"}, {ID: "gp"}}}}
	in = ubuntuInput(pkgs(firstDenied), names("gp")...)
	if e := entry(t, mustBuild(t, in), "gp"); e.Status != Manual {
		t.Errorf("first variant denied: %s %s", e.Status, e.ID)
	}
	// A requires token (unknown to version 1) is never used.
	req := catalog.Package{Name: "req", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Apt: {{ID: "req", Requires: []string{"future"}}}}}
	in = ubuntuInput(pkgs(req), names("req")...)
	if e := entry(t, mustBuild(t, in), "req"); e.Status != Manual {
		t.Errorf("requires: %s", e.Status)
	}
}

func TestWhenMatching(t *testing.T) {
	m := func(os, arch, id, version string, like ...string) *builder {
		return &builder{in: Input{Machine: platform.Machine{OS: os, Arch: arch, Distro: platform.Distro{ID: id, IDLike: like, VersionID: version}}}}
	}
	ub := m("linux", "amd64", "ubuntu", "26.04", "debian")
	mint := m("linux", "amd64", "linuxmint", "22.1", "ubuntu", "debian")
	deb12 := m("linux", "arm64", "debian", "12")
	fedora := m("linux", "amd64", "fedora", "43")
	rhel := m("linux", "amd64", "rhel", "9.6", "fedora")
	arch := m("linux", "amd64", "arch", "")
	mac := m("darwin", "arm64", "", "")
	cases := []struct {
		b    *builder
		w    catalog.When
		want bool
	}{
		{ub, catalog.When{}, true},
		{ub, catalog.When{OS: []string{"linux"}}, true},
		{ub, catalog.When{OS: []string{"darwin", "windows"}}, false},
		{ub, catalog.When{OS: []string{}}, false}, // empty list matches nothing
		{ub, catalog.When{Arch: []string{"arm64"}}, false},
		{deb12, catalog.When{Arch: []string{"amd64", "arm64"}}, true},
		{ub, catalog.When{Distro: []string{"debian"}}, true}, // ID_LIKE
		{mint, catalog.When{Distro: []string{"ubuntu"}}, true},
		{mac, catalog.When{Distro: []string{"ubuntu"}}, false},
		{ub, catalog.When{OS: []string{"linux"}, Distro: []string{"fedora"}}, false}, // AND
		{ub, catalog.When{MinVersion: map[string]string{"ubuntu": "24.04"}}, true},
		{ub, catalog.When{MinVersion: map[string]string{"ubuntu": "26.04"}}, true},
		{ub, catalog.When{MinVersion: map[string]string{"ubuntu": "26.10"}}, false},
		{ub, catalog.When{MinVersion: map[string]string{"ubuntu": "26.4"}}, true}, // numeric segments
		{ub, catalog.When{MinVersion: map[string]string{"debian": "1"}}, false},   // ID_LIKE never counts
		{mint, catalog.When{MinVersion: map[string]string{"ubuntu": "22.04"}}, false},
		{deb12, catalog.When{MinVersion: map[string]string{"debian": "13"}}, false},
		{deb12, catalog.When{MinVersion: map[string]string{"debian": "12"}}, true},
		{fedora, catalog.When{MinVersion: map[string]string{"fedora": "1"}}, true},
		{rhel, catalog.When{MinVersion: map[string]string{"fedora": "1"}}, false},
		{arch, catalog.When{MinVersion: map[string]string{"arch": "1"}}, false}, // no VERSION_ID
		{mac, catalog.When{MinVersion: map[string]string{"": "1"}}, false},      // linux only
		{m("linux", "amd64", "ubuntu", "rolling"), catalog.When{MinVersion: map[string]string{"ubuntu": "1"}}, false},
		{m("linux", "amd64", "ubuntu", "100000000000000000000000.1"), catalog.When{MinVersion: map[string]string{"ubuntu": "99999999999999999999999"}}, true},
		{ub, catalog.When{MinVersion: map[string]string{}}, false},
		{ub, catalog.When{MinVersion: map[string]string{"ubuntu": "x"}}, false},
	}
	for i, tc := range cases {
		if got := tc.b.whenMatches(tc.w); got != tc.want {
			t.Errorf("case %d %+v on %+v: %v", i, tc.w, tc.b.in.Machine, got)
		}
	}
}

// Step 6: blocked, manual notes, no source, unknown, needs newer.
func TestStep6(t *testing.T) {
	c := pkgs(
		catalog.Package{Name: "nixonly", Sources: src(pkgid.Nix, "nixonly")},
		catalog.Package{Name: "noted", Sources: src(pkgid.Winget, "Example.Noted"),
			Manual: []catalog.Manual{{When: catalog.When{Distro: []string{"debian"}}, Note: "See the site.", URL: "https://example.org/x"},
				{When: catalog.When{OS: []string{"darwin"}}, Note: "Not for here."}}},
		catalog.Package{Name: "none", Sources: src(pkgid.Choco, "none")},
		catalog.Package{Name: "ripgrep", Sources: src(pkgid.Apt, "ripgrep")},
		catalog.Package{Name: "future", NeedsNewer: []string{"needs a newer envmgr: the package requires \"x\""}},
	)
	p := mustBuild(t, ubuntuInput(c, names("nixonly", "noted", "none", "ripgrp", "future", "zzzzzz")...))
	if e := entry(t, p, "nixonly"); e.Status != Blocked || e.Reason != "needs nix, which is not installed" || e.HowTo != "https://nixos.org/download/" {
		t.Errorf("blocked: %+v", e)
	}
	if e := entry(t, p, "noted"); e.Status != Manual || len(e.Manual) != 1 || e.Manual[0].Note != "See the site." || e.Reason != "not run by envmgr" {
		t.Errorf("manual: %+v", e)
	}
	if e := entry(t, p, "none"); e.Status != Manual || e.Reason != "no source known for this machine" {
		t.Errorf("no source: %+v", e)
	}
	if e := entry(t, p, "ripgrp"); e.Status != Unknown || !strings.Contains(e.Reason, `"ripgrep"`) {
		t.Errorf("unknown: %+v", e)
	}
	if e := entry(t, p, "zzzzzz"); e.Status != Unknown || strings.Contains(e.Reason, "did you mean") {
		t.Errorf("unknown without suggestion: %+v", e)
	}
	if e := entry(t, p, "future"); e.Status != Manual || !strings.Contains(e.Reason, "newer envmgr") {
		t.Errorf("needs newer: %+v", e)
	}
	// An unknown name is unknown even where its filter would skip it.
	it := pkgfile.Item{Name: "ripgrp", OS: []string{"windows"}}
	in := ubuntuInput(c, it)
	in.File = privateFile(nil, it)
	if e := entry(t, mustBuild(t, in), "ripgrp"); e.Status != Unknown {
		t.Errorf("filtered typo: %s", e.Status)
	}
}

func TestPresence(t *testing.T) {
	c := testCatalog(t)
	in := ubuntuInput(c, names("bat", "git", "ripgrep")...)
	in.Presence = fakePresence{"bat": "/usr/bin/bat", "git": "/usr/bin/git", "rg": "/usr/bin/rg"}
	p := mustBuild(t, in)
	// apt's bat binary is batcat: /usr/bin/bat is not what apt installs.
	if e := entry(t, p, "bat"); e.Status != Install {
		t.Errorf("bat: %s", e.Status)
	}
	if e := entry(t, p, "ripgrep"); e.Status != Present || e.FoundAt != "/usr/bin/rg" || e.Action != nil {
		t.Errorf("ripgrep: %+v", e)
	}
	in.Presence = fakePresence{"batcat": "/usr/bin/batcat"}
	if e := entry(t, mustBuild(t, in), "bat"); e.Status != Present {
		t.Errorf("batcat: %s", e.Status)
	}
	// Simulated: nothing is present, Presence is not even asked.
	in.Simulated = true
	in.Presence = panicPresence{}
	p = mustBuild(t, in)
	for _, e := range p.Entries {
		if e.Status == Present {
			t.Errorf("simulated %s present", e.Name)
		}
	}
	if !p.Simulated {
		t.Error("Simulated not copied")
	}
	// No Presence: nothing is present.
	in.Simulated, in.Presence = false, nil
	if e := entry(t, mustBuild(t, in), "git"); e.Status != Install {
		t.Errorf("nil presence: %s", e.Status)
	}
}

type panicPresence struct{}

func (panicPresence) Find(string, []string) (string, bool) { panic("Presence asked") }

func TestTrust(t *testing.T) {
	c := testCatalog(t)
	base := func() Input { return ubuntuInput(c, names("git")...) }
	cases := []struct {
		name  string
		file  *pkgfile.File
		third bool
	}{
		{"no file", nil, false},
		{"private", &pkgfile.File{Version: 1, Effective: pkgfile.Private}, false},
		{"public", &pkgfile.File{Version: 1, Effective: pkgfile.Public}, true},
		{"zero value", &pkgfile.File{Version: 1}, true},
		{"unknown policy", &pkgfile.File{Version: 1, Effective: pkgfile.Policy(7)}, true},
		{"private with origin", &pkgfile.File{Version: 1, Effective: pkgfile.Private, Origin: &pkgfile.FileOrigin{Ref: "hub:ana/work", OwnerID: 3}}, true},
	}
	for _, tc := range cases {
		in := base()
		in.File = tc.file
		p := mustBuild(t, in)
		if p.ThirdParty != tc.third || p.NeedsReview() != tc.third {
			t.Errorf("%s: ThirdParty %v NeedsReview %v", tc.name, p.ThirdParty, p.NeedsReview())
		}
	}
	// The origin key names the setup when the caller gives no ref.
	in := base()
	in.File = cases[5].file
	if p := mustBuild(t, in); p.FileOrigin.Ref != "hub:ana/work" || p.FileOrigin.OwnerID != 3 {
		t.Errorf("origin: %+v", p.FileOrigin)
	}
	in.FileOrigin = pkgfile.Origin{Kind: pkgfile.OriginHub, Ref: "hub:bob/x"}
	if p := mustBuild(t, in); p.FileOrigin.Ref != "hub:bob/x" {
		t.Errorf("caller origin: %+v", p.FileOrigin)
	}
	// A local catalog needs review on its own.
	in = base()
	in.LocalCatalog = true
	if p := mustBuild(t, in); !p.NeedsReview() || p.ThirdParty {
		t.Errorf("local catalog: %+v", p)
	}
	// Mappings and binaries in a Public file, or with no file, refuse the plan.
	for _, f := range []*pkgfile.File{nil, {Version: 1}, cases[5].file} {
		for _, it := range []pkgfile.Item{
			{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "git"}}},
			{Name: "git", Binaries: []string{"git"}},
			{Name: "git", Binaries: []string{}},
		} {
			in := base()
			in.File, in.Items = f, []pkgfile.Item{it}
			if _, err := Build(in); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("file %+v item %+v: %v", f, it, err)
			}
		}
	}
}

func TestInvalidInputRefused(t *testing.T) {
	c := testCatalog(t)
	ok := func() Input {
		in := ubuntuInput(c, names("git")...)
		in.File = privateFile(nil, names("git")...)
		return in
	}
	mods := map[string]func(*Input){
		"no catalog":      func(in *Input) { in.Catalog = nil },
		"no os":           func(in *Input) { in.Machine.OS = "" },
		"yes with ask":    func(in *Input) { in.Mode = manager.Mode{Unattended: true, Ask: true} },
		"bad hash":        func(in *Input) { in.FileHash = "abc" },
		"upper-case hash": func(in *Input) { in.FileHash = strings.Repeat("A", 64) },
		"version 2":       func(in *Input) { in.File.Version = 2 },
		"version 0":       func(in *Input) { in.File.Version = 0 },
		"prefer key":      func(in *Input) { in.File.Prefer = map[string][]string{"Linux": {"apt"}} },
		"prefer token":    func(in *Input) { in.File.Prefer = map[string][]string{"linux": {"zypper"}} },
		"prefer case":     func(in *Input) { in.File.Prefer = map[string][]string{"linux": {"Apt"}} },
		"bad name":        func(in *Input) { in.Items = names("Git") },
		"twice":           func(in *Input) { in.Items = names("git", "git") },
		"empty os list":   func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", OS: []string{}}} },
		"bad os":          func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", OS: []string{"Linux"}}} },
		"bad arch":        func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", Arch: []string{"x86_64"}}} },
		"bad distro":      func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", Distro: []string{"Ubuntu"}}} },
		"via release":     func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", Via: "release"}} },
		"via zypper":      func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", Via: "zypper"}} },
		"map bad id": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "-h"}}}}
		},
		"map tap": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Brew: {ID: "user/tap/tool"}}}}
		},
		"map denied": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "gopass"}}}}
		},
		"map reserved": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{"zypper": {ID: "git"}}}}
		},
		"map bucket on apt": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "git", Bucket: "main"}}}}
		},
		"map scoop no bucket": func(in *Input) {
			in.Items = []pkgfile.Item{{Name: "git", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Scoop: {ID: "git"}}}}
		},
		"bad binary":      func(in *Input) { in.Items = []pkgfile.Item{{Name: "git", Binaries: []string{"git.exe"}}} },
		"manager twice":   func(in *Input) { in.Managers = append(in.Managers, in.Managers[0]) },
		"unknown manager": func(in *Input) { in.Managers = append(in.Managers, platform.ManagerInfo{Manager: "pip"}) },
		"catalog bad id": func(in *Input) {
			in.Catalog = pkgs(catalog.Package{Name: "git", Sources: src(pkgid.Apt, "git-")})
		},
		"catalog bucket on apt": func(in *Input) {
			in.Catalog = pkgs(catalog.Package{Name: "git", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Apt: {{ID: "git", Bucket: "main"}}}})
		},
		"catalog scoop bucket": func(in *Input) {
			in.Machine = platform.Machine{OS: "windows", Arch: "amd64"}
			in.Managers = []platform.ManagerInfo{{Manager: pkgid.Scoop, Path: `C:\s\apps\scoop\current\bin\scoop.ps1`, Usable: true, Buckets: []string{"versions"}}}
			in.Catalog = pkgs(catalog.Package{Name: "git", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Scoop: {{ID: "git", Bucket: "versions"}}}})
		},
		"suspect manager path": func(in *Input) { in.Managers[0].Path = "/tmp/apt-get" },
	}
	if _, err := Build(ok()); err != nil {
		t.Fatalf("base input: %v", err)
	}
	for name, mod := range mods {
		in := ok()
		mod(&in)
		if _, err := Build(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestScoopBlockedCases(t *testing.T) {
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	scoopInfo := platform.ManagerInfo{Manager: pkgid.Scoop, Path: `C:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`, Usable: true, Buckets: []string{"main"}}
	c := pkgs(catalog.Package{Name: "x", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Scoop: {{ID: "x", Bucket: "extras"}}}},
		catalog.Package{Name: "y", Sources: map[pkgid.Manager][]catalog.Source{pkgid.Scoop: {{ID: "y", Bucket: "main"}}}})
	in := Input{Catalog: c, Items: names("x", "y"), Machine: win, Managers: []platform.ManagerInfo{scoopInfo}, Drivers: manager.Config{SystemRoot: `C:\Windows`}}
	p := mustBuild(t, in)
	if e := entry(t, p, "x"); e.Status != Blocked || !strings.Contains(e.Reason, "scoop bucket add extras") {
		t.Errorf("missing bucket: %+v", e)
	}
	if e := entry(t, p, "y"); e.Status != Install {
		t.Errorf("main bucket: %+v", e)
	}
	// Without SystemRoot scoop cannot be run: blocked, not an error.
	in.Drivers = manager.Config{}
	if e := entry(t, mustBuild(t, in), "y"); e.Status != Blocked || !strings.Contains(e.Reason, "SystemRoot") {
		t.Errorf("no SystemRoot: %+v", e)
	}
}

func TestModeReachesDrivers(t *testing.T) {
	in := ubuntuInput(testCatalog(t), names("ripgrep")...)
	in.Mode = manager.Mode{Ask: true}
	e := entry(t, mustBuild(t, in), "ripgrep")
	if strings.Join(e.Action.Command.Args, " ") != "install --no-remove -- ripgrep" {
		t.Errorf("ask: %q", e.Action.Command.Args)
	}
}
