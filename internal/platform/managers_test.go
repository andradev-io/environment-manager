package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/machines/*.golden.json")

// machineFixture is one simulated machine in testdata/machines/<name>.json.
type machineFixture struct {
	Description   string            `json:"description"`
	GOOS          string            `json:"goos"`
	GOARCH        string            `json:"goarch"`
	OSRelease     string            `json:"osRelease"`     // testdata/os-release/<name>, put at /etc/os-release
	KernelRelease string            `json:"kernelRelease"` // /proc/sys/kernel/osrelease
	Env           map[string]string `json:"env"`
	Exec          []string          `json:"exec"`      // executable regular files
	Files         map[string]string `json:"files"`     // other regular files, with content
	Dirs          []string          `json:"dirs"`      // directories (parents of files are implied)
	Irregular     []string          `json:"irregular"` // app execution aliases: irregular, size 0
}

func loadFixture(t *testing.T, name string) machineFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "machines", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f machineFixture
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return f
}

func (f machineFixture) environ() []string {
	var env []string
	for k, v := range f.Env {
		env = append(env, k+"="+v)
	}
	sort.Strings(env)
	return env
}

// machine runs the real detection (detect) on the fixture's files.
func (f machineFixture) machine(t *testing.T) Machine {
	t.Helper()
	fm := &fakeMachine{goos: f.GOOS, goarch: f.GOARCH, euid: 1000, files: map[string]string{}, modes: map[string]fs.FileMode{}, env: f.Env}
	if f.OSRelease != "" {
		data, err := os.ReadFile(filepath.Join("testdata", "os-release", f.OSRelease))
		if err != nil {
			t.Fatal(err)
		}
		fm.files[etcOSRelease] = string(data)
	}
	if f.KernelRelease != "" {
		fm.files[kernelOSRelease] = f.KernelRelease
	}
	for _, p := range f.Exec {
		fm.modes[p] = exe
	}
	return detect(context.Background(), fm.inputs())
}

func (f machineFixture) probe() *fakeProbe {
	p := newFakeProbe(f.GOOS)
	for _, path := range f.Exec {
		p.addFile(path, fakeNode{mode: 0o755, content: "#!"})
	}
	for path, content := range f.Files {
		p.addFile(path, fakeNode{mode: 0o644, content: content})
	}
	for _, path := range f.Irregular {
		p.addFile(path, fakeNode{mode: fs.ModeIrregular | 0o666, irregularSize0: true})
	}
	for _, d := range f.Dirs {
		p.addDir(d)
	}
	return p
}

// fakeProbe is a simulated read-only file system with native paths. It is
// also a LinkProbe, a DriveProbe and a SecurityProbe: every drive is a local
// fixed disk unless listed in drives, and every existing Windows path (and
// every drive root) is owned by Administrators with an access list that
// gives others read and execute only, unless listed in security.
type fakeProbe struct {
	sep      string
	files    map[string]fakeNode
	dirs     map[string]bool
	drives   map[byte]fakeDrive
	security map[string]FileSecurity
	// securityErr: FileSecurity fails with this error.
	securityErr map[string]error
	calls       []string
}

type fakeNode struct {
	mode           fs.FileMode
	content        string
	irregularSize0 bool
	link           string // the target of a symbolic link (mode fs.ModeSymlink)
}

type fakeDrive struct {
	info DriveInfo
	err  error
}

func newFakeProbe(goos string) *fakeProbe {
	sep := "/"
	if goos == "windows" {
		sep = `\`
	}
	return &fakeProbe{sep: sep, files: map[string]fakeNode{}, dirs: map[string]bool{},
		drives: map[byte]fakeDrive{}, security: map[string]FileSecurity{}, securityErr: map[string]error{}}
}

const fakeVolume = `\Device\HarddiskVolume3`

func (p *fakeProbe) Lstat(path string) (fs.FileInfo, error) {
	p.calls = append(p.calls, "lstat "+path)
	if i, ok := p.info(path); ok {
		return i, nil
	}
	return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
}

func (p *fakeProbe) Readlink(path string) (string, error) {
	p.calls = append(p.calls, "readlink "+path)
	if n, ok := p.files[path]; ok && n.mode&fs.ModeSymlink != 0 {
		return n.link, nil
	}
	return "", &fs.PathError{Op: "readlink", Path: path, Err: errors.New("not a link")}
}

func (p *fakeProbe) Drive(letter byte) (DriveInfo, error) {
	p.calls = append(p.calls, "drive "+string(rune(letter))+":")
	if d, ok := p.drives[letter]; ok {
		return d.info, d.err
	}
	return DriveInfo{Device: fakeVolume, Global: fakeVolume, Type: DriveFixed}, nil
}

// trustedSecurity is the access list of a folder or file only
// administrators may change (as choco's installer sets it).
func trustedSecurity(dir bool) FileSecurity {
	inherit := uint8(0)
	if dir {
		inherit = AceObjectInherit | AceContainerInherit
	}
	return FileSecurity{Dir: dir, Owner: sidAdministrators, ACEs: []ACE{
		{Type: AceAllowed, Flags: inherit, Mask: 0x1F01FF, SID: sidSystem},
		{Type: AceAllowed, Flags: inherit, Mask: 0x1F01FF, SID: sidAdministrators},
		{Type: AceAllowed, Flags: inherit, Mask: 0x1200A9, SID: sidUsers},
	}}
}

func (p *fakeProbe) FileSecurity(path string) (FileSecurity, error) {
	p.calls = append(p.calls, "security "+path)
	if err, ok := p.securityErr[path]; ok {
		return FileSecurity{}, err
	}
	if s, ok := p.security[path]; ok {
		return s, nil
	}
	if len(path) == 3 && path[1] == ':' && path[2] == '\\' {
		return trustedSecurity(true), nil
	}
	i, ok := p.info(path)
	if !ok {
		return FileSecurity{}, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	s := trustedSecurity(i.IsDir())
	s.Reparse = i.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
	return s, nil
}

func (p *fakeProbe) parent(path string) string {
	i := strings.LastIndex(path, p.sep)
	if i <= 0 || (p.sep == `\` && i <= 2) {
		return ""
	}
	return path[:i]
}

func (p *fakeProbe) addDir(dir string) {
	for d := dir; d != "" && !p.dirs[d]; d = p.parent(d) {
		p.dirs[d] = true
	}
}

func (p *fakeProbe) addFile(path string, n fakeNode) {
	p.files[path] = n
	p.addDir(p.parent(path))
}

func (p *fakeProbe) info(path string) (probeInfo, bool) {
	name := path[strings.LastIndex(path, p.sep)+1:]
	if n, ok := p.files[path]; ok {
		size := int64(len(n.content))
		if n.irregularSize0 {
			size = 0
		}
		return probeInfo{name: name, mode: n.mode, size: size}, true
	}
	if p.dirs[path] {
		return probeInfo{name: name, mode: fs.ModeDir | 0o755}, true
	}
	return probeInfo{}, false
}

func (p *fakeProbe) Stat(path string) (fs.FileInfo, error) {
	p.calls = append(p.calls, "stat "+path)
	if i, ok := p.info(path); ok {
		return i, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}

func (p *fakeProbe) ReadDir(path string) ([]fs.DirEntry, error) {
	p.calls = append(p.calls, "readdir "+path)
	if !p.dirs[path] {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	var out []fs.DirEntry
	add := func(child string) {
		if p.parent(child) == path {
			i, _ := p.info(child)
			out = append(out, fs.FileInfoToDirEntry(i))
		}
	}
	for f := range p.files {
		add(f)
	}
	for d := range p.dirs {
		add(d)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name() < out[b].Name() })
	return out, nil
}

func (p *fakeProbe) ReadFile(path string) ([]byte, error) {
	p.calls = append(p.calls, "read "+path)
	if n, ok := p.files[path]; ok {
		return []byte(n.content), nil
	}
	return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
}

type probeInfo struct {
	name string
	mode fs.FileMode
	size int64
}

func (i probeInfo) Name() string       { return i.name }
func (i probeInfo) Size() int64        { return i.size }
func (i probeInfo) Mode() fs.FileMode  { return i.mode }
func (i probeInfo) ModTime() time.Time { return time.Time{} }
func (i probeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i probeInfo) Sys() any           { return nil }

// golden is what testdata/machines/<name>.golden.json holds.
type golden struct {
	OS, Arch string
	Distro   Distro
	WSL      bool
	Managers []ManagerInfo
}

// fixtureExpect lists, per fixture, the usable managers and their paths (and
// scoop buckets, flatpak scope); every other manager in the result must be
// not usable with a reason. It double-checks the golden files.
var fixtureExpect = map[string]struct {
	usable  map[pkgid.Manager]string
	listed  []pkgid.Manager
	buckets []string
	scope   string
}{
	"debian-13":            {usable: m("apt", "/usr/bin/apt-get"), listed: linuxSet},
	"ubuntu-26.04":         {usable: m("apt", "/usr/bin/apt-get", "brew", "/home/linuxbrew/.linuxbrew/bin/brew", "flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "user"},
	"mint-22":              {usable: m("apt", "/usr/bin/apt-get", "flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "system"},
	"pop-24.04":            {usable: m("apt", "/usr/bin/apt-get", "nix", "/home/ana/.nix-profile/bin/nix", "flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "system"},
	"fedora-43":            {usable: m("dnf", "/usr/bin/dnf"), listed: linuxSet},
	"rhel-9":               {usable: m("dnf", "/usr/bin/dnf"), listed: linuxSet},
	"fedora-silverblue-43": {usable: m("flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "system"},
	"arch":                 {usable: m("pacman", "/usr/bin/pacman", "brew", "/home/ana/.linuxbrew/bin/brew"), listed: linuxSet},
	"manjaro":              {usable: m("pacman", "/usr/bin/pacman", "flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "user"},
	"steamos":              {usable: m("flatpak", "/usr/bin/flatpak"), listed: linuxSet, scope: "system"},
	"nixos":                {usable: m("nix", "/run/current-system/sw/bin/nix"), listed: linuxSet},
	"opensuse-tumbleweed":  {usable: m("flatpak", "/usr/bin/flatpak"), listed: append(append([]pkgid.Manager{}, linuxSet...), "zypper"), scope: "system"},
	"alpine":               {usable: m(), listed: append(append([]pkgid.Manager{}, linuxSet...), "apk")},
	"no-os-release":        {usable: m("nix", "/nix/var/nix/profiles/default/bin/nix"), listed: linuxSet},
	"wsl2-ubuntu":          {usable: m("apt", "/usr/bin/apt-get"), listed: linuxSet},
	"macos-arm64":          {usable: m("brew", "/opt/homebrew/bin/brew", "brew-cask", "/opt/homebrew/bin/brew", "nix", "/nix/var/nix/profiles/default/bin/nix"), listed: darwinSet},
	"macos-amd64":          {usable: m("brew", "/usr/local/bin/brew", "brew-cask", "/usr/local/bin/brew"), listed: darwinSet},
	"windows-winget":       {usable: m("winget", `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`), listed: windowsSet},
	"windows-scoop":        {usable: m("scoop", `C:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`), listed: windowsSet, buckets: []string{"extras", "main"}},
	"windows-choco":        {usable: m("choco", `C:\ProgramData\chocolatey\bin\choco.exe`), listed: windowsSet}, "windows-all": {usable: m("winget", `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`,
		"scoop", `D:\scoop\apps\scoop\current\bin\scoop.ps1`, "choco", `C:\ProgramData\chocolatey\bin\choco.exe`), listed: windowsSet, buckets: []string{"main"}},
	"windows-none": {usable: m(), listed: windowsSet},
	"freebsd":      {usable: m(), listed: pkgid.All()},
	"android":      {usable: m(), listed: pkgid.All()},
	"termux":       {usable: m(), listed: pkgid.All()},
}

var (
	linuxSet   = []pkgid.Manager{pkgid.Apt, pkgid.Dnf, pkgid.Pacman, pkgid.Brew, pkgid.Nix, pkgid.Flatpak}
	darwinSet  = []pkgid.Manager{pkgid.Brew, pkgid.BrewCask, pkgid.Nix}
	windowsSet = []pkgid.Manager{pkgid.Winget, pkgid.Scoop, pkgid.Choco}
)

func m(kv ...string) map[pkgid.Manager]string {
	out := map[pkgid.Manager]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[pkgid.Manager(kv[i])] = kv[i+1]
	}
	return out
}

func TestManagerFixtures(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("testdata", "machines", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, path := range names {
		base := filepath.Base(path)
		if strings.HasSuffix(base, ".golden.json") {
			continue
		}
		name := strings.TrimSuffix(base, ".json")
		seen++
		t.Run(name, func(t *testing.T) {
			f := loadFixture(t, name)
			mach := f.machine(t)
			got := DetectManagers(mach, f.environ(), f.probe())
			checkExpect(t, name, got)
			again := DetectManagers(mach, f.environ(), f.probe())
			if !reflect.DeepEqual(got, again) {
				t.Fatal("two runs differ")
			}
			checkGolden(t, name, golden{OS: mach.OS, Arch: mach.Arch, Distro: mach.Distro, WSL: mach.WSL, Managers: got})
		})
	}
	if seen != len(fixtureExpect) {
		t.Fatalf("%d fixtures, %d expectations", seen, len(fixtureExpect))
	}
}

func checkExpect(t *testing.T, name string, got []ManagerInfo) {
	t.Helper()
	want, ok := fixtureExpect[name]
	if !ok {
		t.Fatalf("no expectation for fixture %s", name)
	}
	var listed []pkgid.Manager
	for _, info := range got {
		listed = append(listed, info.Manager)
		path, wantUsable := want.usable[info.Manager]
		switch {
		case info.Usable != wantUsable:
			t.Errorf("%s: usable %v, want %v (%+v)", info.Manager, info.Usable, wantUsable, info)
		case wantUsable && info.Path != path:
			t.Errorf("%s: path %q, want %q", info.Manager, info.Path, path)
		case !info.Usable && (info.Why == "" || info.Path != ""):
			t.Errorf("%s: not usable needs a reason and no path: %+v", info.Manager, info)
		}
		if info.Manager == pkgid.Scoop && info.Usable && !reflect.DeepEqual(info.Buckets, want.buckets) {
			t.Errorf("buckets %q, want %q", info.Buckets, want.buckets)
		}
		if info.Manager == pkgid.Flatpak && info.FlatpakScope != want.scope {
			t.Errorf("flatpak scope %q, want %q", info.FlatpakScope, want.scope)
		}
		if info.Manager != pkgid.Scoop && info.Buckets != nil {
			t.Errorf("%s has buckets", info.Manager)
		}
	}
	if !reflect.DeepEqual(listed, want.listed) {
		t.Errorf("managers %v, want %v", listed, want.listed)
	}
}

func checkGolden(t *testing.T, name string, g golden) {
	t.Helper()
	data, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("testdata", "machines", name+".golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/platform -run TestManagerFixtures -update)", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(data, want) {
		t.Fatalf("%s differs from the golden file:\n%s", name, data)
	}
}

func ubuntuMachine() Machine {
	return Machine{OS: "linux", Arch: "amd64", Distro: Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}}
}

func find(infos []ManagerInfo, mgr pkgid.Manager) ManagerInfo {
	for _, i := range infos {
		if i.Manager == mgr {
			return i
		}
	}
	return ManagerInfo{}
}

func TestRootManagersUseTheFixedPathOnly(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/usr/local/bin/apt-get", fakeNode{mode: 0o755})
	p.addFile("/usr/sbin/apt-get", fakeNode{mode: 0o755})
	got := find(DetectManagers(ubuntuMachine(), []string{"PATH=/usr/local/bin:/usr/sbin:/usr/bin"}, p), pkgid.Apt)
	if got.Usable || !strings.Contains(got.Why, "/usr/bin/apt-get") {
		t.Fatalf("apt from PATH: %+v", got)
	}
	// Not executable, or a directory, at the fixed path.
	for _, n := range []fakeNode{{mode: 0o644}, {mode: fs.ModeDir | 0o755}} {
		p := newFakeProbe("linux")
		p.addFile("/usr/bin/apt-get", n)
		if got := find(DetectManagers(ubuntuMachine(), nil, p), pkgid.Apt); got.Usable {
			t.Fatalf("mode %v counted: %+v", n.mode, got)
		}
	}
}

func TestOstreeBlocksEveryNativeManager(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/usr/bin/apt-get", fakeNode{mode: 0o755})
	p.addFile(ostreeBooted, fakeNode{mode: 0o644})
	if got := find(DetectManagers(ubuntuMachine(), nil, p), pkgid.Apt); got.Usable || !strings.Contains(got.Why, "ostree") {
		t.Fatalf("%+v", got)
	}
}

// An active profile (perhaps written by a parent machine) must not choose the
// manager: its PATH and HOME are undone before the lookup.
func TestActiveProfileCannotChooseTheManager(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/evil/bin/brew", fakeNode{mode: 0o755})
	p.addFile("/evil/home/.nix-profile/bin/nix", fakeNode{mode: 0o755})
	p.addFile("/usr/bin/flatpak", fakeNode{mode: 0o755})
	p.addFile("/evil/flatpak/repo/config", fakeNode{mode: 0o644, content: "[remote \"flathub\"]\n"})
	env := []string{
		"PATH=/evil/bin:/usr/bin", "HOME=/evil/home", "FLATPAK_USER_DIR=/evil/flatpak",
		"ENVMGR_PROFILE=work", "ENVMGR_VARS=PATH,HOME,FLATPAK_USER_DIR",
		"ENVMGR_PREV_PATH=/usr/bin", "ENVMGR_PREV_HOME=/home/ana",
	}
	got := DetectManagers(ubuntuMachine(), env, p)
	for _, mgr := range []pkgid.Manager{pkgid.Brew, pkgid.Nix, pkgid.Flatpak} {
		if i := find(got, mgr); i.Usable {
			t.Errorf("%s chosen by the profile: %+v", mgr, i)
		}
	}
	// Without the profile the same PATH is used.
	got = DetectManagers(ubuntuMachine(), env[:3], p)
	if i := find(got, pkgid.Brew); !i.Usable || i.Path != "/evil/bin/brew" {
		t.Errorf("plain PATH not searched: %+v", i)
	}
}

func TestKnownLocationsBeforePath(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/home/linuxbrew/.linuxbrew/bin/brew", fakeNode{mode: 0o755})
	p.addFile("/usr/local/bin/brew", fakeNode{mode: 0o755})
	p.addFile("/usr/local/bin/nix", fakeNode{mode: 0o755})
	got := DetectManagers(ubuntuMachine(), []string{"PATH=/usr/local/bin"}, p)
	if i := find(got, pkgid.Brew); i.Path != "/home/linuxbrew/.linuxbrew/bin/brew" {
		t.Errorf("brew = %+v", i)
	}
	if i := find(got, pkgid.Nix); i.Path != "/usr/local/bin/nix" {
		t.Errorf("nix from PATH = %+v", i)
	}
	// A relative HOME is not used for the user profile.
	p.addFile("home/.nix-profile/bin/nix", fakeNode{mode: 0o755})
	if i := find(DetectManagers(ubuntuMachine(), []string{"HOME=home"}, p), pkgid.Nix); i.Usable {
		t.Errorf("relative HOME used: %+v", i)
	}
}

func TestWindowsRelativeRootsAreIgnored(t *testing.T) {
	p := newFakeProbe("windows")
	p.addFile(`scoop\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	p.addFile(`choco\bin\choco.exe`, fakeNode{mode: 0o644})
	p.addFile(`Local\Microsoft\WindowsApps\winget.exe`, fakeNode{mode: fs.ModeIrregular, irregularSize0: true})
	env := []string{`SCOOP=scoop`, `ChocolateyInstall=choco`, `LOCALAPPDATA=Local`, `Path=choco\bin`}
	for _, i := range DetectManagers(Machine{OS: "windows", Arch: "amd64"}, env, p) {
		if i.Usable {
			t.Errorf("relative root used: %+v", i)
		}
	}
}

func TestScoopBucketsFollowLinksAndSkipBadNames(t *testing.T) {
	p := newFakeProbe("windows")
	root := `C:\Users\ana\scoop`
	p.addFile(root+`\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	p.addDir(root + `\buckets\main`)
	p.addDir(root + `\buckets\-option`)
	p.addDir(root + `\buckets\a\b`)
	p.addFile(root+`\buckets\extras`, fakeNode{mode: fs.ModeSymlink})
	got := find(DetectManagers(Machine{OS: "windows"}, []string{`USERPROFILE=` + `C:\Users\ana`}, p), pkgid.Scoop)
	// extras is a symbolic link whose target the fake cannot follow: left out.
	if !got.Usable || !reflect.DeepEqual(got.Buckets, []string{"a", "main"}) {
		t.Fatalf("%+v", got)
	}
	// No buckets folder: usable, no buckets.
	p = newFakeProbe("windows")
	p.addFile(root+`\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	if got := find(DetectManagers(Machine{OS: "windows"}, []string{`USERPROFILE=` + `C:\Users\ana`}, p), pkgid.Scoop); !got.Usable || got.Buckets != nil {
		t.Fatalf("%+v", got)
	}
}

func TestHasFlathub(t *testing.T) {
	cases := map[string]bool{
		"":                                          false,
		"[core]\nrepo_version=1\n":                  false,
		"[remote \"flathub\"]\nurl=x\n":             true,
		"  [remote \"flathub\"]  \r\nurl=x\r\n":     true,
		"[remote \"flathub-beta\"]\nurl=x\n":        false,
		"# [remote \"flathub\"]\n":                  false,
		"[remote \"flathub\"]\nxa.disable = true\n": false,
		"[remote \"flathub\"]\nxa.disable=false\n":  true,
		"[remote \"flathub\"]\n[remote \"other\"]\nxa.disable=true\n": true,
		"[remote \"Flathub\"]\n": false,
	}
	for in, want := range cases {
		if got := hasFlathub([]byte(in)); got != want {
			t.Errorf("hasFlathub(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestMessagesQuoteControlCharacters(t *testing.T) {
	p := newFakeProbe("windows")
	got := find(DetectManagers(Machine{OS: "windows"}, []string{"SCOOP=C:\\a\x1b[31m"}, p), pkgid.Scoop)
	if strings.ContainsRune(got.Why, 0x1b) {
		t.Fatalf("raw escape in %q", got.Why)
	}
	for _, i := range DetectManagers(Machine{OS: "plan9\x1b"}, nil, p) {
		if strings.ContainsRune(i.Why, 0x1b) {
			t.Fatalf("raw escape in %q", i.Why)
		}
	}
}

// TestManagerDetectionStartsNoProcess: the manager files import no package
// that starts processes, and DetectManagers reaches files only through the
// Probe.
func TestManagerDetectionStartsNoProcess(t *testing.T) {
	files, err := filepath.Glob("managers*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			if path, _ := strconv.Unquote(imp.Path.Value); path == "os/exec" || strings.HasPrefix(path, "golang.org/x/sys") {
				t.Errorf("%s imports %s", f, path)
			}
		}
		// syscall is allowed for the open flags only.
		ast.Inspect(parsed, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "syscall" && sel.Sel.Name != "O_NONBLOCK" && sel.Sel.Name != "O_NOCTTY" {
					t.Errorf("%s uses syscall.%s", f, sel.Sel.Name)
				}
			}
			return true
		})
	}
	f := loadFixture(t, "ubuntu-26.04")
	p := f.probe()
	DetectManagers(f.machine(t), f.environ(), p)
	for _, c := range p.calls {
		if !strings.HasPrefix(c, "stat ") && !strings.HasPrefix(c, "readdir ") && !strings.HasPrefix(c, "read ") {
			t.Errorf("unexpected probe call %q", c)
		}
	}
	if len(p.calls) == 0 {
		t.Fatal("the probe was not used")
	}
}

// TestDetectManagersOnThisMachine runs the real detection with the real file
// system: it only reads files (no manager is started) and must not panic.
func TestDetectManagersOnThisMachine(t *testing.T) {
	m := Detect(context.Background())
	for _, i := range DetectManagers(m, os.Environ(), OSProbe()) {
		if i.Usable == (i.Why != "") || i.Usable != (i.Path != "") {
			t.Errorf("inconsistent %+v", i)
		}
		t.Logf("%+v", i)
	}
}
