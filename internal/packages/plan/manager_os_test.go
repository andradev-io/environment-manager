package plan

import (
	"errors"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// TestBuildRefusesManagersTheOSCannotHave (settlement S7): a usable manager
// that detection never reports for the machine's OS refuses the whole plan;
// not-usable entries (detection lists them with a reason on Termux and
// unsupported systems) are accepted.
func TestBuildRefusesManagersTheOSCannotHave(t *testing.T) {
	c := pkgs()
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	mac := platform.Machine{OS: "darwin", Arch: "arm64"}
	bsd := platform.Machine{OS: "freebsd", Arch: "amd64"}
	refused := []struct {
		machine platform.Machine
		info    platform.ManagerInfo
	}{
		{win, usableInfo(pkgid.Apt, "/usr/bin/apt-get")},
		{win, usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew")},
		{ubuntu(), usableInfo(pkgid.Winget, `C:\x\winget.exe`)},
		{ubuntu(), usableInfo(pkgid.Choco, `C:\ProgramData\chocolatey\bin\choco.exe`)},
		{ubuntu(), usableInfo(pkgid.BrewCask, "/home/linuxbrew/.linuxbrew/bin/brew")},
		{ubuntu(), usableInfo("zypper", "/usr/bin/zypper")},
		{mac, usableInfo(pkgid.Apt, "/usr/bin/apt-get")},
		{mac, usableInfo(pkgid.Flatpak, "/usr/bin/flatpak")},
		{bsd, usableInfo(pkgid.Brew, "/usr/local/bin/brew")},
		{win, platform.ManagerInfo{Manager: pkgid.Dnf, Path: "/usr/bin/dnf"}}, // a path without Usable
	}
	for _, r := range refused {
		in := Input{Catalog: c, Items: names("x"), Machine: r.machine, Managers: []platform.ManagerInfo{r.info}}
		if _, err := Build(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s with usable %s: err = %v, want ErrInvalidInput", r.machine.OS, r.info.Manager, err)
		}
	}
	accepted := []struct {
		machine platform.Machine
		infos   []platform.ManagerInfo
	}{
		{ubuntu(), ubuntuManagers()},
		{ubuntu(), []platform.ManagerInfo{{Manager: "zypper", Why: "found, not usable"}, missingInfo(pkgid.BrewCask, "")}},
		{win, []platform.ManagerInfo{usableInfo(pkgid.Winget, `C:\x\winget.exe`), missingInfo(pkgid.Apt, "")}},
		{mac, []platform.ManagerInfo{usableInfo(pkgid.Brew, "/opt/homebrew/bin/brew"), usableInfo(pkgid.BrewCask, "/opt/homebrew/bin/brew"), usableInfo(pkgid.Nix, "/nix/var/nix/profiles/default/bin/nix")}},
		{bsd, []platform.ManagerInfo{missingInfo(pkgid.Brew, ""), missingInfo(pkgid.Apt, "")}},
	}
	for _, a := range accepted {
		in := Input{Catalog: c, Items: names("x"), Machine: a.machine, Managers: a.infos}
		if _, err := Build(in); err != nil {
			t.Errorf("%s: %v", a.machine.OS, err)
		}
	}
}
