package packages

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Target is a simulated machine (plan --target, section 2): nothing is
// detected, nothing is present, and only Managers are usable.
type Target struct {
	Machine  platform.Machine
	Managers []pkgid.Manager
}

var (
	targetOS   = []string{"linux", "darwin", "windows"}
	targetArch = []string{"amd64", "arm64", "386", "arm", "riscv64"}
)

// likes are the ID_LIKE values a simulated distribution gets, as their
// os-release files say (closest first). A distribution not listed has none:
// its own ID is then the only family it matches.
var likes = map[string][]string{
	"ubuntu":              {"debian"},
	"linuxmint":           {"ubuntu", "debian"},
	"mint":                {"ubuntu", "debian"},
	"pop":                 {"ubuntu", "debian"},
	"elementary":          {"ubuntu", "debian"},
	"zorin":               {"ubuntu", "debian"},
	"kali":                {"debian"},
	"raspbian":            {"debian"},
	"rhel":                {"fedora"},
	"centos":              {"rhel", "fedora"},
	"rocky":               {"rhel", "centos", "fedora"},
	"almalinux":           {"rhel", "centos", "fedora"},
	"ol":                  {"fedora"},
	"nobara":              {"fedora"},
	"manjaro":             {"arch"},
	"endeavouros":         {"arch"},
	"steamos":             {"arch"},
	"opensuse-tumbleweed": {"opensuse", "suse"},
}

// ParseTarget reads a --target value, os/arch[:distro[:version]]: os is
// linux, darwin or windows; arch amd64, arm64, 386, arm or riscv64; distro
// (linux only) an os-release ID, version its VERSION_ID. Without a distro a
// linux target has the ID "linux" (no os-release). The error says what is
// wrong and quotes the value.
func ParseTarget(s string) (platform.Machine, error) {
	const shape = "os/arch[:distro[:version]], for example linux/amd64:ubuntu:26.04, darwin/arm64 or windows/amd64"
	if s == "" {
		return platform.Machine{}, fmt.Errorf("--target needs a value: %s", shape)
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return platform.Machine{}, fmt.Errorf("--target %s has too many ':' parts; use %s", quote(s), shape)
	}
	osArch := strings.Split(parts[0], "/")
	if len(osArch) != 2 {
		return platform.Machine{}, fmt.Errorf("--target %s: expected %s", quote(s), shape)
	}
	m := platform.Machine{OS: osArch[0], Arch: osArch[1]}
	if !contains(targetOS, m.OS) {
		return platform.Machine{}, fmt.Errorf("--target %s: the OS must be linux, darwin or windows", quote(s))
	}
	if !contains(targetArch, m.Arch) {
		return platform.Machine{}, fmt.Errorf("--target %s: the arch must be one of %s", quote(s), strings.Join(targetArch, ", "))
	}
	if m.OS != "linux" {
		if len(parts) > 1 {
			return platform.Machine{}, fmt.Errorf("--target %s: a distribution is for linux only", quote(s))
		}
		return m, nil
	}
	m.Distro.ID = "linux"
	if len(parts) > 1 {
		if !validTargetValue(parts[1]) {
			return platform.Machine{}, fmt.Errorf("--target %s: the distribution must be an os-release ID (1-32 lower-case letters, digits, '.', '_' or '-')", quote(s))
		}
		m.Distro.ID = parts[1]
		m.Distro.IDLike = append([]string(nil), likes[parts[1]]...)
	}
	if len(parts) > 2 {
		if !validTargetValue(strings.ToLower(parts[2])) {
			return platform.Machine{}, fmt.Errorf("--target %s: the version must be a VERSION_ID such as 26.04 (1-32 letters, digits, '.', '_' or '-')", quote(s))
		}
		m.Distro.VersionID = parts[2]
	}
	return m, nil
}

