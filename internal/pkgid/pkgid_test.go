package pkgid

import (
	"errors"
	"strings"
	"testing"
)

// idCases are the section 4.2 tables as accept and reject lists. Accepted
// ids include real ids of the built-in catalog seed (plan section 5).
var idCases = map[Manager]struct{ ok, bad []string }{
	Apt: {
		ok: []string{"git", "ripgrep", "fd-find", "bat", "gnupg", "libstdc++6", "python3.12", "lib32gcc-s1", "0ad", "zsh"},
		bad: []string{
			"pkg-",        // trailing '-' removes (section 8)
			"g++", "foo+", // trailing '+' action suffix (stricter, see refuseApt)
			"a b",                                            // space (section 8)
			"a",                                              // apt names have 2 characters or more
			"Git",                                            // upper case
			"git=1:2.39",                                     // version selector
			"git/trixie",                                     // release selector
			"git:amd64",                                      // architecture selector
			"?name(git)",                                     // apt pattern
			"~ngit",                                          // apt pattern
			"gi*", "gi?", "g[i]t", "^git$", "g.*", "git|vim", // regex and glob characters
			"git.", // trailing '.'
			"./git.deb", "/tmp/x.deb", "https://evil.example/x.deb",
		},
	},
	Dnf: {
		ok: []string{"git", "gnupg2", "ripgrep", "NetworkManager", "python3.12", "gcc-c++", "kernel-devel", "foo.x86_64", "foo-1.0"},
		bad: []string{
			"x.rpm", "X.RPM", "foo-1.0.src.rpm", // local package file
			"@development-tools", "@core", // groups
			"/usr/bin/git", "https://evil.example/x.rpm", // file provide, URL
			"perl(Foo)", "git*", "git?", "g[i]t", // provides, globs
			"git >= 2", "git>=2",
			"-y", "--allowerasing",
		},
	},
	Pacman: {
		ok: []string{"git", "ripgrep", "gnupg", "lib32-gcc-libs", "gtk2", "python-pip", "libc++", "a@b", "0ad"},
		bad: []string{
			"core/git", "extra/ripgrep", // repo/package
			"git-2.0-1-x86_64.pkg.tar.zst", "x.pkg.tar.xz", "x.PKG.TAR", // package files
			"@git", // '@' only after the first character
			"Git",  // upper case
			"git>=2", "git<3", "git=2",
			"https://evil.example/x.pkg.tar.zst",
			"--overwrite", "-Sy",
		},
	},
	Brew: {
		ok: []string{"git", "ripgrep", "gnupg", "python@3.12", "node@22", "openssl@3", "c++filt", "a"},
		bad: []string{
			"user/tap/tool", "homebrew/core/git", // tap form (section 8)
			"foo.rb", "Foo.RB", "foo.json", // local formula files
			"foo--1.0.arm64_sonoma.bottle.tar.gz", "foo.bottle.1.tar.gz", "x.tar.gz", "x.tgz", // bottles
			"https://evil.example/f.rb",
			"@git", "Git", "--cask", "-h",
		},
	},
	BrewCask: {
		ok:  []string{"firefox", "visual-studio-code", "font-fira-code", "temurin@21"},
		bad: []string{"user/tap/cask", "x.rb", "x.json", "Firefox", "--no-quarantine"},
	},
	Winget: {
		ok: []string{"Git.Git", "sharkdp.bat", "BurntSushi.ripgrep.MSVC", "OpenJS.NodeJS.LTS", "GnuPG.Gpg4win", "Microsoft.VisualStudioCode", "7zip.7zip", "Neovim.Neovim", "a.b.c.d.e.f.g.h"},
		bad: []string{
			"-h",                // section 8
			"9NBLGGH4NNS1",      // Store id, no dot
			"git",               // no dot
			"a.b.c.d.e.f.g.h.i", // 9 parts
			"Git.", ".Git", "Git..Git", "_Git.Git", "+a.b", "-a.b",
			"Git.Git --silent", "Git.Git;calc", "Git.Git&calc", "Git.Git|x", "Git.$x",
			"Publisher.Pa`ckage", "a.b'c", "a.b\"c",
			"https://evil.example/x.msi", "C:\\x.msi",
		},
	},
	Scoop: {
		ok: []string{"git", "ripgrep", "7zip", "Neovim", "vcredist2022", "nodejs-lts", "python312", "gpg"},
		bad: []string{
			"https://evil.example/app.json", "https://...", // URL (section 8)
			"main/git", "extras/firefox", // bucket goes in its own field
			"git@2.40", "git@", // version
			"app.json", "APP.JSON", // local manifest
			"C:\\manifests\\app.json", ".\\app.json",
			"git;calc", "git$(calc)", "git`calc", "git'x", "git,x", "-NoProfile",
		},
	},
	Choco: {
		ok: []string{"git", "ripgrep", "gpg4win", "nodejs-lts", "vcredist140", "dotnet-8.0-runtime", "7zip.install", "googlechrome", "X_Y"},
		bad: []string{
			"x.config", "packages.config", "X.CONFIG", // section 8; package list file
			"x.nupkg", "x.nuspec",
			"all", "ALL", "All",
			"git+x", // '+' not allowed for choco
			"/y", "-y", "--force",
			"git --params x", "git;x", "C:\\x.nupkg",
		},
	},
	Nix: {
		ok: []string{"git", "ripgrep", "gnupg", "python312Packages.pip", "_1password-gui", "_7zz", "linuxKernel.packages.linux_6_1.perf", "nodePackages.typescript", "haskellPackages.pandoc", "a.0b", "gcc13"},
		bad: []string{
			"nixpkgs#git", "github:evil/flake#x", "path:/tmp#x", ".#x", // flake references
			"git^out", "git^*", // output selection
			"foo/bar", "foo:bar",
			"1password", // attribute path starts with a letter or '_'
			"a.", ".a", "a..b",
			"nodePackages.\"@angular/cli\"", "foo'", "foo bar",
			"-impure", "--impure",
		},
	},
	Flatpak: {
		ok: []string{"org.mozilla.firefox", "com.github.tchx84.Flatseal", "org.gnome.Platform", "io.github.some-user.App", "com.visualstudio.code", "org._3dprinter.App"},
		bad: []string{
			"x.flatpakref", "org.example.App.flatpakref", "org.example.App.flatpak", "org.example.Repo.flatpakrepo", "a.b.FLATPAK",
			"firefox", "org.mozilla", // partial ids
			"app/org.mozilla.firefox/x86_64/stable", "flathub:org.mozilla.firefox",
			"org.mozilla.1firefox", // part starts with a digit
			"_org.mozilla.firefox", // '_' first only for nix
			"https://dl.flathub.org/repo/appstream/org.mozilla.firefox.flatpakref",
			"org.mozilla.firefox//stable", "--system",
		},
	},
}

