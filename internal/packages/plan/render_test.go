package plan

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// hostile strings: an ANSI escape, a C1 CSI, DEL, a bidi override, a zero
// width joiner, a line separator, a private-use character, a newline.
var hostile = []string{"\x1b[31mred", "\u009b31m", "a\x7fb", "\u202eevil", "a\u200db", "a\u2028b", "\ue000", "two\nlines", "tab\there"}

// terminalUnsafe reports a rune a terminal could act on, or that hides or
// reorders text. Newline is allowed between lines.
func terminalUnsafe(r rune) bool {
	if r == '\n' {
		return false
	}
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) ||
		unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

func hostilePlan(s string) Plan {
	cmd := &manager.Command{Path: "/usr/bin/" + s, Args: []string{"install", s}, Env: []string{"X=" + s}, Notes: []string{s}}
	return Plan{
		Machine:    platform.Machine{OS: "linux", Arch: s, Distro: platform.Distro{ID: s, IDLike: []string{s}, VersionID: s}},
		ThirdParty: true, LocalCatalog: true,
		FileOrigin: pkgfile.Origin{Kind: pkgfile.OriginHub, Ref: s},
		FilePath:   "/home/" + s,
		Managers: []platform.ManagerInfo{
			{Manager: pkgid.Flatpak, Path: "/x", Usable: true, FlatpakScope: s},
			{Manager: pkgid.Nix, Why: s, HowTo: s},
		},
		Catalog: CatalogInfo{ID: s, Revision: 1},
		Entries: []Entry{
			{Name: s, Status: Install, Manager: pkgid.Manager(s), ID: s, Source: SourceFile, Action: &Action{Kind: ActionCommand, Command: cmd}},
			{Name: "b", Status: Blocked, Reason: s, HowTo: s, Manual: []catalog.Manual{{Note: s, URL: s}}},
			{Name: "m", Status: Manual, Manual: []catalog.Manual{{Note: s, URL: s, When: catalog.When{Distro: []string{s}}}}},
			{Name: "p", Status: Present, Reason: "found at " + s, FoundAt: s},
			{Name: "u", Status: Status(s), Reason: s},
		},
	}
}

func TestTextIsSafeForTerminals(t *testing.T) {
	for _, s := range hostile {
		var buf bytes.Buffer
		if err := RenderText(&buf, hostilePlan(s)); err != nil {
			t.Fatal(err)
		}
		for i, r := range buf.String() {
			if terminalUnsafe(r) {
				t.Fatalf("%q: unsafe %U at %d in:\n%s", s, r, i, buf.String())
			}
		}
		// Each entry is still one line (no injected newline).
		if strings.Count(buf.String(), "two\nlines") != 0 {
			t.Fatalf("%q: a newline reached the output", s)
		}
	}
}

func TestJSONIsSafeForTerminalsAndKeepsValues(t *testing.T) {
	for _, s := range hostile {
		var buf bytes.Buffer
		if err := RenderJSON(&buf, hostilePlan(s)); err != nil {
			t.Fatal(err)
		}
		for i, r := range buf.String() {
			if terminalUnsafe(r) {
				t.Fatalf("%q: unsafe %U at %d", s, r, i)
			}
		}
		var doc struct {
			Machine struct{ Arch string }
			Entries []struct {
				Name   string
				Reason string
				Action struct{ Command struct{ Args []string } }
			}
		}
		if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if doc.Machine.Arch != s || doc.Entries[0].Name != s || doc.Entries[1].Reason != s || doc.Entries[0].Action.Command.Args[1] != s {
			t.Errorf("%q: values changed: %+v", s, doc)
		}
	}
}

func TestEscapeUnsafeAstral(t *testing.T) {
	// U+E0041 (a tag character, Cf) is outside the BMP: a surrogate pair.
	in, _ := json.Marshal("a\U000E0041b")
	out := escapeUnsafe(in)
	if string(out) != `"a\udb40\udc41b"` {
		t.Errorf("got %s", out)
	}
	var back string
	if err := json.Unmarshal(out, &back); err != nil || back != "a\U000E0041b" {
		t.Errorf("round trip: %q %v", back, err)
	}
}

func TestTextHeaderAndFooter(t *testing.T) {
	c := testCatalog(t)
	in := ubuntuInput(c, names("ripgrep", "git", "yazi")...)
	in.Presence = fakePresence{"git": "/usr/bin/git"}
	in.File = &pkgfile.File{Version: 1, Origin: &pkgfile.FileOrigin{Ref: "hub:ana/work"}}
	in.FilePath = "/home/ana/setup.yaml"
	in.LocalCatalog = true
	in.Simulated = false
	p := mustBuild(t, in)
	var buf bytes.Buffer
	if err := RenderText(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Package file: /home/ana/setup.yaml\n",
		"Setup: hub:ana/work (not reviewed by envmgr)\n",
		"Catalog: plan-test revision 7, from --catalog (not reviewed by envmgr)\n",
		"Machine: linux/amd64, ubuntu 26.04 (like debian)\n",
		"Managers: apt, flatpak (user, flathub)      Not usable: brew (brew not found), nix (nix not found)\n",
		"sudo /usr/bin/apt-get install --no-remove -y -- ripgrep\n",
		"1 to run (1 needs sudo), 1 present, 1 blocked. Nothing was run.\n",
		"Present means a binary was found",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// Simulated, as root: no sudo, the header says so.
	in.Simulated = true
	in.Machine.Privilege.Root = true
	in.File, in.FilePath, in.LocalCatalog = nil, "", false
	buf.Reset()
	if err := RenderText(&buf, mustBuild(t, in)); err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	if !strings.Contains(out, "Machine: SIMULATED linux/amd64, ubuntu 26.04 (like debian), root\n") ||
		strings.Contains(out, "sudo") || strings.Contains(out, "Setup:") || strings.Contains(out, "Package file:") {
		t.Errorf("simulated root:\n%s", out)
	}
}

func TestWindowsElevationCount(t *testing.T) {
	c := pkgs(catalog.Package{Name: "x", Sources: src(pkgid.Choco, "x")})
	in := Input{Catalog: c, Items: names("x"), Machine: platform.Machine{OS: "windows", Arch: "amd64"},
		Managers: []platform.ManagerInfo{usableInfo(pkgid.Choco, `C:\ProgramData\chocolatey\bin\choco.exe`)}}
	var buf bytes.Buffer
	if err := RenderText(&buf, mustBuild(t, in)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "1 to run (1 needs an elevated terminal)") || strings.Contains(buf.String(), "sudo") {
		t.Errorf("not elevated:\n%s", buf.String())
	}
	in.Machine.Privilege.Elevated = true
	buf.Reset()
	if err := RenderText(&buf, mustBuild(t, in)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "1 to run. Nothing was run.") || !strings.Contains(buf.String(), ", administrator") {
		t.Errorf("elevated:\n%s", buf.String())
	}
}

func TestDisplayArg(t *testing.T) {
	for in, want := range map[string]string{
		"--no-remove":            "--no-remove",
		"nixpkgs#ripgrep":        "nixpkgs#ripgrep",
		`C:\Program Files\x.exe`: `"C:\Program Files\x.exe"`,
		"nix-command flakes":     `"nix-command flakes"`,
		`a"b`:                    `"a\"b"`,
		"\x1b[31m":               `"\x1b[31m"`,
		"$HOME":                  `"$HOME"`,
	} {
		if got := displayArg(in); got != want {
			t.Errorf("displayArg(%q) = %s, want %s", in, got, want)
		}
	}
}
