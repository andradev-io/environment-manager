package platform

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// Regression tests for the first tester round (choco origin, WSL mounts,
// Windows path forms, message quoting, bounded listings, special files). They
// use only DetectManagers and OSProbe, so they also run against older code.

const fixedChoco = `C:\ProgramData\chocolatey\bin\choco.exe`

var winMachine = Machine{OS: "windows", Arch: "amd64"}

// choco runs elevated: it counts only at its one literal path, never from
// ChocolateyInstall, ProgramData or PATH, which a user can set.
func TestChocoOnlyFromItsFixedPath(t *testing.T) {
	exe := fakeNode{mode: 0o644, content: "MZ"}
	cases := []struct {
		name  string
		files []string
		env   []string
		want  string // usable path; "" means not usable
		howTo bool   // a not-usable result offers the install page
	}{
		{"ChocolateyInstall points at a user folder",
			[]string{`C:\Users\ana\evil\bin\choco.exe`, fixedChoco, chocoProgram},
			[]string{`ChocolateyInstall=C:\Users\ana\evil`, `ProgramData=C:\ProgramData`}, fixedChoco, false},
		{"only on PATH, in a user folder",
			[]string{`C:\Users\ana\AppData\Local\Microsoft\WindowsApps\choco.exe`},
			[]string{`ProgramData=C:\ProgramData`, `Path=C:\Windows\system32;C:\Users\ana\AppData\Local\Microsoft\WindowsApps`}, "", false},
		{"ProgramData overridden by a user variable",
			[]string{`C:\Users\ana\pd\chocolatey\bin\choco.exe`},
			[]string{`ProgramData=C:\Users\ana\pd`}, "", false},
		{"ChocolateyInstall only",
			[]string{`D:\choco\bin\choco.exe`},
			[]string{`ChocolateyInstall=D:\choco`}, "", false},
		{"fixed path, whatever the variables say",
			[]string{fixedChoco, chocoProgram},
			[]string{`ProgramData=D:\elsewhere`, `ChocolateyInstall=D:\elsewhere`, `Path=D:\elsewhere`}, fixedChoco, false},
		{"not installed", nil, []string{`ProgramData=C:\ProgramData`}, "", true},
	}
	for _, c := range cases {
		p := newFakeProbe("windows")
		for _, f := range c.files {
			p.addFile(f, exe)
		}
		got := find(DetectManagers(winMachine, c.env, p), pkgid.Choco)
		switch {
		case c.want != "" && (!got.Usable || got.Path != c.want):
			t.Errorf("%s: %+v, want usable at %s", c.name, got, c.want)
		case c.want == "" && got.Usable:
			t.Errorf("%s: usable at %s", c.name, got.Path)
		case c.want == "" && c.howTo && got.HowTo == "":
			t.Errorf("%s: no install page: %+v", c.name, got)
		case c.want == "" && !c.howTo && (got.HowTo != "" || !strings.Contains(got.Why, "elevated") || !strings.Contains(got.Why, fixedChoco)):
			t.Errorf("%s: Why must say choco runs elevated from %s only, with no HowTo: %+v", c.name, fixedChoco, got)
		}
	}
}

func wslUbuntu() Machine {
	m := ubuntuMachine()
	m.WSL = true
	return m
}

// cleanedUnderMount reports a probed path under /mnt/<letter> once cleaned.
func cleanedUnderMount(p string) bool {
	rest, ok := strings.CutPrefix(path.Clean(p), "/mnt/")
	return ok && rest != "" && unicode.IsLetter(rune(rest[0])) && (len(rest) == 1 || rest[1] == '/')
}