func TestCheckIDTables(t *testing.T) {
	for _, m := range All() {
		c, ok := idCases[m]
		if !ok {
			t.Errorf("no table for %s", m)
			continue
		}
		for _, id := range c.ok {
			if err := CheckID(m, id); err != nil {
				t.Errorf("CheckID(%s, %q) = %v, want ok", m, id, err)
			}
		}
		for _, id := range c.bad {
			err := CheckID(m, id)
			if err == nil {
				t.Errorf("CheckID(%s, %q) = nil, want error", m, id)
				continue
			}
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("CheckID(%s, %q) error %v does not match ErrInvalid", m, id, err)
			}
		}
	}
}

// TestCheckIDCommon covers section 4.2 "All" for every manager.
func TestCheckIDCommon(t *testing.T) {
	for _, m := range All() {
		base := validFor(m)
		if err := CheckID(m, base); err != nil {
			t.Fatalf("base id %q for %s: %v", base, m, err)
		}
		bad := []string{
			"",
			"-" + base, "--" + base, "-",
			base + " ", " " + base, base[:1] + " " + base[1:],
			base + "..x", base + ".",
		}
		// Every forbidden character, at the start, in the middle and at the end.
		for _, c := range forbidden {
			s := string(c)
			mid := base[:1] + s + base[1:]
			if !(c == '@' && (m == Pacman || m == Brew || m == BrewCask)) {
				bad = append(bad, mid, base+s)
			}
			bad = append(bad, s+base)
		}
		// Control characters and DEL.
		for c := 0; c < 0x20; c++ {
			bad = append(bad, base+string(rune(c)), base[:1]+string(rune(c))+base[1:])
		}
		bad = append(bad, base+"\x7f")
		// Non-ASCII: Latin, Cyrillic lookalike, fullwidth, NBSP, zero width,
		// bidi override, BOM, a lone high byte.
		for _, s := range []string{"é", "а", "ｇ", "\u00a0", "\u200b", "\u202e", "\ufeff", "\xff", "\xc0\xaf"} {
			bad = append(bad, base+s, s+base)
		}
		// URLs and paths.
		bad = append(bad, "https://evil.example/"+base, "file:///"+base, "./"+base, "../"+base, "C:\\"+base, "\\\\server\\"+base, "~/"+base)
		for _, id := range bad {
			if err := CheckID(m, id); err == nil {
				t.Errorf("CheckID(%s, %q) = nil, want error", m, id)
			}
		}
	}
}

