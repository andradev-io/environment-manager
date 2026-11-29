package plan

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// testCatalog parses testdata/catalog.json through the same reader as any
// index.
func testCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c, _, err := catalog.ParseIndex(f)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// fixture is a platform fixture: the machine and the managers that
// platform.DetectManagers reported for it (its golden file).
type fixture struct {
	name     string
	machine  platform.Machine
	managers []platform.ManagerInfo
}

func loadFixtures(t *testing.T) []fixture {
	t.Helper()
	dir := filepath.Join("..", "..", "platform", "testdata", "machines")
	paths, err := filepath.Glob(filepath.Join(dir, "*.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) < 20 {
		t.Fatalf("found %d platform fixtures in %s", len(paths), dir)
	}
	var out []fixture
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
		out = append(out, fixture{
			name:     strings.TrimSuffix(filepath.Base(p), ".golden.json"),
			machine:  platform.Machine{OS: g.OS, Arch: g.Arch, Distro: g.Distro, WSL: g.WSL},
			managers: g.Managers,
		})
	}
	return out
}

// fixtureFile is the package file of the goldens, as pkgfile.Parse would
// return it (Private, from the dotfiles repository).
func fixtureFile() *pkgfile.File {
	return &pkgfile.File{
		Version:   1,
		Effective: pkgfile.Private,
		Prefer: map[string][]string{
			"linux":   {"native", "nix", "flatpak"},
			"windows": {"winget", "scoop", "choco", "release"},
		},
		Groups: []pkgfile.Group{
			{Name: "base", Items: []pkgfile.Item{{Name: "git", Line: 7}, {Name: "ripgrep", Line: 7}, {Name: "bat", Line: 7}, {Name: "neovim", Line: 7}}},
			{Name: "dev", Items: []pkgfile.Item{
				{Name: "gopass", Line: 9},
				{Name: "yazi", Line: 10},
				{Name: "lazygit", Line: 11},
				{Name: "tmux", OS: []string{"linux", "darwin"}, Line: 12},
				{Name: "ripgrp", Line: 13},
			}},
			{Name: "desktop", Items: []pkgfile.Item{{Name: "firefox", Via: pkgid.Flatpak, Line: 15}}},
			{Name: "work", Items: []pkgfile.Item{
				{Name: "my-tool", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Apt: {ID: "my-tool-pkg"}}, Binaries: []string{"mytool"}, Line: 17},
				{Name: "other", Map: map[pkgid.Manager]pkgfile.Mapping{pkgid.Scoop: {ID: "other", Bucket: "my-bucket"}}, Line: 18},
				{Name: "newtool", Line: 19},
			}},
		},
	}
}

// fakePresence finds the listed binaries only.
type fakePresence map[string]string

func (f fakePresence) Find(item string, binaries []string) (string, bool) {
	for _, b := range binaries {
		if p, ok := f[b]; ok {
			return p, true
		}
	}
	return "", false
}

func presenceFor(goos string) Presence {
	if goos == "windows" {
		return fakePresence{"git": `C:\Program Files\Git\cmd\git.exe`}
	}
	return fakePresence{"git": "/usr/bin/git"}
}

func fixtureInput(t *testing.T, fx fixture) Input {
	t.Helper()
	f := fixtureFile()
	items, err := f.Select(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Input{
		File:     f,
		Items:    items,
		Catalog:  testCatalog(t),
		Machine:  fx.machine,
		Managers: fx.managers,
		Presence: presenceFor(fx.machine.OS),
		Drivers:  manager.Config{SystemRoot: `C:\Windows`},
		FileOrigin: pkgfile.Origin{
			Kind: pkgfile.OriginDotfiles,
		},
		FilePath: "/home/ana/dotfiles/.envmgr.packages.yaml",
		FileHash: pkgfile.Hash([]byte("version: 1\n")),
		RepoFile: true,
	}
}

// Small machines for unit tests.

func ubuntu() platform.Machine {
	return platform.Machine{OS: "linux", Arch: "amd64", Distro: platform.Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}
}

func usableInfo(m pkgid.Manager, path string) platform.ManagerInfo {
	return platform.ManagerInfo{Manager: m, Path: path, Usable: true}
}

func missingInfo(m pkgid.Manager, howTo string) platform.ManagerInfo {
	return platform.ManagerInfo{Manager: m, Why: string(m) + " not found", HowTo: howTo}
}

func ubuntuManagers() []platform.ManagerInfo {
	fp := usableInfo(pkgid.Flatpak, "/usr/bin/flatpak")
	fp.FlatpakScope = "user"
	return []platform.ManagerInfo{
		usableInfo(pkgid.Apt, "/usr/bin/apt-get"),
		{Manager: pkgid.Dnf, Why: "dnf is used on Fedora, RHEL or CentOS based distributions only"},
		{Manager: pkgid.Pacman, Why: "pacman is used on Arch based distributions only"},
		missingInfo(pkgid.Brew, "https://brew.sh"),
		missingInfo(pkgid.Nix, "https://nixos.org/download/"),
		fp,
	}
}

// pkgs builds a catalog directly (not through ParseIndex), for unit tests.
func pkgs(list ...catalog.Package) *catalog.Catalog {
	c := &catalog.Catalog{Schema: 1, ID: "unit", Revision: 1, Packages: map[string]catalog.Package{}}
	for _, p := range list {
		c.Packages[p.Name] = p
	}
	return c
}

func src(m pkgid.Manager, id string) map[pkgid.Manager][]catalog.Source {
	return map[pkgid.Manager][]catalog.Source{m: {{ID: id}}}
}

func names(list ...string) []pkgfile.Item {
	out := make([]pkgfile.Item, len(list))
	for i, n := range list {
		out[i] = pkgfile.Item{Name: n}
	}
	return out
}

func mustBuild(t *testing.T, in Input) Plan {
	t.Helper()
	p, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return p
}

func entry(t *testing.T, p Plan, name string) Entry {
	t.Helper()
	for _, e := range p.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no entry %s", name)
	return Entry{}
}
