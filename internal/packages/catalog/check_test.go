package catalog

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func TestCheckURL(t *testing.T) {
	ok := []string{
		"https://github.com/sharkdp/bat",
		"https://github.com/sharkdp/bat#installation",
		"https://docs.brew.sh/Manpage?x=1&y=%20",
		"https://www.gopass.pw",
		"https://a-b.example.org/",
		"https://GitHub.com/x", // checked after lowercasing
		"https://example.co1x", // last label starts with a letter
		"https://" + strings.Repeat("a", 63) + ".org/",
		"https://example.org/" + strings.Repeat("p", MaxURLBytes-len("https://example.org/")),
	}
	for _, s := range ok {
		if err := checkURL(s); err != nil {
			t.Errorf("checkURL(%q): %v", s, err)
		}
	}
	bad := map[string]string{
		"empty":            "",
		"http":             "http://example.org/",
		"upper scheme":     "HTTPS://example.org/",
		"ftp":              "ftp://example.org/",
		"no scheme":        "example.org",
		"scheme relative":  "//example.org/",
		"javascript":       "javascript:alert(1)",
		"cyrillic host":    "https://gіthub.com/",
		"idn host":         "https://bücher.example/",
		"punycode":         "https://xn--bcher-kva.example/",
		"punycode label":   "https://www.xn--80ak6aa92e.com/",
		"ipv4":             "https://192.168.0.1/",
		"ipv4 decimal":     "https://3232235521/",
		"ipv4 hex":         "https://0x7f.0x0.0x0.0x1/",
		"ipv4 short":       "https://127.1/",
		"ipv4 octal":       "https://0177.0.0.1/",
		"ipv4 hex last":    "https://example.0x7f/",
		"ipv6":             "https://[::1]/",
		"ipv6 mapped":      "https://[::ffff:127.0.0.1]/",
		"port":             "https://example.org:443/",
		"bare colon":       "https://example.org:/",
		"colon no path":    "https://example.org:",
		"trailing dot":     "https://example.org./",
		"user info":        "https://user@example.org/",
		"user and pass":    "https://user:pw@example.org/",
		"at lookalike":     "https://example.org@evil.example/",
		"one label":        "https://localhost/",
		"one label bare":   "https://intranet",
		"backslash":        "https://example.org\\@evil.example/",
		"backslash path":   "https://example.org/a\\b",
		"space":            "https://example.org/a b",
		"tab":              "https://example.org/\t",
		"newline":          "https://example.org/\n",
		"escape":           "https://example.org/\x1b[31m",
		"non-ascii path":   "https://example.org/ü",
		"bidi":             "https://example.org/‮",
		"too long":         "https://example.org/" + strings.Repeat("p", MaxURLBytes),
		"empty host":       "https:///path",
		"leading hyphen":   "https://-a.example.org/",
		"trailing hyphen":  "https://a-.example.org/",
		"label too long":   "https://" + strings.Repeat("a", 64) + ".org/",
		"empty label":      "https://a..org/",
		"percent host":     "https://%65xample.org/",
		"underscore host":  "https://a_b.example.org/",
		"host only digits": "https://1.2/",
	}
	for name, s := range bad {
		err := checkURL(s)
		if err == nil {
			t.Errorf("%s: checkURL(%q) accepted", name, s)
			continue
		}
		if hasRawControl(err.Error()) {
			t.Errorf("%s: raw control character in %q", name, err.Error())
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, s := range []string{"git", "ripgrep", "com10", "conx", "console", "nuller", "lpt", "a.b_c-d"} {
		if err := checkName(s); err != nil {
			t.Errorf("checkName(%q): %v", s, err)
		}
	}
	for _, s := range []string{"con", "prn", "aux", "nul", "com0", "com9", "lpt0", "lpt9", "nul.tool", "con.x.y", "aux-x.y"[:3], "", "Git", "-a", "a..b", "a b"} {
		if err := checkName(s); err == nil {
			t.Errorf("checkName(%q) accepted", s)
		}
	}
}

func TestFold(t *testing.T) {
	if fold("rip-grep") != fold("ripgrep") || fold("r.i_p-grep") != "ripgrep" || fold("fd") == fold("fdfind") {
		t.Fatal("fold")
	}
}

func TestCheckWhen(t *testing.T) {
	ok := []When{
		{},
		{OS: []string{"linux", "darwin", "windows"}, Arch: []string{"amd64", "arm64", "386", "arm", "riscv64"}},
		{Distro: []string{"ubuntu", "opensuse-tumbleweed", "rhel.9"}},
		{OS: []string{"linux"}, MinVersion: map[string]string{"ubuntu": "24.04", "debian": "13"}},
		{MinVersion: map[string]string{"fedora": "1"}},
	}
	for _, w := range ok {
		if err := checkWhen(w); err != nil {
			t.Errorf("checkWhen(%+v): %v", w, err)
		}
	}
	bad := []When{
		{OS: []string{}},
		{OS: []string{"Linux"}},
		{OS: []string{"freebsd"}},
		{Arch: []string{"x86_64"}},
		{Arch: []string{}},
		{Distro: []string{"Ubuntu"}},
		{Distro: []string{strings.Repeat("d", 33)}},
		{Distro: []string{"a b"}},
		{Distro: []string{}},
		{MinVersion: map[string]string{}},
		{MinVersion: map[string]string{"ubuntu": "24.04-lts"}},
		{MinVersion: map[string]string{"ubuntu": ""}},
		{MinVersion: map[string]string{"ubuntu": "v24"}},
		{MinVersion: map[string]string{"ubuntu": "24..04"}},
		{MinVersion: map[string]string{"ubuntu": strings.Repeat("1", 33)}},
		{MinVersion: map[string]string{"Ubuntu": "24.04"}},
		{OS: []string{"darwin"}, MinVersion: map[string]string{"ubuntu": "24.04"}},
		{OS: []string{"linux", "windows"}, MinVersion: map[string]string{"ubuntu": "24.04"}},
	}
	for _, w := range bad {
		if err := checkWhen(w); err == nil {
			t.Errorf("checkWhen(%+v) accepted", w)
		}
	}
}

func TestCheckSource(t *testing.T) {
	ok := []struct {
		m pkgid.Manager
		s Source
	}{
		{pkgid.Apt, Source{ID: "ripgrep"}},
		{pkgid.Scoop, Source{ID: "ripgrep", Bucket: "main"}},
		{pkgid.Scoop, Source{ID: "firefox", Bucket: "extras"}},
		{pkgid.Winget, Source{ID: "BurntSushi.ripgrep.MSVC", Binaries: []string{}}},
		{pkgid.Dnf, Source{ID: "gopass", When: When{MinVersion: map[string]string{"fedora": "1"}}}},
		{pkgid.Brew, Source{ID: "node", SharedWith: []string{"npm"}}},
	}
	for _, c := range ok {
		if err := checkSource(c.m, c.s); err != nil {
			t.Errorf("checkSource(%s, %+v): %v", c.m, c.s, err)
		}
	}
	bad := []struct {
		m pkgid.Manager
		s Source
	}{
		{pkgid.Apt, Source{ID: "gopass"}},                       // deny list
		{pkgid.Brew, Source{ID: "user/tap/tool"}},               // section 8
		{pkgid.Scoop, Source{ID: "https://x.example/a.json"}},   // section 8
		{pkgid.Apt, Source{ID: "pkg-"}},                         // section 8
		{pkgid.Apt, Source{ID: "a b"}},                          // section 8
		{pkgid.Choco, Source{ID: "x.config"}},                   // section 8
		{pkgid.Winget, Source{ID: "-h"}},                        // section 8
		{pkgid.Scoop, Source{ID: "tool"}},                       // no bucket
		{pkgid.Scoop, Source{ID: "tool", Bucket: "nerd-fonts"}}, // not main/extras
		{pkgid.Scoop, Source{ID: "tool", Bucket: "Main"}},
		{pkgid.Scoop, Source{ID: "tool", Bucket: "nul"}},
		{pkgid.Apt, Source{ID: "tool", Bucket: "main"}},
		{pkgid.Apt, Source{ID: "tool", Binaries: []string{"bin/tool"}}},
		{pkgid.Apt, Source{ID: "tool", Binaries: []string{"con"}}},
		{pkgid.Apt, Source{ID: "tool", When: When{OS: []string{"plan9"}}}},
		{pkgid.Apt, Source{ID: "tool", SharedWith: []string{"Bad Name"}}},
		{pkgid.Apt, Source{ID: "tool", SharedWith: []string{"aux"}}},
		{"zypper", Source{ID: "tool"}},
		{"release", Source{ID: "tool"}},
		{"", Source{ID: "tool"}},
	}
	for _, c := range bad {
		err := checkSource(c.m, c.s)
		if err == nil {
			t.Errorf("checkSource(%s, %+v) accepted", c.m, c.s)
			continue
		}
		if hasRawControl(err.Error()) {
			t.Errorf("raw control in %q", err.Error())
		}
	}
	if err := checkSource(pkgid.Apt, Source{ID: "gopass"}); err == nil || !strings.Contains(err.Error(), "unrelated tool") {
		t.Errorf("deny list reason missing: %v", err)
	}
}

func TestCheckManual(t *testing.T) {
	if err := checkManual(Manual{Note: "See the docs.", URL: "https://example.org/docs"}); err != nil {
		t.Error(err)
	}
	if err := checkManual(Manual{Note: "No URL is fine."}); err != nil {
		t.Error(err)
	}
	for _, m := range []Manual{
		{},
		{Note: " "},
		{Note: "a\rb"},
		{Note: strings.Repeat("n", MaxNote+1)},
		{Note: "ok", URL: "http://example.org/"},
		{Note: "ok", When: When{OS: []string{}}},
	} {
		if checkManual(m) == nil {
			t.Errorf("checkManual(%+v) accepted", m)
		}
	}
}

func TestQuote(t *testing.T) {
	long := strings.Repeat("é", 100)
	q := quote(long)
	if !strings.HasPrefix(q, `"`) || !strings.Contains(q, "(200 bytes)") || strings.Contains(q, `\x`) {
		t.Fatalf("quote(long) = %s", q)
	}
	if quote("a\x1b") != `"a\x1b"` {
		t.Fatalf("quote escapes: %s", quote("a\x1b"))
	}
}