// In WSL nothing under a drive mount is used or even looked at, whatever the
// spelling of the PATH entry, and also when a variable (HOME) points there.
func TestWSLSkipsDriveMountsInEveryForm(t *testing.T) {
	for _, dir := range []string{"/mnt/c/tools", "//mnt/c/tools", "/mnt/./c/tools", "/mnt//c/tools", "/mnt/c/../c/tools", "/./mnt/c/tools"} {
		p := newFakeProbe("linux")
		p.addFile("/mnt/c/tools/brew", fakeNode{mode: 0o755})
		got := find(DetectManagers(wslUbuntu(), []string{"PATH=" + dir}, p), pkgid.Brew)
		if got.Usable {
			t.Errorf("PATH=%s: brew used from %s", dir, got.Path)
		}
		for _, c := range p.calls {
			if cleanedUnderMount(strings.SplitN(c, " ", 2)[1]) {
				t.Errorf("PATH=%s: probed %q", dir, c)
			}
		}
	}

	p := newFakeProbe("linux")
	p.addFile("/mnt/c/Users/ana/.nix-profile/bin/nix", fakeNode{mode: 0o755})
	p.addFile("/usr/bin/flatpak", fakeNode{mode: 0o755})
	p.addFile("/mnt/c/Users/ana/.local/share/flatpak/repo/config", fakeNode{mode: 0o644, content: "[remote \"flathub\"]\n"})
	got := DetectManagers(wslUbuntu(), []string{"PATH=/usr/bin", "HOME=/mnt/c/Users/ana"}, p)
	for _, mgr := range []pkgid.Manager{pkgid.Nix, pkgid.Flatpak} {
		if i := find(got, mgr); i.Usable {
			t.Errorf("HOME under /mnt/c: %s usable: %+v", mgr, i)
		}
	}
	for _, c := range p.calls {
		if cleanedUnderMount(strings.SplitN(c, " ", 2)[1]) {
			t.Errorf("HOME under /mnt/c: probed %q", c)
		}
	}

	// Plain Linux keeps using /mnt (it is not a drive mount there).
	p = newFakeProbe("linux")
	p.addFile("/mnt/c/tools/brew", fakeNode{mode: 0o755})
	if i := find(DetectManagers(ubuntuMachine(), []string{"PATH=//mnt/c/tools"}, p), pkgid.Brew); !i.Usable {
		t.Errorf("plain linux: %+v", i)
	}
}

// driverAcceptsWindowsPath is a copy of the absolute-path rule of
// internal/packages/manager's checkWindowsPath (which imports this package,
// so it cannot be called from here). Every usable Windows path must pass it.
func driverAcceptsWindowsPath(p string) bool {
	abs := len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '\\' ||
		len(p) >= 3 && p[0] == '\\' && p[1] == '\\' && p[2] != '\\' && p[2] != '?' && p[2] != '.'
	return abs && !strings.ContainsRune(p, unicode.ReplacementChar) && pkgid.CheckText(p, len(p)) == nil &&
		!strings.ContainsAny(p, `"/*?<>|`) && !strings.Contains(p, `\..\`) && !strings.Contains(p[2:], ":")
}

func noUNCOrDeviceProbe(t *testing.T, what string, p *fakeProbe) {
	t.Helper()
	for _, c := range p.calls {
		if target := strings.SplitN(c, " ", 2)[1]; strings.HasPrefix(target, `\\`) || strings.HasPrefix(target, `//`) {
			t.Errorf("%s: probed %q", what, c)
		}
	}
}