// validFor returns a short valid id for m that common-rule mutations can be
// applied to.
func validFor(m Manager) string {
	switch m {
	case Winget:
		return "Pub.Pkg"
	case Flatpak:
		return "org.example.App"
	}
	return "pkgx"
}

func TestCheckIDLength(t *testing.T) {
	for _, m := range All() {
		max := MaxIDLen
		if m == Flatpak {
			max = MaxFlatpakIDLen
		}
		okID, longID := idOfLen(m, max), idOfLen(m, max+1)
		if len(okID) != max || len(longID) != max+1 {
			t.Fatalf("%s: built lengths %d and %d", m, len(okID), len(longID))
		}
		if err := CheckID(m, okID); err != nil {
			t.Errorf("%s: id of %d bytes: %v", m, max, err)
		}
		if err := CheckID(m, longID); err == nil {
			t.Errorf("%s: id of %d bytes accepted", m, max+1)
		}
	}
	if err := CheckID(Apt, strings.Repeat("a", 1<<20)); err == nil {
		t.Error("1 MiB apt id accepted")
	} else if len(err.Error()) > 200 {
		t.Errorf("error message not shortened: %d bytes", len(err.Error()))
	}
}

func idOfLen(m Manager, n int) string {
	switch m {
	case Winget:
		return "a." + strings.Repeat("b", n-2)
	case Flatpak:
		return "a.b." + strings.Repeat("c", n-4)
	}
	return strings.Repeat("a", n)
}

func TestCheckIDManagers(t *testing.T) {
	for _, m := range []Manager{"", "Apt", "APT", "zypper", "apk", "release", "brew_cask", "npm", "apt "} {
		if err := CheckID(m, "git"); err == nil {
			t.Errorf("CheckID(%q, git) = nil, want error", m)
		}
		if Known(m) {
			t.Errorf("Known(%q) = true", m)
		}
	}
	if err := CheckID("zypper", "git"); err == nil || !strings.Contains(err.Error(), "not supported yet") {
		t.Errorf("zypper error = %v", err)
	}
	for _, m := range []Manager{"zypper", "apk", "release"} {
		if !Reserved(m) {
			t.Errorf("Reserved(%q) = false", m)
		}
	}
	if Reserved(Apt) || Reserved("npm") {
		t.Error("Reserved too wide")
	}
	got := All()
	if len(got) != 10 {
		t.Fatalf("All() has %d managers", len(got))
	}
	for _, m := range got {
		if !Known(m) || Reserved(m) {
			t.Errorf("%s: Known %v Reserved %v", m, Known(m), Reserved(m))
		}
	}
	got[0] = "changed"
	if All()[0] != Apt {
		t.Error("All() exposes its backing array")
	}
}

func TestCheckIDReasons(t *testing.T) {
	cases := []struct {
		m    Manager
		id   string
		want string
	}{
		{Apt, "pkg-", "remove"},
		{Apt, "a b", "space"},
		{Winget, "-h", "option"},
		{Choco, "x.config", ".config"},
		{Brew, "user/tap/tool", "'/'"},
		{Scoop, "https://x", "contains"},
		{Scoop, "x.json", "manifest"},
		{Apt, "foo+", "suffix"},
		{Apt, "a\u202eb", "ASCII"},
		{Apt, "a\nb", "control"},
	}
	for _, c := range cases {
		err := CheckID(c.m, c.id)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckID(%s, %q) = %v, want reason containing %q", c.m, c.id, err, c.want)
		}
	}
	// The value is quoted with escapes, never printed raw.
	err := CheckID(Apt, "a\x1b[31mb")
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) {
		t.Errorf("escape character reached the message: %q", err)
	}
}

func TestValidName(t *testing.T) {
	ok := []string{"a", "0", "git", "ripgrep", "fd", "base", "dev-tools", "my_group", "node.js", "a1", strings.Repeat("a", 64)}
	bad := []string{
		"", "-a", "a-", ".a", "a.", "_a", "a_", "a..b", "Git", "BASE", "a b", "a/b", "a\\b", "a@b", "a+b", "a:b",
		"é", "a\u200b", "a\n", strings.Repeat("a", 65), "../x", "a\x00",
	}
	for _, s := range ok {
		if !ValidName(s) {
			t.Errorf("ValidName(%q) = false", s)
		}
	}
	for _, s := range bad {
		if ValidName(s) {
			t.Errorf("ValidName(%q) = true", s)
		}
	}
}

