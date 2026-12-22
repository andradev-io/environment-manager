package plan

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

var nixOnlyTool = catalog.Package{Name: "zellij", Binaries: []string{"zellij"}, Sources: src(pkgid.Nix, "zellij")}

func TestNixIsInstalledFirstWithApt(t *testing.T) {
	in := ubuntuInput(pkgs(nixOnlyTool, tool), names("zellij", "tool")...)
	in.Bootstrap = true
	p := mustBuild(t, in)
	if len(p.Entries) != 4 {
		t.Fatalf("entries: %+v", p.Entries)
	}
	for i, id := range []string{"nix-bin", "nix-setup-systemd"} {
		e := p.Entries[i]
		if e.Status != Install || e.Manager != pkgid.Apt || e.ID != id || e.Source != SourceBootstrap || e.Action == nil {
			t.Errorf("bootstrap entry %d: %+v", i, e)
		}
	}
	if e := entry(t, p, "zellij"); e.Status != Install || e.Manager != pkgid.Nix {
		t.Errorf("zellij: %+v", e)
	}
	var nix platform.ManagerInfo
	for _, m := range p.Managers {
		if m.Manager == pkgid.Nix {
			nix = m
		}
	}
	if !nix.Pending || !nix.Usable || nix.Path != "/usr/bin/nix" {
		t.Errorf("nix info: %+v", nix)
	}
}

func TestNoBootstrapWhenNothingNeedsNix(t *testing.T) {
	in := ubuntuInput(pkgs(tool), names("tool")...)
	in.Bootstrap = true
	p := mustBuild(t, in)
	if len(p.Entries) != 1 || p.Entries[0].Source == SourceBootstrap {
		t.Fatalf("entries: %+v", p.Entries)
	}
	for _, m := range p.Managers {
		if m.Pending {
			t.Errorf("pending: %+v", m)
		}
	}
}

func TestNoBootstrapWithoutUsableApt(t *testing.T) {
	in := ubuntuInput(pkgs(nixOnlyTool), names("zellij")...)
	in.Bootstrap = true
	for i, m := range in.Managers {
		if m.Manager == pkgid.Apt {
			in.Managers[i] = platform.ManagerInfo{Manager: pkgid.Apt, Why: "apt not found"}
		}
	}
	e := entry(t, mustBuild(t, in), "zellij")
	if e.Status != Blocked || !strings.Contains(e.Reason, "nix") {
		t.Errorf("zellij: %+v", e)
	}
}

func TestNoBootstrapWhenNixIsThere(t *testing.T) {
	in := ubuntuInput(pkgs(nixOnlyTool), names("zellij")...)
	in.Bootstrap = true
	for i, m := range in.Managers {
		if m.Manager == pkgid.Nix {
			in.Managers[i] = usableInfo(pkgid.Nix, "/usr/bin/nix")
		}
	}
	p := mustBuild(t, in)
	if len(p.Entries) != 1 || p.Entries[0].Manager != pkgid.Nix {
		t.Fatalf("entries: %+v", p.Entries)
	}
}

func TestBrewIsNeverBootstrapped(t *testing.T) {
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	mgrs := []platform.ManagerInfo{missingInfo(pkgid.Brew, "https://brew.sh"), missingInfo(pkgid.Nix, "https://nixos.org/download/")}
	e := entry(t, mustBuild(t, Input{Catalog: pkgs(tool), Items: names("tool"), Machine: mac, Managers: mgrs, Bootstrap: true}), "tool")
	if e.Status != Blocked {
		t.Errorf("tool: %+v", e)
	}
}