// Windows managers are used only from plain drive-letter paths: no UNC
// (a network share) and no device path, and those are never even stat'ed.
func TestWindowsManagersOnlyFromDriveLetterPaths(t *testing.T) {
	alias := fakeNode{mode: fs.ModeIrregular, irregularSize0: true}
	for _, la := range []string{`\\?\C:\Users\ana\AppData\Local`, `\\server\share`, `\\.\C:\Users\ana`, `C:\x\..\Users\ana\AppData\Local`, `C:\Users\ana\AppData\Local:stream`} {
		p := newFakeProbe("windows")
		p.addFile(la+`\Microsoft\WindowsApps\winget.exe`, alias)
		p.addFile(`C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, alias)
		got := find(DetectManagers(winMachine, []string{`LOCALAPPDATA=` + la}, p), pkgid.Winget)
		if got.Usable {
			t.Errorf("LOCALAPPDATA=%s: winget usable at %s", la, got.Path)
		}
		noUNCOrDeviceProbe(t, "LOCALAPPDATA="+la, p)
	}
	// A trailing backslash is still a plain path.
	p := newFakeProbe("windows")
	p.addFile(`C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, alias)
	if got := find(DetectManagers(winMachine, []string{`LOCALAPPDATA=C:\Users\ana\AppData\Local\`}, p), pkgid.Winget); !got.Usable {
		t.Errorf("trailing backslash: %+v", got)
	}

	// PATH entries on a share, a device path or with a dot element.
	for _, dir := range []string{`\\server\share\bin`, `\\?\C:\bin`, `C:\x\..\bin`} {
		p := newFakeProbe("windows")
		p.addFile(dir+`\winget.exe`, fakeNode{mode: 0o644})
		got := find(DetectManagers(winMachine, []string{`Path=` + dir}, p), pkgid.Winget)
		if got.Usable {
			t.Errorf("Path=%s: winget usable at %s", dir, got.Path)
		}
		noUNCOrDeviceProbe(t, "Path="+dir, p)
	}
	// The driver runs winget.exe only, so winget.com does not count.
	p = newFakeProbe("windows")
	p.addFile(`C:\tools\winget.com`, fakeNode{mode: 0o644})
	if got := find(DetectManagers(winMachine, []string{`Path=C:\tools`}, p), pkgid.Winget); got.Usable {
		t.Errorf("winget.com used: %+v", got)
	}

	// scoop roots.
	for _, env := range [][]string{{`SCOOP=\\server\scoop`}, {`USERPROFILE=\\server\home`}, {`SCOOP=\\?\C:\scoop`}} {
		root := strings.SplitN(env[0], "=", 2)[1]
		if strings.HasPrefix(env[0], "USERPROFILE") {
			root += `\scoop`
		}
		p := newFakeProbe("windows")
		p.addFile(root+`\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
		got := find(DetectManagers(winMachine, env, p), pkgid.Scoop)
		name := strings.SplitN(env[0], "=", 2)[0]
		if got.Usable || !strings.Contains(got.Why, name) || got.HowTo != "" {
			t.Errorf("%s: %+v", env[0], got)
		}
		noUNCOrDeviceProbe(t, env[0], p)
	}
}

// Every usable Windows path that detection reports, in every fixture, is a
// path the command builders accept.
func TestUsableWindowsPathsPassTheDriverCheck(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("testdata", "machines", "windows-*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("fixtures: %v %v", names, err)
	}
	for _, n := range names {
		if strings.HasSuffix(n, ".golden.json") {
			continue
		}
		f := loadFixture(t, strings.TrimSuffix(filepath.Base(n), ".json"))
		for _, i := range DetectManagers(f.machine(t), f.environ(), f.probe()) {
			if i.Usable && (!driverAcceptsWindowsPath(i.Path) || strings.HasPrefix(i.Path, `\\`)) {
				t.Errorf("%s: %s path %q would be refused", n, i.Manager, i.Path)
			}
		}
	}
}

// Messages quote every character that does not show what it is.
func TestWhyQuotesInvisibleCharacters(t *testing.T) {
	for _, r := range []string{"\u2028", "\u2029", "\ue000", "\U000F0000", "\ufffe", "\ufdd0", "\u0085", "\u202e", "\x1b", "\xff"} {
		bad := "plan9" + r + "x"
		for _, i := range DetectManagers(Machine{OS: bad}, nil, newFakeProbe("linux")) {
			if strings.Contains(i.Why, r) {
				t.Errorf("%+q reached Why raw: %+q", r, i.Why)
			}
		}
		p := newFakeProbe("windows")
		got := find(DetectManagers(winMachine, []string{`SCOOP=C:\a` + r + `b`}, p), pkgid.Scoop)
		if strings.Contains(got.Why, r) {
			t.Errorf("SCOOP with %+q: Why %+q", r, got.Why)
		}
	}
}

// A huge buckets folder is listed only up to a bound.
func TestScoopBucketListingIsBounded(t *testing.T) {
	p := newFakeProbe("windows")
	root := `C:\Users\ana\scoop`
	p.addFile(root+`\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	for i := 0; i < 1000; i++ {
		p.addDir(fmt.Sprintf(`%s\buckets\b%04d`, root, i))
	}
	got := find(DetectManagers(winMachine, []string{`USERPROFILE=C:\Users\ana`}, p), pkgid.Scoop)
	if !got.Usable || len(got.Buckets) == 0 || len(got.Buckets) > 256 {
		t.Fatalf("usable=%v, %d buckets", got.Usable, len(got.Buckets))
	}
	stats := 0
	for _, c := range p.calls {
		if strings.HasPrefix(c, "stat ") {
			stats++
		}
	}
	if stats > 300 {
		t.Fatalf("%d stat calls", stats)
	}
}

func TestOSProbeReadsOnlyRegularFilesAndListsOnlyDirectories(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := OSProbe()
	if data, err := probe.ReadFile(file); err != nil || string(data) != "data" {
		t.Fatalf("ReadFile(file) = %q, %v", data, err)
	}
	if _, err := probe.ReadFile(dir); err == nil {
		t.Error("ReadFile of a directory succeeded")
	}
	if _, err := probe.ReadDir(file); err == nil {
		t.Error("ReadDir of a file succeeded")
	}
	for i := 0; i < 300; i++ {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("d%03d", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := probe.ReadDir(dir)
	if err != nil || len(entries) == 0 || len(entries) > 256 {
		t.Fatalf("ReadDir: %d entries, %v", len(entries), err)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Name() > entries[i].Name() {
			t.Fatal("entries not sorted")
		}
	}
}