func TestCheckBucket(t *testing.T) {
	ok := []string{"main", "extras", "versions", "nerd-fonts", "my-bucket", "Java", "b1", strings.Repeat("a", 32)}
	bad := []string{
		"", "-main", "main/", "main/git", "https://github.com/x/y", "my_bucket", "my.bucket", "a b", "..", "a\\b",
		strings.Repeat("a", 33), "mäin", "main\n", "con", "NUL", "com1", "lpt9", "aux",
	}
	for _, s := range ok {
		if err := CheckBucket(s); err != nil {
			t.Errorf("CheckBucket(%q) = %v", s, err)
		}
	}
	for _, s := range bad {
		if err := CheckBucket(s); err == nil {
			t.Errorf("CheckBucket(%q) = nil", s)
		}
	}
}

func TestCheckBinary(t *testing.T) {
	ok := []string{"git", "rg", "fd", "fdfind", "batcat", "gpg", "python3.12", "c++filt", "7z", "x86_64-linux-gnu-gcc", "nvim", "console", "comx", "com", strings.Repeat("a", 64)}
	bad := []string{
		"", "-h", "/usr/bin/git", "bin/git", "C:\\git", "..\\git", "../git", "a..b", "git.",
		"git.exe", "GIT.EXE", "rg.cmd", "x.bat", "x.ps1", "x.com", "x.js",
		"con", "CON", "nul.txt", "aux", "prn", "com1", "LPT0", "lpt9.foo",
		"git bin", "git\t", "gït", "a\u200b", "git;rm", "git$", "a*", "a?",
		strings.Repeat("a", 65), "_git",
	}
	for _, s := range ok {
		if err := CheckBinary(s); err != nil {
			t.Errorf("CheckBinary(%q) = %v", s, err)
		}
	}
	for _, s := range bad {
		if err := CheckBinary(s); err == nil {
			t.Errorf("CheckBinary(%q) = nil", s)
		}
	}
}

func TestCheckText(t *testing.T) {
	ok := []string{
		"", "cat with syntax highlighting", "Ferramenta de linha de comando — ótima", "日本語のツール", "emoji 🚀 ok",
		"See the project's installation page.", "a\u00a0b", "combining e\u0301",
	}
	for _, s := range ok {
		if err := CheckText(s, 200); err != nil {
			t.Errorf("CheckText(%q) = %v", s, err)
		}
	}
	bad := []string{
		"line\nbreak", "cr\r", "tab\there", "nul\x00", "esc\x1b[2J", "del\x7f", "c1\u0085",
		"bidi\u202eevil", "isolate\u2066x\u2069", "lrm\u200e", "rlm\u200f", "alm\u061c",
		"zero\u200bwidth", "zwj\u200d", "bom\ufeff", "soft\u00adhyphen", "tag\U000E0041",
		"ls\u2028", "ps\u2029", "private\ue000", "nonchar\ufffe", "nonchar\uffff", "nonchar\ufdd0", "nonchar\U0010FFFF",
		"bad utf8 \xff", "\xc0\xaf",
	}
	for _, s := range bad {
		if err := CheckText(s, 200); err == nil {
			t.Errorf("CheckText(%q) = nil", s)
		} else if !errors.Is(err, ErrInvalid) {
			t.Errorf("CheckText(%q) error does not match ErrInvalid", s)
		}
	}
	// The limit counts characters.
	if err := CheckText(strings.Repeat("é", 200), 200); err != nil {
		t.Errorf("200 characters: %v", err)
	}
	if err := CheckText(strings.Repeat("a", 201), 200); err == nil {
		t.Error("201 characters accepted")
	}
	if err := CheckText("a", 0); err == nil {
		t.Error("max 0 accepted text")
	}
	if err := CheckText("", 0); err != nil {
		t.Errorf("empty with max 0: %v", err)
	}
	if err := CheckText("a", -1); err == nil {
		t.Error("negative max accepted text")
	}
}

func TestDenied(t *testing.T) {
	reason, ok := Denied(Apt, "gopass")
	if !ok || !strings.Contains(reason, "unrelated") {
		t.Errorf("Denied(apt, gopass) = %q, %v", reason, ok)
	}
	if _, ok := Denied(Apt, "GOPASS"); !ok {
		t.Error("deny list is case-sensitive")
	}
	for _, c := range []struct {
		m  Manager
		id string
	}{{Apt, "git"}, {Brew, "gopass"}, {Dnf, "gopass"}, {Winget, "gopass"}, {"", "gopass"}, {Apt, "gopass-jsonapi"}} {
		if _, ok := Denied(c.m, c.id); ok {
			t.Errorf("Denied(%s, %q) = true", c.m, c.id)
		}
	}
}
