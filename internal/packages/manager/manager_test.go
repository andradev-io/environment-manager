package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/*.golden.json")

const testSystemRoot = `C:\Windows`

// infos are usable managers as DetectManagers reports them.
var infos = map[pkgid.Manager]platform.ManagerInfo{
	pkgid.Apt:      {Manager: pkgid.Apt, Path: "/usr/bin/apt-get", Usable: true},
	pkgid.Dnf:      {Manager: pkgid.Dnf, Path: "/usr/bin/dnf", Usable: true},
	pkgid.Pacman:   {Manager: pkgid.Pacman, Path: "/usr/bin/pacman", Usable: true},
	pkgid.Brew:     {Manager: pkgid.Brew, Path: "/opt/homebrew/bin/brew", Usable: true},
	pkgid.BrewCask: {Manager: pkgid.BrewCask, Path: "/opt/homebrew/bin/brew", Usable: true},
	pkgid.Winget:   {Manager: pkgid.Winget, Path: `C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, Usable: true},
	pkgid.Scoop:    {Manager: pkgid.Scoop, Path: `C:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`, Usable: true, Buckets: []string{"extras", "main"}},
	pkgid.Choco:    {Manager: pkgid.Choco, Path: `C:\ProgramData\chocolatey\bin\choco.exe`, Usable: true},
	pkgid.Nix:      {Manager: pkgid.Nix, Path: "/nix/var/nix/profiles/default/bin/nix", Usable: true},
	pkgid.Flatpak:  {Manager: pkgid.Flatpak, Path: "/usr/bin/flatpak", Usable: true, FlatpakScope: "user"},
}

// sources are a valid source per manager.
var sources = map[pkgid.Manager]catalog.Source{
	pkgid.Apt:      {ID: "ripgrep"},
	pkgid.Dnf:      {ID: "ripgrep"},
	pkgid.Pacman:   {ID: "ripgrep"},
	pkgid.Brew:     {ID: "ripgrep"},
	pkgid.BrewCask: {ID: "firefox"},
	pkgid.Winget:   {ID: "BurntSushi.ripgrep.MSVC"},
	pkgid.Scoop:    {ID: "ripgrep", Bucket: "main"},
	pkgid.Choco:    {ID: "ripgrep"},
	pkgid.Nix:      {ID: "ripgrep"},
	pkgid.Flatpak:  {ID: "org.mozilla.firefox"},
}

type namedMode struct {
	name string
	mode Mode
}

var modes = []namedMode{
	{"default", Mode{}},
	{"ask", Mode{Ask: true}},
	{"agreements", Mode{AcceptAgreements: true}},
	{"repo-keys", Mode{AcceptRepoKeys: true}},
	{"ask+agreements+repo-keys", Mode{Ask: true, AcceptAgreements: true, AcceptRepoKeys: true}},
	{"unattended", Mode{Unattended: true}},
	{"unattended+agreements", Mode{Unattended: true, AcceptAgreements: true}},
	{"unattended+repo-keys", Mode{Unattended: true, AcceptRepoKeys: true}},
	{"unattended+agreements+repo-keys", Mode{Unattended: true, AcceptAgreements: true, AcceptRepoKeys: true}},
	{"unattended+ask", Mode{Unattended: true, Ask: true}},
}

func driver(t *testing.T, m pkgid.Manager) Driver {
	t.Helper()
	d, err := For(m, Config{SystemRoot: testSystemRoot})
	if err != nil {
		t.Fatalf("For(%s): %v", m, err)
	}
	if d.Name() != m {
		t.Fatalf("For(%s).Name() = %s", m, d.Name())
	}
	return d
}

type goldenCommand struct {
	Path    string   `json:"path,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"`
	Elevate bool     `json:"elevate,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// TestGoldenArgv: the argv of every manager in every mode (section 3.5).
func TestGoldenArgv(t *testing.T) {
	for _, m := range pkgid.All() {
		t.Run(string(m), func(t *testing.T) {
			d := driver(t, m)
			out := map[string]goldenCommand{}
			for _, nm := range modes {
				c, err := d.Install(infos[m], sources[m], nm.mode)
				if err != nil {
					out[nm.name] = goldenCommand{Error: err.Error()}
					continue
				}
				out[nm.name] = goldenCommand{Path: c.Path, Args: c.Args, Env: c.Env, Elevate: c.Elevate, Notes: c.Notes}
			}
			data, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, '\n')
			path := filepath.Join("testdata", string(m)+".golden.json")
			if *updateGolden {
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
			if !bytes.Equal(data, want) {
				t.Errorf("%s differs from %s:\n%s", m, path, data)
			}
		})
	}
}

func has(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// TestFlagsOnlyUnderTheirModes restates the Mode conditions of section 3.5
// independently of the goldens.
func TestFlagsOnlyUnderTheirModes(t *testing.T) {
	type rule struct {
		m     pkgid.Manager
		flag  string
		want  func(Mode) bool
		inEnv bool
	}
	notAsk := func(md Mode) bool { return !md.Ask }
	rules := []rule{
		{pkgid.Apt, "-y", notAsk, false},
		{pkgid.Dnf, "-y", func(md Mode) bool { return md.AcceptRepoKeys && !md.Ask }, false},
		{pkgid.Pacman, "--noconfirm", func(md Mode) bool { return md.AcceptRepoKeys && !md.Ask }, false},
		{pkgid.Brew, "HOMEBREW_NO_ASK=1", notAsk, true},
		{pkgid.BrewCask, "HOMEBREW_NO_ASK=1", notAsk, true},
		{pkgid.Brew, "HOMEBREW_NO_INSTALL_UPGRADE=1", func(Mode) bool { return true }, true},
		{pkgid.Winget, "--silent", func(md Mode) bool { return md.Unattended }, false},
		{pkgid.Winget, "--disable-interactivity", func(md Mode) bool { return md.Unattended }, false},
		{pkgid.Winget, "--accept-package-agreements", func(md Mode) bool { return md.AcceptAgreements }, false},
		{pkgid.Winget, "--accept-source-agreements", func(md Mode) bool { return md.AcceptAgreements }, false},
		{pkgid.Scoop, "-NonInteractive", func(md Mode) bool { return md.Unattended }, false},
		{pkgid.Choco, "-y", func(md Mode) bool { return md.AcceptAgreements && !md.Ask }, false},
		{pkgid.Flatpak, "-y", notAsk, false},
		{pkgid.Flatpak, "--noninteractive", func(md Mode) bool { return md.Unattended }, false},
	}
	for _, r := range rules {
		d := driver(t, r.m)
		for _, nm := range modes {
			c, err := d.Install(infos[r.m], sources[r.m], nm.mode)
			if nm.mode.Unattended && nm.mode.Ask {
				if !errors.Is(err, ErrUnsafe) {
					t.Errorf("%s %s: err = %v, want ErrUnsafe", r.m, nm.name, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s %s: %v", r.m, nm.name, err)
			}
			list := c.Args
			if r.inEnv {
				list = c.Env
			}
			if got, want := has(list, r.flag), r.want(nm.mode); got != want {
				t.Errorf("%s %s: %s present = %v, want %v (%q %q)", r.m, nm.name, r.flag, got, want, c.Args, c.Env)
			}
		}
	}
}

// TestNeverFlags: flags the plan forbids never appear, in any mode.
func TestNeverFlags(t *testing.T) {
	never := map[pkgid.Manager][]string{
		pkgid.Dnf:    {"--allowerasing", "--nogpgcheck", "--assumeyes"},
		pkgid.Pacman: {"-Sy", "-Syu", "-y", "--overwrite"},
		pkgid.Apt:    {"--allow-unauthenticated", "--force-yes", "--allow-remove-essential"},
		pkgid.Scoop:  {"-ExecutionPolicy", "-Command", "-EncodedCommand"},
		pkgid.Choco:  {"--force", "--ignore-checksums", "-f"},
		pkgid.Nix:    {"--impure"},
	}
	for m, flags := range never {
		d := driver(t, m)
		for _, nm := range modes {
			c, err := d.Install(infos[m], sources[m], nm.mode)
			if err != nil {
				continue
			}
			for _, f := range flags {
				if has(c.Args, f) {
					t.Errorf("%s %s: forbidden %s in %q", m, nm.name, f, c.Args)
				}
			}
			for _, a := range c.Args {
				if strings.EqualFold(a, "cmd.exe") || strings.HasSuffix(strings.ToLower(a), ".cmd") || strings.HasSuffix(strings.ToLower(a), ".bat") {
					t.Errorf("%s %s: batch argument %q", m, nm.name, a)
				}
			}
		}
	}
}

// TestElevateFollowsNeedsRoot: Elevate is NeedsRoot; root commands use the
// fixed path and pass no environment.
func TestElevateFollowsNeedsRoot(t *testing.T) {
	root := map[pkgid.Manager]bool{pkgid.Apt: true, pkgid.Dnf: true, pkgid.Pacman: true, pkgid.Choco: true}
	fixed := map[pkgid.Manager]string{pkgid.Apt: AptPath, pkgid.Dnf: DnfPath, pkgid.Pacman: PacmanPath}
	for _, m := range pkgid.All() {
		d := driver(t, m)
		if d.NeedsRoot() != root[m] {
			t.Errorf("%s NeedsRoot = %v", m, d.NeedsRoot())
		}
		for _, nm := range modes[:9] {
			c, err := d.Install(infos[m], sources[m], nm.mode)
			if err != nil {
				t.Fatalf("%s %s: %v", m, nm.name, err)
			}
			if c.Elevate != d.NeedsRoot() {
				t.Errorf("%s %s: Elevate %v", m, nm.name, c.Elevate)
			}
			if p, ok := fixed[m]; ok {
				if c.Path != p || len(c.Env) != 0 {
					t.Errorf("%s %s: path %q env %q", m, nm.name, c.Path, c.Env)
				}
			}
		}
	}
}

func TestRootManagersRefuseOtherPaths(t *testing.T) {
	for m, p := range map[pkgid.Manager]string{
		pkgid.Apt:    "/usr/local/bin/apt-get",
		pkgid.Dnf:    "/home/ana/bin/dnf",
		pkgid.Pacman: "/usr/games/pacman",
		pkgid.Choco:  `C:\Users\ana\bin\choco.exe`,
	} {
		info := infos[m]
		info.Path = p
		_, err := driver(t, m).Install(info, sources[m], Mode{})
		if !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s at %s: err = %v, want ErrUnsafe", m, p, err)
		}
	}
}

func TestSuspectPathsRefused(t *testing.T) {
	cases := []struct {
		m    pkgid.Manager
		path string
	}{
		{pkgid.Brew, "brew"},
		{pkgid.Brew, "-brew"},
		{pkgid.Brew, "/opt/homebrew/bin/brew2"},
		{pkgid.Brew, "/opt/home\x1b[31mbrew/bin/brew"},
		{pkgid.Brew, "/opt/\u202ehomebrew/bin/brew"},
		{pkgid.Brew, "/opt/../tmp/brew"},
		{pkgid.Nix, "relative/nix"},
		{pkgid.Flatpak, "/usr/bin/flatpak.sh"},
		{pkgid.Winget, `C:\x\winget.cmd`},
		{pkgid.Winget, `C:\x\winget.bat`},
		{pkgid.Winget, `C:\Windows\System32\cmd.exe`},
		{pkgid.Winget, `winget.exe`},
		{pkgid.Winget, `C:winget.exe`},
		{pkgid.Winget, `\\?\C:\x\winget.exe`},
		{pkgid.Winget, `C:\x"\winget.exe`},
		{pkgid.Winget, `C:\x\winget.exe:stream`},
		{pkgid.Choco, `C:\ProgramData\chocolatey\bin\choco.cmd`},
		{pkgid.Choco, `C:\ProgramData\chocolatey\bin\choco`},
		{pkgid.Scoop, `C:\Users\ana\scoop\shims\scoop.cmd`},
		{pkgid.Scoop, `C:\Users\ana\scoop\shims\scoop.ps1 -x`},
		{pkgid.Scoop, `-File`},
	}
	for _, c := range cases {
		info := infos[c.m]
		info.Path = c.path
		_, err := driver(t, c.m).Install(info, sources[c.m], Mode{})
		if !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s at %q: err = %v, want ErrUnsafe", c.m, c.path, err)
		}
	}
}

func TestInstallRefusesSuspectSources(t *testing.T) {
	cases := []struct {
		m   pkgid.Manager
		s   catalog.Source
		why string
	}{
		{pkgid.Apt, catalog.Source{ID: "gopass"}, "deny list"},
		{pkgid.Apt, catalog.Source{ID: "GOPASS"}, "deny list ignores case"},
		{pkgid.Apt, catalog.Source{ID: "pkg-"}, "apt remove suffix"},
		{pkgid.Apt, catalog.Source{ID: "a b"}, "space"},
		{pkgid.Apt, catalog.Source{ID: "-h"}, "option"},
		{pkgid.Apt, catalog.Source{ID: ""}, "empty"},
		{pkgid.Apt, catalog.Source{ID: "ripgrep", Bucket: "main"}, "bucket on apt"},
		{pkgid.Apt, catalog.Source{ID: "ripgrep", Requires: []string{"future"}}, "requires token"},
		{pkgid.Brew, catalog.Source{ID: "user/tap/tool"}, "tap"},
		{pkgid.Winget, catalog.Source{ID: "-h"}, "option"},
		{pkgid.Winget, catalog.Source{ID: "9NBLGGH4NNS1"}, "store id"},
		{pkgid.Choco, catalog.Source{ID: "x.config"}, "package list"},
		{pkgid.Choco, catalog.Source{ID: "all"}, "all"},
		{pkgid.Scoop, catalog.Source{ID: "https://example.com/x.json", Bucket: "main"}, "url"},
		{pkgid.Scoop, catalog.Source{ID: "ripgrep"}, "no bucket"},
		{pkgid.Scoop, catalog.Source{ID: "ripgrep", Bucket: "main/x"}, "bad bucket"},
		{pkgid.Scoop, catalog.Source{ID: "ripgrep", Bucket: "nul"}, "device bucket"},
		{pkgid.Nix, catalog.Source{ID: "nixpkgs#ripgrep"}, "hash"},
		{pkgid.Flatpak, catalog.Source{ID: "org.example.App.flatpakref"}, "ref file"},
		{pkgid.Dnf, catalog.Source{ID: "@group"}, "group"},
		{pkgid.Pacman, catalog.Source{ID: "core/pacman"}, "repo"},
	}
	for _, c := range cases {
		_, err := driver(t, c.m).Install(infos[c.m], c.s, Mode{})
		if !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s %q (%s): err = %v, want ErrUnsafe", c.m, c.s.ID, c.why, err)
		}
	}
}

func TestInstallUnavailable(t *testing.T) {
	// A bucket that is not added.
	_, err := driver(t, pkgid.Scoop).Install(infos[pkgid.Scoop], catalog.Source{ID: "x", Bucket: "versions"}, Mode{})
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("missing bucket: %v", err)
	}
	// Bucket names compare ignoring case.
	if _, err := driver(t, pkgid.Scoop).Install(infos[pkgid.Scoop], catalog.Source{ID: "x", Bucket: "Extras"}, Mode{}); err != nil {
		t.Errorf("Extras: %v", err)
	}
	// No SystemRoot, or a bad one.
	for _, root := range []string{"", "Windows", `C:\Win"dows`, "\\\\?\\C:\\Windows"} {
		d, _ := For(pkgid.Scoop, Config{SystemRoot: root})
		_, err := d.Install(infos[pkgid.Scoop], sources[pkgid.Scoop], Mode{})
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("SystemRoot %q: %v", root, err)
		}
	}
	// A trailing backslash is fine.
	d, _ := For(pkgid.Scoop, Config{SystemRoot: `D:\Windows\`})
	c, err := d.Install(infos[pkgid.Scoop], sources[pkgid.Scoop], Mode{})
	if err != nil || c.Path != `D:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` {
		t.Errorf("trailing backslash: %q %v", c.Path, err)
	}
	// Not usable, or info for another manager.
	for _, m := range pkgid.All() {
		info := infos[m]
		info.Usable = false
		if _, err := driver(t, m).Install(info, sources[m], Mode{}); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s not usable: %v", m, err)
		}
		other := infos[pkgid.Apt]
		if m == pkgid.Apt {
			other = infos[pkgid.Dnf]
		}
		if _, err := driver(t, m).Install(other, sources[m], Mode{}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s with other info: %v", m, err)
		}
	}
	// flatpak scope must be known.
	info := infos[pkgid.Flatpak]
	info.FlatpakScope = ""
	if _, err := driver(t, pkgid.Flatpak).Install(info, sources[pkgid.Flatpak], Mode{}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("flatpak without scope: %v", err)
	}
}

func TestForUnknown(t *testing.T) {
	for _, m := range []pkgid.Manager{"zypper", "release", "Apt", ""} {
		if _, err := For(m, Config{}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("For(%q): %v", m, err)
		}
	}
	if got := len(All(Config{})); got != len(pkgid.All()) {
		t.Errorf("All: %d drivers", got)
	}
}

// TestCommandsAreFresh: a returned command shares no slice with the input or
// another call.
func TestCommandsAreFresh(t *testing.T) {
	for _, m := range pkgid.All() {
		d := driver(t, m)
		a, _ := d.Install(infos[m], sources[m], Mode{})
		b, _ := d.Install(infos[m], sources[m], Mode{})
		if len(a.Args) == 0 {
			t.Fatalf("%s: no args", m)
		}
		a.Args[0] = "changed"
		if b.Args[0] == "changed" {
			t.Errorf("%s: commands share Args", m)
		}
	}
}
