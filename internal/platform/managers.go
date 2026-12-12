package platform

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ManagerInfo is one package manager as DetectManagers found it.
type ManagerInfo struct {
	Manager pkgid.Manager
	Path    string // the executable (scoop: scoop.ps1); set only when Usable
	Usable  bool
	// Pending: not installed yet. The plan installs it first through another
	// manager, so Path is where it will be and Usable is true only for that
	// plan. Detection never sets it.
	Pending bool     `json:",omitempty"`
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
	Stat(path string) (fs.FileInfo, error)      // follows symbolic links
	ReadDir(path string) ([]fs.DirEntry, error) // only the first maxDirEntries are used
	ReadFile(path string) ([]byte, error)       // regular files only; the first 64 KiB are used
}

// maxDirEntries caps a directory listing (scoop buckets).
const maxDirEntries = 256

// OSProbe is the Probe of this machine's file system. ReadFile and ReadDir
// never block on a FIFO or device: the file is opened without blocking and
// its type is checked on the opened file, so ReadFile reads regular files only
// and ReadDir lists directories only (at most maxDirEntries entries, sorted by
// name). It is also a LinkProbe, a DriveProbe and a SecurityProbe (the last
// two answer on Windows only).
func OSProbe() Probe { return osProbe{} }

type osProbe struct{}

func (osProbe) Stat(p string) (fs.FileInfo, error)  { return os.Stat(p) }
func (osProbe) Lstat(p string) (fs.FileInfo, error) { return os.Lstat(p) }
func (osProbe) Readlink(p string) (string, error)   { return os.Readlink(p) }