func validTargetValue(v string) bool {
	if len(v) < 1 || len(v) > 32 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// osManagers are the managers detection can report usable on each OS.
var osManagers = map[string][]pkgid.Manager{
	"linux":   {pkgid.Apt, pkgid.Dnf, pkgid.Pacman, pkgid.Brew, pkgid.Nix, pkgid.Flatpak},
	"darwin":  {pkgid.Brew, pkgid.BrewCask, pkgid.Nix},
	"windows": {pkgid.Winget, pkgid.Scoop, pkgid.Choco},
}

// natives are the distributions' own managers and their families (the
// table of platform detection, section 3.3).
var natives = []struct {
	m        pkgid.Manager
	families []string
}{
	{pkgid.Apt, []string{"debian", "ubuntu"}},
	{pkgid.Dnf, []string{"fedora", "rhel", "centos"}},
	{pkgid.Pacman, []string{"arch"}},
}

func nativeOf(m platform.Machine) pkgid.Manager {
	ids := append([]string{m.Distro.ID}, m.Distro.IDLike...)
	for _, n := range natives {
		for _, id := range ids {
			if contains(n.families, id) {
				return n.m
			}
		}
	}
	return ""
}

// TargetManagers checks the --managers list of a simulated machine and
// returns it in a fixed order. An empty list gives the default: the
// distribution's native manager on linux, brew (and brew-cask) on darwin,
// winget on windows. A manager the OS cannot have, or a native manager of
// another distribution family, is an error; on darwin brew brings
// brew-cask, as detection reports both.
func TargetManagers(m platform.Machine, list []string) ([]pkgid.Manager, error) {
	allowed := osManagers[m.OS]
	if len(list) == 0 {
		switch m.OS {
		case "darwin":
			return []pkgid.Manager{pkgid.Brew, pkgid.BrewCask}, nil
		case "windows":
			return []pkgid.Manager{pkgid.Winget}, nil
		}
		if n := nativeOf(m); n != "" {
			return []pkgid.Manager{n}, nil
		}
		return nil, fmt.Errorf("envmgr knows no native manager for the distribution %s; name the managers with --managers (one or more of %s)", quote(m.Distro.ID), joinManagers(allowed))
	}
	want := map[pkgid.Manager]bool{}
	for _, raw := range list {
		k := pkgid.Manager(strings.TrimSpace(raw))
		switch {
		case k == "":
			return nil, fmt.Errorf("--managers has an empty entry")
		case pkgid.Reserved(k):
			return nil, fmt.Errorf("--managers: %s is not supported by this envmgr", quote(string(k)))
		case !pkgid.Known(k):
			return nil, fmt.Errorf("--managers: %s is not a manager; use %s", quote(string(k)), joinManagers(allowed))
		case !containsManager(allowed, k):
			return nil, fmt.Errorf("--managers: %s cannot be used on %s; use %s", k, m.OS, joinManagers(allowed))
		}
		for _, n := range natives {
			if k == n.m && nativeOf(m) != k {
				return nil, fmt.Errorf("--managers: %s is the manager of %s systems, not of %s; envmgr would never use it there", k, strings.Join(n.families, ", "), quote(m.Distro.ID))
			}
		}
		want[k] = true
	}
	if m.OS == "darwin" && want[pkgid.Brew] {
		want[pkgid.BrewCask] = true
	}
	if want[pkgid.BrewCask] && !want[pkgid.Brew] {
		return nil, fmt.Errorf("--managers: brew-cask needs brew")
	}
	var out []pkgid.Manager
	for _, k := range allowed {
		if want[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

func joinManagers(list []pkgid.Manager) string {
	s := make([]string, len(list))
	for i, m := range list {
		s[i] = string(m)
	}
	return strings.Join(s, ", ")
}

func containsManager(list []pkgid.Manager, m pkgid.Manager) bool {
	for _, x := range list {
		if x == m {
			return true
		}
	}
	return false
}

// howTo are the official installation pages detection names for a missing
// manager (envmgr never installs a manager).
var howTo = map[pkgid.Manager]string{
	pkgid.Brew:     "https://brew.sh",
	pkgid.BrewCask: "https://brew.sh",
	pkgid.Nix:      "https://nixos.org/download/",
	pkgid.Flatpak:  "https://flathub.org/setup",
	pkgid.Winget:   "https://learn.microsoft.com/windows/package-manager/winget/",
	pkgid.Scoop:    "https://scoop.sh",
	pkgid.Choco:    "https://chocolatey.org/install",
}

// simulatedManagers is what detection would report on the simulated
// machine: every manager its OS can have, in pkgid.All order, the listed
// ones usable at their usual place, the others not usable ("not on the
// simulated machine", with the official installation page where installing
// the manager is the fix), so that blocked entries can name them.
func simulatedManagers(m platform.Machine, usable []pkgid.Manager) []platform.ManagerInfo {
	var out []platform.ManagerInfo
	for _, k := range pkgid.All() {
		if !containsManager(osManagers[m.OS], k) {
			continue
		}
		if containsManager(usable, k) {
			out = append(out, simulatedInfo(m, k))
			continue
		}
		info := platform.ManagerInfo{Manager: k, Why: "not on the simulated machine"}
		native := false
		for _, n := range natives {
			native = native || n.m == k
		}
		if !native {
			info.HowTo = howTo[k]
		}
		out = append(out, info)
	}
	return out
}

// simulatedSystemRoot is %SystemRoot% of a simulated Windows machine.
const simulatedSystemRoot = `C:\Windows`

// simulatedInfo is what detection would report for a manager installed at
// its usual place on the simulated machine. Paths are placeholders for
// display; nothing is looked up.
func simulatedInfo(m platform.Machine, k pkgid.Manager) platform.ManagerInfo {
	info := platform.ManagerInfo{Manager: k, Usable: true}
	switch k {
	case pkgid.Apt:
		info.Path = manager.AptPath
	case pkgid.Dnf:
		info.Path = manager.DnfPath
	case pkgid.Pacman:
		info.Path = manager.PacmanPath
	case pkgid.Brew, pkgid.BrewCask:
		switch {
		case m.OS == "linux":
			info.Path = "/home/linuxbrew/.linuxbrew/bin/brew"
		case m.Arch == "arm64":
			info.Path = "/opt/homebrew/bin/brew"
		default:
			info.Path = "/usr/local/bin/brew"
		}
	case pkgid.Nix:
		info.Path = "/nix/var/nix/profiles/default/bin/nix"
	case pkgid.Flatpak:
		info.Path = "/usr/bin/flatpak"
		info.FlatpakScope = "user"
	case pkgid.Winget:
		info.Path = `C:\Users\USER\AppData\Local\Microsoft\WindowsApps\winget.exe`
	case pkgid.Scoop:
		info.Path = `C:\Users\USER\scoop\apps\scoop\current\bin\scoop.ps1`
		info.Buckets = []string{"extras", "main"}
	case pkgid.Choco:
		info.Path = `C:\ProgramData\chocolatey\bin\choco.exe`
	}
	return info
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
