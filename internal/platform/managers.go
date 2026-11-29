package platform

import (
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ManagerInfo is one package manager as DetectManagers found it.
type ManagerInfo struct {
	Manager pkgid.Manager
	Path    string // the executable (scoop: scoop.ps1); set only when Usable
	Usable  bool
	Why     string   // why not usable
	HowTo   string   // official instructions URL for installing it; empty when that is not the fix
	Buckets []string // scoop: the buckets already added, sorted
	// FlatpakScope is where the flathub remote is configured, "user" or
	// "system" (user first); set only when Usable.
	FlatpakScope string
}

// Probe is the read-only file access of DetectManagers. Paths are native paths
// of the machine described (Windows paths for a Windows Machine), so a test can
// describe any OS from any OS.
type Probe interface {
	Stat(path string) (fs.FileInfo, error) // follows symbolic links
	ReadDir(path string) ([]fs.DirEntry, error)
	ReadFile(path string) ([]byte, error) // only the first 64 KiB are used
}

// OSProbe is the Probe of this machine's file system.
func OSProbe() Probe { return osProbe{} }

type osProbe struct{}

func (osProbe) Stat(p string) (fs.FileInfo, error)      { return os.Stat(p) }
func (osProbe) ReadDir(p string) ([]fs.DirEntry, error) { return os.ReadDir(p) }
func (osProbe) ReadFile(p string) ([]byte, error)       { return readLimited(p) }

// Official installation pages, shown when a missing manager could be
// installed by the person (envmgr never installs a manager).
const (
	howToBrew    = "https://brew.sh"
	howToNix     = "https://nixos.org/download/"
	howToFlatpak = "https://flathub.org/setup"
	howToWinget  = "https://learn.microsoft.com/windows/package-manager/winget/"
	howToScoop   = "https://scoop.sh"
	howToChoco   = "https://chocolatey.org/install"
)

// DetectManagers reports the package managers of m that envmgr knows, in the
// order of pkgid.All, each usable or with the reason it is not:
//
//   - linux: apt, dnf, pacman, brew, nix, flatpak, then zypper and apk when
//     found (reported as not usable: envmgr cannot use them yet);
//   - darwin: brew, brew-cask, nix;
//   - windows: winget, scoop, choco;
//   - any other OS (and Termux on Android): every manager, none usable.
//
// A manager missing from the result is never used on that OS.
//
// It only looks at files through fsys: it never starts a process (not even
// the manager to ask its version) and never writes. env is the environment the
// managers would run with; it is cleaned of the active envmgr profile first
// (shell.CleanEnviron), so a profile cannot choose which manager runs. The
// distribution's own manager (apt, dnf, pacman) counts only when the distro
// family matches and its fixed path exists (it runs as root, so PATH is never
// searched for it). The others are looked for at their known locations
// first, then on PATH (absolute entries only; in WSL the Windows drive mounts
// are skipped).
func DetectManagers(m Machine, env []string, fsys Probe) []ManagerInfo {
	d := &detector{m: m, env: shell.CleanEnviron(env), probe: fsys,
		sys: execpath.System{GOOS: m.OS, Stat: fsys.Stat}}
	if m.WSL {
		d.sys.SkipDir = isWindowsMount
	}
	switch m.OS {
	case "linux":
		if d.termux() {
			return d.unsupported("Termux on Android")
		}
		return d.linux()
	case "darwin":
		brew := d.brew(pkgid.Brew)
		return []ManagerInfo{brew, d.cask(brew), d.nix()}
	case "windows":
		return []ManagerInfo{d.winget(), d.scoop(), d.choco()}
	default:
		return d.unsupported(m.OS)
	}
}

type detector struct {
	m     Machine
	env   []string
	probe Probe
	sys   execpath.System
}

func (d *detector) getenv(name string) string {
	v, _ := d.sys.LookupEnv(d.env, name)
	return v
}

// absEnv returns the variable when it holds an absolute path, else "".
func (d *detector) absEnv(name string) string {
	if v := d.getenv(name); v != "" && d.sys.IsAbs(v) {
		return v
	}
	return ""
}

// firstExecutable returns the first candidate that is an executable file.
// Empty candidates (an unset variable) are skipped.
func (d *detector) firstExecutable(cands ...string) string {
	for _, c := range cands {
		if c != "" && d.sys.IsExecutable(c) {
			return c
		}
	}
	return ""
}

// find: known locations first, then PATH.
func (d *detector) find(name string, known ...string) string {
	if p := d.firstExecutable(known...); p != "" {
		return p
	}
	p, _ := d.sys.Find(d.env, name)
	return p
}

func (d *detector) exists(path string) bool {
	_, err := d.probe.Stat(path)
	return err == nil
}

func (d *detector) isDir(path string) bool {
	fi, err := d.probe.Stat(path)
	return err == nil && fi.IsDir()
}

// under joins a base (possibly "") and a relative path; "" when base is "".
func (d *detector) under(base, rel string) string {
	if base == "" {
		return ""
	}
	return d.sys.Join(base, rel)
}

// shown returns s for a message, quoted with Go escapes when it holds
// control or format characters (s may come from an environment variable).
func shown(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

func usable(m pkgid.Manager, path string) ManagerInfo {
	return ManagerInfo{Manager: m, Path: path, Usable: true}
}

func notUsable(m pkgid.Manager, why, howTo string) ManagerInfo {
	return ManagerInfo{Manager: m, Why: why, HowTo: howTo}
}

func (d *detector) unsupported(what string) []ManagerInfo {
	why := fmt.Sprintf("envmgr does not manage packages on %s", shown(what))
	var out []ManagerInfo
	for _, m := range pkgid.All() {
		out = append(out, notUsable(m, why, ""))
	}
	return out
}

// termux: a Linux binary running inside Termux on Android.
func (d *detector) termux() bool {
	return d.isDir("/data/data/com.termux/files/usr")
}

// Linux

const ostreeBooted = "/run/ostree-booted"

// native is a distribution's own package manager: one fixed path, run as root.
type native struct {
	manager  pkgid.Manager
	path     string
	families []string // ID or ID_LIKE values
	label    string   // for messages
}

var natives = []native{
	{pkgid.Apt, "/usr/bin/apt-get", []string{"debian", "ubuntu"}, "Debian or Ubuntu"},
	{pkgid.Dnf, "/usr/bin/dnf", []string{"fedora", "rhel", "centos"}, "Fedora, RHEL or CentOS"},
	{pkgid.Pacman, "/usr/bin/pacman", []string{"arch"}, "Arch"},
}

// reservedManagers are found and reported, never used (pkgid.Reserved).
var reservedManagers = []struct {
	manager pkgid.Manager
	paths   []string
}{
	{"zypper", []string{"/usr/bin/zypper"}},
	{"apk", []string{"/sbin/apk", "/usr/sbin/apk", "/usr/bin/apk"}},
}

func (d *detector) linux() []ManagerInfo {
	var out []ManagerInfo
	for _, n := range natives {
		out = append(out, d.native(n))
	}
	out = append(out, d.brew(pkgid.Brew), d.nix(), d.flatpak())
	for _, r := range reservedManagers {
		if p := d.firstExecutable(r.paths...); p != "" {
			out = append(out, notUsable(r.manager,
				fmt.Sprintf("%s was found at %s, but envmgr cannot use %s yet", r.manager, p, r.manager), ""))
		}
	}
	return out
}

func (d *detector) inFamily(families []string) bool {
	for _, f := range families {
		if d.m.Distro.ID == f {
			return true
		}
		for _, like := range d.m.Distro.IDLike {
			if like == f {
				return true
			}
		}
	}
	return false
}

func (d *detector) native(n native) ManagerInfo {
	id := d.m.Distro.ID
	switch {
	case id == "nixos":
		return notUsable(n.manager, "NixOS has no imperative native package manager; use nix", "")
	case (id == "" || id == "linux") && len(d.m.Distro.IDLike) == 0:
		return notUsable(n.manager, fmt.Sprintf("the distribution is unknown (no os-release), so %s is not used", n.manager), "")
	case !d.inFamily(n.families):
		return notUsable(n.manager, fmt.Sprintf("%s is used on %s based distributions only; this is %q", n.manager, n.label, id), "")
	case d.exists(ostreeBooted):
		return notUsable(n.manager, fmt.Sprintf("immutable system (%s exists): system packages are layered with rpm-ostree, which envmgr does not use", ostreeBooted), "")
	case id == "steamos" && n.manager == pkgid.Pacman:
		return notUsable(n.manager, "SteamOS has a read-only system image: pacman changes are lost on update", "")
	case !d.sys.IsExecutable(n.path):
		return notUsable(n.manager, fmt.Sprintf("%s not found", n.path), "")
	}
	return usable(n.manager, n.path)
}

func (d *detector) nix() ManagerInfo {
	known := []string{"/nix/var/nix/profiles/default/bin/nix", d.under(d.absEnv("HOME"), ".nix-profile/bin/nix")}
	if d.m.OS == "linux" {
		known = append(known, "/run/current-system/sw/bin/nix")
	}
	if p := d.find("nix", known...); p != "" {
		return usable(pkgid.Nix, p)
	}
	return notUsable(pkgid.Nix, "nix not found", howToNix)
}

func (d *detector) brew(m pkgid.Manager) ManagerInfo {
	var known []string
	switch {
	case d.m.OS == "linux":
		known = []string{"/home/linuxbrew/.linuxbrew/bin/brew"}
	case d.m.Arch == "arm64":
		known = []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"}
	default: // Intel macOS, or an amd64 binary under Rosetta: the Intel prefix
		known = []string{"/usr/local/bin/brew", "/opt/homebrew/bin/brew"}
	}
	if p := d.find("brew", known...); p != "" {
		return usable(m, p)
	}
	return notUsable(m, "brew not found", howToBrew)
}

// cask is brew-cask: the same brew, for macOS applications.
func (d *detector) cask(brew ManagerInfo) ManagerInfo {
	brew.Manager = pkgid.BrewCask
	return brew
}

func (d *detector) flatpak() ManagerInfo {
	p := d.find("flatpak", "/usr/bin/flatpak")
	if p == "" {
		return notUsable(pkgid.Flatpak, "flatpak not found", howToFlatpak)
	}
	for _, inst := range d.flatpakInstallations() {
		if inst.dir != "" && hasFlathub(d.readSmall(d.sys.Join(inst.dir, "repo/config"))) {
			info := usable(pkgid.Flatpak, p)
			info.FlatpakScope = inst.scope
			return info
		}
	}
	return notUsable(pkgid.Flatpak, "no flathub remote is configured (envmgr never adds one)", howToFlatpak)
}

type flatpakInstallation struct{ scope, dir string }

// flatpakInstallations: the user installation first, then the system one,
// where flatpak itself puts them.
func (d *detector) flatpakInstallations() []flatpakInstallation {
	user := d.absEnv("FLATPAK_USER_DIR")
	if user == "" {
		if xdg := d.absEnv("XDG_DATA_HOME"); xdg != "" {
			user = d.sys.Join(xdg, "flatpak")
		} else {
			user = d.under(d.absEnv("HOME"), ".local/share/flatpak")
		}
	}
	system := d.absEnv("FLATPAK_SYSTEM_DIR")
	if system == "" {
		system = "/var/lib/flatpak"
	}
	return []flatpakInstallation{{"user", user}, {"system", system}}
}

func (d *detector) readSmall(path string) []byte {
	data, err := d.probe.ReadFile(path)
	if err != nil {
		return nil
	}
	if len(data) > maxReadSize {
		data = data[:maxReadSize]
	}
	return data
}

// hasFlathub reports a [remote "flathub"] group in an OSTree repo config that
// is not disabled (xa.disable=true).
func hasFlathub(config []byte) bool {
	found, inFlathub, disabled := false, false, false
	for _, line := range strings.Split(string(config), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			inFlathub = line == `[remote "flathub"]`
			found = found || inFlathub
		case inFlathub:
			key, value, ok := strings.Cut(line, "=")
			if ok && strings.TrimSpace(key) == "xa.disable" && strings.TrimSpace(value) == "true" {
				disabled = true
			}
		}
	}
	return found && !disabled
}

// Windows

func (d *detector) winget() ManagerInfo {
	if p, ok := d.sys.WingetAlias(d.env); ok {
		return usable(pkgid.Winget, p)
	}
	if p, ok := d.sys.Find(d.env, "winget"); ok {
		return usable(pkgid.Winget, p)
	}
	return notUsable(pkgid.Winget, "winget not found", howToWinget)
}

func (d *detector) choco() ManagerInfo {
	p := d.find("choco",
		d.under(d.absEnv("ChocolateyInstall"), `bin\choco.exe`),
		d.under(d.absEnv("ProgramData"), `chocolatey\bin\choco.exe`))
	if p != "" {
		return usable(pkgid.Choco, p)
	}
	return notUsable(pkgid.Choco, "choco not found", howToChoco)
}

// scoop is found only at its own script, <root>\apps\scoop\current\bin\scoop.ps1
// (root: SCOOP, else %USERPROFILE%\scoop): PATH holds only its .cmd and .ps1
// shims, and envmgr never starts a .cmd.
func (d *detector) scoop() ManagerInfo {
	root := d.absEnv("SCOOP")
	if root == "" {
		root = d.under(d.absEnv("USERPROFILE"), "scoop")
	}
	if root == "" {
		return notUsable(pkgid.Scoop, "scoop not found (neither SCOOP nor USERPROFILE is set)", howToScoop)
	}
	script := d.sys.Join(root, `apps\scoop\current\bin\scoop.ps1`)
	fi, err := d.probe.Stat(script)
	if err != nil || !fi.Mode().IsRegular() {
		return notUsable(pkgid.Scoop, fmt.Sprintf("scoop not found (%s)", shown(script)), howToScoop)
	}
	info := usable(pkgid.Scoop, script)
	info.Buckets = d.scoopBuckets(d.sys.Join(root, "buckets"))
	return info
}

// scoopBuckets lists the bucket folders; names that are not valid buckets
// (pkgid.CheckBucket) are left out, since no source can name them.
func (d *detector) scoopBuckets(dir string) []string {
	entries, err := d.probe.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if pkgid.CheckBucket(name) != nil {
			continue
		}
		if e.IsDir() || (e.Type()&fs.ModeSymlink != 0 && d.isDir(d.sys.Join(dir, name))) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