func (osProbe) ReadDir(p string) ([]fs.DirEntry, error) {
	f, fi, err := openProbed(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !fi.IsDir() {
		return nil, &fs.PathError{Op: "readdir", Path: p, Err: errNotDir}
	}
	entries, err := f.ReadDir(maxDirEntries)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

func (osProbe) ReadFile(p string) ([]byte, error) {
	f, fi, err := openProbed(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !fi.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "read", Path: p, Err: errNotRegular}
	}
	return io.ReadAll(io.LimitReader(f, maxReadSize))
}

// ErrPathRefused is matched by the errors of a path envmgr refuses to look
// at (a WSL drive mount, /proc, a link to a share...).
var ErrPathRefused = errors.New("envmgr does not look at this path")

var (
	errNotDir     = errors.New("not a directory")
	errNotRegular = errors.New("not a regular file")
	errRefused    = ErrPathRefused
)

// guardedProbe passes only the paths allow accepts to the real probe; the
// others fail without being touched (no stat of a network share or a device,
// nothing under a WSL drive mount). gate, when set, then decides with the
// probe's help and returns the path to use: on Windows it refuses a drive
// the system reports as remote (asking only the drive type), in WSL it
// resolves the links (judging each step before it is taken) and the resolved
// path is used.
type guardedProbe struct {
	inner Probe
	allow func(path string) bool
	gate  func(path string) (string, error)
}

func (g guardedProbe) admit(op, p string) (string, error) {
	if !g.allow(p) {
		return "", &fs.PathError{Op: op, Path: p, Err: errRefused}
	}
	if g.gate == nil {
		return p, nil
	}
	return g.gate(p)
}

func (g guardedProbe) Stat(p string) (fs.FileInfo, error) {
	q, err := g.admit("stat", p)
	if err != nil {
		return nil, err
	}
	return g.inner.Stat(q)
}

func (g guardedProbe) ReadDir(p string) ([]fs.DirEntry, error) {
	q, err := g.admit("readdir", p)
	if err != nil {
		return nil, err
	}
	entries, err := g.inner.ReadDir(q)
	if len(entries) > maxDirEntries {
		entries = entries[:maxDirEntries]
	}
	return entries, err
}

func (g guardedProbe) ReadFile(p string) ([]byte, error) {
	q, err := g.admit("read", p)
	if err != nil {
		return nil, err
	}
	return g.inner.ReadFile(q)
}

// cleanText: valid UTF-8 with no control, format, line separator,
// private-use or noncharacter code point (pkgid.CheckText's rule), and no
// replacement character.
func cleanText(s string) bool {
	return !strings.ContainsRune(s, utf8.RuneError) && pkgid.CheckText(s, len(s)) == nil
}

// cleanDrivePath reports a plain absolute Windows path on a drive letter,
// X:\dir\file (a trailing \ is allowed for a folder): no UNC (\\server\share)
// or device (\\?\, \\.\) form, no forward slash, no quote or wildcard, no
// stream (":" after the drive), no empty, "." or ".." element, no reserved
// device name (CON, NUL, COM1...) and only clean text. Every path it accepts
// is one internal/packages/manager's checkWindowsPath accepts, given the file
// name the driver expects.
func cleanDrivePath(p string) bool {
	if len(p) < 3 || !isLetter(p[0]) || p[1] != ':' || p[2] != '\\' {
		return false
	}
	if strings.ContainsAny(p, `"/*?<>|`) || strings.Contains(p[2:], ":") || !cleanText(p) {
		return false
	}
	rest := strings.TrimSuffix(p[3:], `\`)
	if rest == "" {
		return true
	}
	for _, elem := range strings.Split(rest, `\`) {
		if elem == "" || elem == "." || elem == ".." || reservedDeviceName(elem) {
			return false
		}
	}
	return true
}

// reservedDeviceName: CON, PRN, AUX, NUL, COM0-9, LPT0-9, CONIN$, CONOUT$,
// with any extension and trailing dots or spaces (Windows ignores them).
func reservedDeviceName(elem string) bool {
	base := strings.ToLower(strings.TrimRight(elem, ". "))
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = strings.TrimRight(base[:i], " ")
	}
	switch base {
	case "con", "prn", "aux", "nul", "conin$", "conout$":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) && base[3] >= '0' && base[3] <= '9'
}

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
// first, then on PATH (absolute entries only).
//
// Paths are judged before they are touched. In WSL nothing under a Windows
// drive mount (/mnt/<letter>, after cleaning the path) or under /proc is
// looked at, whether it comes from PATH or from a variable such as HOME, and
// every path is resolved link by link first (fsys must be a LinkProbe), so a
// link into a drive mount or through /proc/<pid>/root is refused without
// being followed; a custom automount.root in /etc/wsl.conf is not handled.
// On Windows only plain drive-letter paths (cleanDrivePath) are looked at: a
// UNC or device path is never opened, and a drive the system reports as
// remote is refused before any file on it is looked at (fsys must be a
// DriveProbe), so no network share is contacted; the symbolic links and
// junctions on a path are read (never followed) first, and one whose target
// is a share or a refused drive is refused (WindowsLinkCheck; fsys must be
// a LinkProbe). choco runs elevated, so it counts only at
// C:\ProgramData\chocolatey\bin\choco.exe, never from a variable or PATH,
// and only when CheckChoco trusts that folder.
func DetectManagers(m Machine, env []string, fsys Probe) []ManagerInfo {
	allow := func(string) bool { return true }
	var gate func(string) (string, error)
	var dr *drives
	links, _ := fsys.(LinkProbe)
	switch {
	case m.OS == "windows":
		allow = cleanDrivePath
		dr = newDrives(fsys)
		linkCheck := WindowsLinkCheck(links, dr.check)
		gate = func(p string) (string, error) {
			if err := dr.check(p); err != nil {
				return "", &fs.PathError{Op: "stat", Path: p, Err: err}
			}
			return linkCheck(p)
		}
	case m.WSL:
		allow = func(p string) bool { return !wslForbidden(p) }
		gate = WSLLinkCheck(links)
	}
	probe := guardedProbe{inner: fsys, allow: allow, gate: gate}
	d := &detector{m: m, env: shell.CleanEnviron(env), probe: probe, raw: fsys, drives: dr,
		sys: execpath.System{GOOS: m.OS, Stat: probe.Stat}}
	switch {
	case m.OS == "windows":
		d.sys.SkipDir = func(dir string) bool { return !cleanDrivePath(dir) || dr.check(dir) != nil }
	case m.WSL:
		d.sys.SkipDir = wslForbidden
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
	m      Machine
	env    []string
	probe  Probe   // guarded
	raw    Probe   // the caller's probe (CheckChoco reads fixed paths itself)
	drives *drives // windows only
	sys    execpath.System
}

// driveWhy explains a refused drive of a Windows path, or "".
func (d *detector) driveWhy(p string) string {
	if d.drives == nil {
		return ""
	}
	if err := d.drives.check(p); err != nil {
		return strings.TrimPrefix(err.Error(), ErrDriveRefused.Error()+": ")
	}
	return ""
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

// shown returns s for a message, quoted with Go escapes unless it is clean
// text (cleanText: no control, format, line or paragraph separator,
// private-use or noncharacter code point, valid UTF-8). s may come from an
// environment variable.
func shown(s string) string {
	if !cleanText(s) {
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
		if d.m.Privilege.Root && !d.brewAllowsRoot() {
			return notUsable(m, fmt.Sprintf("brew was found at %s, but Homebrew refuses to run as root; run envmgr as a normal user", p), "")
		}
		return usable(m, p)
	}
	return notUsable(m, "brew not found", howToBrew)
}

// brewAllowsRoot mirrors Homebrew's own exception: it runs as root only
// inside a Docker or Podman container.
func (d *detector) brewAllowsRoot() bool {
	return d.m.OS == "linux" && (d.exists("/.dockerenv") || d.exists("/run/.containerenv"))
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

// notDrivePath explains a Windows folder variable that envmgr does not use.
func notDrivePath(name, value string) string {
	return fmt.Sprintf(`%s is %s, not a plain drive-letter path (X:\...): envmgr does not look there`, name, shown(value))
}

// winget: the app execution alias at its fixed path, else winget.exe on PATH
// (only .exe: the driver runs winget.exe and nothing else).
// The LOCALAPPDATA value itself is judged (a join could clean "..").
func (d *detector) winget() ManagerInfo {
	local := d.absEnv("LOCALAPPDATA")
	badLocal := local != "" && !cleanDrivePath(local)
	if !badLocal {
		if p, ok := d.sys.WingetAlias(d.env); ok {
			return usable(pkgid.Winget, p)
		}
	}
	exeOnly := append(append([]string(nil), d.env...), "PATHEXT=.EXE")
	if p, ok := d.sys.Find(exeOnly, "winget"); ok {
		return usable(pkgid.Winget, p)
	}
	if badLocal {
		return notUsable(pkgid.Winget, "winget not found; "+notDrivePath("LOCALAPPDATA", local), "")
	}
	if why := d.driveWhy(local); local != "" && why != "" {
		return notUsable(pkgid.Winget, fmt.Sprintf("winget not found; LOCALAPPDATA is %s and %s: envmgr does not look there", shown(local), why), "")
	}
	return notUsable(pkgid.Winget, "winget not found", howToWinget)
}

// chocoPath is the one place envmgr runs choco from. choco needs an elevated
// terminal, and a user can set ChocolateyInstall, ProgramData and PATH (a user
// variable overrides the machine one), so none of them is used: like the
// Linux root managers, choco counts only at this literal path.
const chocoPath = `C:\ProgramData\chocolatey\bin\choco.exe`

// The folder must also be one only administrators can change (CheckChoco):
// otherwise a standard user could have made it.
func (d *detector) choco() ManagerInfo {
	if why := d.driveWhy(chocoPath); why != "" {
		return notUsable(pkgid.Choco, fmt.Sprintf("choco is not looked for at %s: %s", chocoPath, why), "")
	}
	if d.sys.IsExecutable(chocoPath) {
		if err := checkChoco(d.raw, d.drives); err != nil {
			why := strings.TrimPrefix(err.Error(), ErrChocoUntrusted.Error()+": ")
			return notUsable(pkgid.Choco, fmt.Sprintf(
				"choco at %s is not used: %s (envmgr runs choco elevated, so only administrators may be able to change its folder)", chocoPath, why), "")
		}
		return usable(pkgid.Choco, chocoPath)
	}
	// Found elsewhere: say why it is not used instead of offering an install.
	elsewhere := d.find("choco",
		d.under(d.absEnv("ChocolateyInstall"), `bin\choco.exe`),
		d.under(d.absEnv("ProgramData"), `chocolatey\bin\choco.exe`))
	if elsewhere != "" {
		return notUsable(pkgid.Choco, fmt.Sprintf(
			"choco was found at %s, but envmgr runs choco elevated and only from %s", shown(elsewhere), chocoPath), "")
	}
	return notUsable(pkgid.Choco, "choco not found", howToChoco)
}

// scoop is found only at its own script, <root>\apps\scoop\current\bin\scoop.ps1
// (root: SCOOP, else %USERPROFILE%\scoop): PATH holds only its .cmd and .ps1
// shims, and envmgr never starts a .cmd. A root that is not a plain
// drive-letter path is not used (and not touched).
func (d *detector) scoop() ManagerInfo {
	var root string
	if v := d.absEnv("SCOOP"); v != "" {
		if !cleanDrivePath(v) {
			return notUsable(pkgid.Scoop, notDrivePath("SCOOP", v), "")
		}
		root = v
	} else if v := d.absEnv("USERPROFILE"); v != "" {
		if !cleanDrivePath(v) {
			return notUsable(pkgid.Scoop, notDrivePath("USERPROFILE", v), "")
		}
		root = d.sys.Join(v, "scoop")
	}
	if root == "" {
		return notUsable(pkgid.Scoop, "scoop not found (neither SCOOP nor USERPROFILE is set)", howToScoop)
	}
	if why := d.driveWhy(root); why != "" {
		return notUsable(pkgid.Scoop, fmt.Sprintf("scoop is not looked for in %s: %s", shown(root), why), "")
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
