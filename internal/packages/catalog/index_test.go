package catalog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "index", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parse(t *testing.T, s string) (*Catalog, []Warning, error) {
	t.Helper()
	return ParseIndex(strings.NewReader(s))
}

// index wraps a packages object in a valid header.
func index(packages string) string {
	return `{"schema": 1, "catalog": "test", "revision": 1, "packages": {` + packages + `}}`
}

// okPkg is a minimal valid package body with the given extra members.
func okPkg(extra string) string {
	s := `"description": "a tool", "homepage": "https://example.org/tool", "sources": {"apt": [{"id": "tool"}]}`
	if extra != "" {
		s += ", " + extra
	}
	return "{" + s + "}"
}

func TestParseIndexValid(t *testing.T) {
	c, warns, err := ParseIndex(strings.NewReader(string(readFixture(t, "valid.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	if c.Schema != 1 || c.ID != "envmgr-builtin" || c.Revision != 3 || len(c.Packages) != 3 {
		t.Fatalf("header %d %q %d, %d packages", c.Schema, c.ID, c.Revision, len(c.Packages))
	}
	bat := c.Packages["bat"]
	if bat.Name != "bat" || bat.Homepage != "https://github.com/sharkdp/bat" || !reflect.DeepEqual(bat.Binaries, []string{"bat"}) {
		t.Fatalf("bat: %+v", bat)
	}
	if got := bat.Sources[pkgid.Apt]; len(got) != 1 || got[0].ID != "bat" || !reflect.DeepEqual(got[0].Binaries, []string{"batcat"}) {
		t.Fatalf("bat apt: %+v", got)
	}
	if got := bat.Sources[pkgid.Scoop]; len(got) != 1 || got[0].Bucket != "main" {
		t.Fatalf("bat scoop: %+v", got)
	}
	if got := bat.Sources[pkgid.Dnf][0]; got.Binaries != nil {
		t.Fatalf("absent binaries must stay nil (inherit), got %#v", got.Binaries)
	}
	if len(bat.Manual) != 1 || bat.Manual[0].URL == "" || !reflect.DeepEqual(bat.Manual[0].When.Distro, []string{"example"}) {
		t.Fatalf("bat manual: %+v", bat.Manual)
	}
	gp := c.Packages["gopass"]
	if mv := gp.Sources[pkgid.Dnf][0].When.MinVersion; mv["fedora"] != "1" {
		t.Fatalf("gopass dnf when: %+v", mv)
	}
	if fd := c.Packages["fd"].Sources[pkgid.Apt]; len(fd) != 2 || fd[0].When.Arch[1] != "arm64" {
		t.Fatalf("fd variants: %+v", fd)
	}
	assertSafe(t, c, warns)
}

// TestParseIndexFuture is the forward-compatibility fixture of section 4.5
// (D6): it stays in the repository for ever.
func TestParseIndexFuture(t *testing.T) {
	c, warns, err := ParseIndex(strings.NewReader(string(readFixture(t, "future-v1.json"))))
	if err != nil {
		t.Fatal(err)
	}
	rg, ok := c.Packages["ripgrep"]
	if !ok {
		t.Fatal("ripgrep missing")
	}
	if _, ok := rg.Sources[pkgid.Apt]; !ok {
		t.Error("apt with unknown fields must be kept")
	}
	if _, ok := rg.Sources[pkgid.Winget]; !ok {
		t.Error("winget must be kept")
	}
	if _, ok := rg.Sources[pkgid.Brew]; ok {
		t.Error("brew with an unknown requires token must be skipped")
	}
	if len(rg.Sources) != 2 {
		t.Errorf("sources: %v", rg.Sources)
	}
	if len(rg.Manual) != 1 {
		t.Errorf("manual: %+v", rg.Manual)
	}
	// zypper, apk, release (unknown managers), brew (requires), manual 2.
	if len(rg.NeedsNewer) != 5 {
		t.Errorf("needsNewer: %q", rg.NeedsNewer)
	}
	nt, ok := c.Packages["newtool"]
	if !ok || len(nt.NeedsNewer) != 1 || nt.Sources != nil || nt.Description != "" || nt.Homepage != "" {
		t.Errorf("newtool must be a stub with only its name and NeedsNewer: %+v", nt)
	}
	of, ok := c.Packages["onlyfuture"]
	if !ok || len(of.Sources) != 0 || len(of.NeedsNewer) != 2 || of.Description == "" {
		t.Errorf("onlyfuture: %+v", of)
	}
	// Warnings: brew source, manual 2, newtool. Unknown managers do not warn.
	if len(warns) != 3 {
		t.Errorf("warnings: %+v", warns)
	}
	for _, w := range warns {
		if !strings.Contains(w.Reason, "newer envmgr") {
			t.Errorf("warning without reason: %+v", w)
		}
	}
	assertSafe(t, c, warns)
}

func TestParseIndexRejectsWholeFile(t *testing.T) {
	deep := strings.Repeat("[", 70) + strings.Repeat("]", 70)
	cases := map[string]string{
		"empty":                    ``,
		"spaces only":              "  \n ",
		"not json":                 `schema: 1`,
		"top-level array":          `[1]`,
		"top-level string":         `"x"`,
		"bom":                      "\xef\xbb\xbf" + index(""),
		"invalid utf-8":            `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "` + "\xff" + `"}`,
		"trailing object":          index("") + `{}`,
		"trailing garbage":         index("") + ` x`,
		"truncated":                `{"schema": 1, "packages": {`,
		"duplicate top key":        `{"schema": 1, "schema": 1, "catalog": "test", "revision": 1, "packages": {}}`,
		"duplicate escaped key":    `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "a": 1, "a": 2}`,
		"duplicate package":        index(`"tool": ` + okPkg("") + `, "tool": ` + okPkg("")),
		"duplicate in unknown":     `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": [{"k": 1, "k": 2}]}`,
		"duplicate in source":      index(`"tool": {"description": "a tool", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "a", "id": "tool"}]}}`),
		"too deep":                 `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": ` + deep + `}`,
		"lone high surrogate":      `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "\ud800"}`,
		"lone low surrogate":       `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "\udc00"}`,
		"reversed surrogates":      `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "\udc00\ud800"}`,
		"no schema":                `{"catalog": "test", "revision": 1, "packages": {}}`,
		"schema case":              `{"Schema": 1, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema 2":                 `{"schema": 2, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema 0":                 `{"schema": 0, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema string":            `{"schema": "1", "catalog": "test", "revision": 1, "packages": {}}`,
		"schema float":             `{"schema": 1.0, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema exponent":          `{"schema": 1e0, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema huge":              `{"schema": 1e400, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema leading zero":      `{"schema": 01, "catalog": "test", "revision": 1, "packages": {}}`,
		"schema null":              `{"schema": null, "catalog": "test", "revision": 1, "packages": {}}`,
		"no catalog":               `{"schema": 1, "revision": 1, "packages": {}}`,
		"catalog not a name":       `{"schema": 1, "catalog": "Test Catalog", "revision": 1, "packages": {}}`,
		"catalog control":          `{"schema": 1, "catalog": "a\u001b[31m", "revision": 1, "packages": {}}`,
		"catalog number":           `{"schema": 1, "catalog": 5, "revision": 1, "packages": {}}`,
		"no revision":              `{"schema": 1, "catalog": "test", "packages": {}}`,
		"revision 0":               `{"schema": 1, "catalog": "test", "revision": 0, "packages": {}}`,
		"revision negative":        `{"schema": 1, "catalog": "test", "revision": -1, "packages": {}}`,
		"revision huge":            `{"schema": 1, "catalog": "test", "revision": 99999999999999999999999, "packages": {}}`,
		"revision fraction":        `{"schema": 1, "catalog": "test", "revision": 1.5, "packages": {}}`,
		"revision string":          `{"schema": 1, "catalog": "test", "revision": "1", "packages": {}}`,
		"no packages":              `{"schema": 1, "catalog": "test", "revision": 1}`,
		"packages case":            `{"schema": 1, "catalog": "test", "revision": 1, "Packages": {}}`,
		"packages null":            `{"schema": 1, "catalog": "test", "revision": 1, "packages": null}`,
		"packages list":            `{"schema": 1, "catalog": "test", "revision": 1, "packages": []}`,
		"utf-16":                   "\xff\xfe{\x00}\x00",
		"nul byte outside strings": "{\x00}",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			c, warns, err := parse(t, in)
			if err == nil {
				t.Fatalf("accepted: %d packages, %v", len(c.Packages), warns)
			}
			if !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("error %v does not match ErrInvalidIndex", err)
			}
			if c != nil || warns != nil {
				t.Fatal("a rejected index must return nothing else")
			}
			if hasRawControl(err.Error()) {
				t.Fatalf("raw control character in %q", err.Error())
			}
		})
	}
}

func TestParseIndexSizeLimits(t *testing.T) {
	big := index("") + strings.Repeat(" ", MaxIndexBytes)
	if _, _, err := parse(t, big); !errors.Is(err, ErrInvalidIndex) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("over 8 MiB: %v", err)
	}
	// Exactly at the limit is fine.
	head := index("")
	atLimit := head + strings.Repeat(" ", MaxIndexBytes-len(head))
	if _, _, err := parse(t, atLimit); err != nil {
		t.Fatalf("at the limit: %v", err)
	}

	var b strings.Builder
	for i := 0; i <= MaxPackages; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"p%d": {}`, i)
	}
	if _, _, err := parse(t, index(b.String())); !errors.Is(err, ErrInvalidIndex) || !strings.Contains(err.Error(), "packages, more than") {
		t.Fatalf("over 20000 packages: %v", err)
	}
}

func TestParseIndexAcceptsEdgeCases(t *testing.T) {
	cases := map[string]string{
		"empty packages":       index(""),
		"escaped backslash u":  `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "\\ud800"}`,
		"surrogate pair":       `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": "😀"}`,
		"huge unknown number":  `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": 1e999999}`,
		"depth 64":             `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "x": ` + strings.Repeat("[", 63) + strings.Repeat("]", 63) + `}`,
		"same key two objects": `{"schema": 1, "catalog": "test", "revision": 1, "packages": {}, "a": {"k": 1}, "b": {"k": 1}}`,
		"case twins unknown":   `{"schema": 1, "Schema": 2, "catalog": "test", "revision": 1, "packages": {}}`,
		"largest revision":     `{"schema": 1, "catalog": "test", "revision": 999999999999999999, "packages": {}}`,
		"trailing whitespace":  index("") + " \r\n\t",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := parse(t, in); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestParseIndexSkips checks the per-entry rules of section 4.5: each case
// is one package "tool"; want is "package" (skipped), "keep" (kept with no
// warning), or a manager or "manual 1" that is skipped while the package is
// kept.
func TestParseIndexSkips(t *testing.T) {
	src := func(sources string) string {
		return `{"description": "a tool", "homepage": "https://example.org/tool", "sources": {` + sources + `}}`
	}
	two := func(bad string) string { // apt stays valid, the other manager is tested
		return src(`"apt": [{"id": "tool"}], ` + bad)
	}
	cases := []struct {
		name, body, want string
	}{
		{"valid", okPkg(""), "keep"},
		{"unknown fields", okPkg(`"x-new": {"a": [1]}, "Description": 5`), "keep"},
		{"not an object", `[1]`, "package"},
		{"null", `null`, "package"},
		{"no description", `{"homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description null", okPkg(`"x": 1`)[:1] + `"description": null, "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description number", `{"description": 5, "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description blank", `{"description": "  ", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description newline", `{"description": "a\nb", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description escape seq", `{"description": "a\u001b[2J", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description bidi", `{"description": "abc‮def", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description too long", `{"description": "` + strings.Repeat("a", 201) + `", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"description 200", `{"description": "` + strings.Repeat("é", 200) + `", "homepage": "https://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "keep"},
		{"no homepage", `{"description": "a tool", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"homepage http", `{"description": "a tool", "homepage": "http://example.org/x", "sources": {"apt": [{"id": "tool"}]}}`, "package"},
		{"repository ip", okPkg(`"repository": "https://10.0.0.1/x"`), "package"},
		{"repository empty", okPkg(`"repository": ""`), "package"},
		{"binaries path", okPkg(`"binaries": ["../bin/sh"]`), "package"},
		{"binaries exe", okPkg(`"binaries": ["rg.exe"]`), "package"},
		{"binaries not list", okPkg(`"binaries": "rg"`), "package"},
		{"binaries null", okPkg(`"binaries": null`), "package"},
		{"sources not object", `{"description": "a tool", "homepage": "https://example.org/x", "sources": [1]}`, "package"},
		{"manual not list", okPkg(`"manual": {}`), "package"},
		{"nothing", `{"description": "a tool", "homepage": "https://example.org/x"}`, "package"},
		{"empty sources", `{"description": "a tool", "homepage": "https://example.org/x", "sources": {}}`, "package"},
		{"requires not list", okPkg(`"requires": "x"`), "package"},
		{"empty requires", okPkg(`"requires": []`), "keep"},
		{"source object not list", two(`"dnf": {"id": "tool"}`), "dnf"},
		{"source empty list", two(`"dnf": []`), "dnf"},
		{"source null", two(`"dnf": null`), "dnf"},
		{"no id", two(`"dnf": [{}]`), "dnf"},
		{"id number", two(`"dnf": [{"id": 5}]`), "dnf"},
		{"brew tap", two(`"brew": [{"id": "user/tap/tool"}]`), "brew"},
		{"scoop url", two(`"scoop": [{"id": "https://evil.example/x.json", "bucket": "main"}]`), "scoop"},
		{"apt remove suffix", src(`"apt": [{"id": "pkg-"}], "dnf": [{"id": "tool"}]`), "apt"},
		{"apt space", src(`"apt": [{"id": "a b"}], "dnf": [{"id": "tool"}]`), "apt"},
		{"choco config", two(`"choco": [{"id": "x.config"}]`), "choco"},
		{"winget option", two(`"winget": [{"id": "-h"}]`), "winget"},
		{"nix flake ref", two(`"nix": [{"id": "github:evil/flake#x"}]`), "nix"},
		{"flatpak ref file", two(`"flatpak": [{"id": "org.example.App.flatpakref"}]`), "flatpak"},
		{"denied apt gopass", src(`"apt": [{"id": "gopass"}], "dnf": [{"id": "tool"}]`), "apt"},
		{"scoop no bucket", two(`"scoop": [{"id": "tool"}]`), "scoop"},
		{"scoop other bucket", two(`"scoop": [{"id": "tool", "bucket": "my-bucket"}]`), "scoop"},
		{"scoop device bucket", two(`"scoop": [{"id": "tool", "bucket": "con"}]`), "scoop"},
		{"scoop extras", two(`"scoop": [{"id": "tool", "bucket": "extras"}]`), "keep"},
		{"bucket on dnf", two(`"dnf": [{"id": "tool", "bucket": "main"}]`), "dnf"},
		{"empty bucket on dnf", two(`"dnf": [{"id": "tool", "bucket": ""}]`), "dnf"},
		{"source binaries bad", two(`"dnf": [{"id": "tool", "binaries": ["a/b"]}]`), "dnf"},
		{"source binaries empty", two(`"dnf": [{"id": "tool", "binaries": []}]`), "keep"},
		{"one bad variant drops all", two(`"dnf": [{"id": "tool", "when": {"os": ["linux"]}}, {"id": "-x"}]`), "dnf"},
		{"bad os", two(`"dnf": [{"id": "tool", "when": {"os": ["Linux"]}}]`), "dnf"},
		{"empty os", two(`"dnf": [{"id": "tool", "when": {"os": []}}]`), "dnf"},
		{"bad arch", two(`"dnf": [{"id": "tool", "when": {"arch": ["x86_64"]}}]`), "dnf"},
		{"bad distro", two(`"dnf": [{"id": "tool", "when": {"distro": ["Fedora"]}}]`), "dnf"},
		{"when not object", two(`"dnf": [{"id": "tool", "when": []}]`), "dnf"},
		{"minVersion bad value", two(`"dnf": [{"id": "tool", "when": {"minVersion": {"fedora": "40-beta"}}}]`), "dnf"},
		{"minVersion number", two(`"dnf": [{"id": "tool", "when": {"minVersion": {"fedora": 40}}}]`), "dnf"},
		{"minVersion empty", two(`"dnf": [{"id": "tool", "when": {"minVersion": {}}}]`), "dnf"},
		{"minVersion on windows", two(`"dnf": [{"id": "tool", "when": {"os": ["windows"], "minVersion": {"fedora": "40"}}}]`), "dnf"},
		{"minVersion ok", two(`"dnf": [{"id": "tool", "when": {"os": ["linux"], "minVersion": {"fedora": "40.1"}}}]`), "keep"},
		{"source requires", two(`"dnf": [{"id": "tool", "requires": ["new"]}]`), "dnf"},
		{"source requires not list", two(`"dnf": [{"id": "tool", "requires": {}}]`), "dnf"},
		{"sharedWith ignored", two(`"dnf": [{"id": "tool", "sharedWith": [5]}]`), "keep"},
		{"unknown manager", two(`"zypper": [{"id": "-rf"}]`), "keep"},
		{"reserved release", two(`"release": "anything"`), "keep"},
		{"manager case", two(`"Apt": [{"id": "-x"}]`), "keep"},
		{"manual bad url", okPkg(`"manual": [{"note": "see", "url": "https://user@example.org/"}]`), "manual 1"},
		{"manual no note", okPkg(`"manual": [{"url": "https://example.org/"}]`), "manual 1"},
		{"manual note too long", okPkg(`"manual": [{"note": "` + strings.Repeat("n", 501) + `"}]`), "manual 1"},
		{"manual empty url", okPkg(`"manual": [{"note": "see", "url": ""}]`), "manual 1"},
		{"manual null", okPkg(`"manual": [null]`), "manual 1"},
		{"manual requires", okPkg(`"manual": [{"note": "see", "requires": ["x"]}]`), "manual 1"},
		{"manual ok", okPkg(`"manual": [{"note": "see", "url": "https://example.org/docs"}]`), "keep"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, warns, err := parse(t, index(`"tool": `+tc.body))
			if err != nil {
				t.Fatal(err)
			}
			p, kept := c.Packages["tool"]
			switch tc.want {
			case "keep":
				if !kept || len(warns) != 0 {
					t.Fatalf("kept %v, warnings %+v", kept, warns)
				}
			case "package":
				if kept {
					t.Fatalf("package kept: %+v", p)
				}
				if len(warns) != 1 || warns[0].Package != "tool" || warns[0].Source != "" {
					t.Fatalf("warnings %+v", warns)
				}
			default:
				if !kept {
					t.Fatalf("package skipped, warnings %+v", warns)
				}
				if len(warns) != 1 || warns[0].Source != tc.want {
					t.Fatalf("want one warning for %s, got %+v", tc.want, warns)
				}
				if !strings.HasPrefix(tc.want, "manual") {
					if _, ok := p.Sources[pkgid.Manager(tc.want)]; ok {
						t.Fatalf("%s source kept", tc.want)
					}
				} else if len(p.Manual) != 0 {
					t.Fatalf("manual kept: %+v", p.Manual)
				}
			}
			assertSafe(t, c, warns)
		})
	}
}

func TestParseIndexNames(t *testing.T) {
	body := okPkg("")
	in := index(`"con": ` + body + `, "nul.tool": ` + body + `, "Tool": ` + body + `, "a..b": ` + body +
		`, "-x": ` + body + `, "bad\u001b[31m": ` + body + `, "‮rtl": ` + body + `, "ok": ` + body +
		`, "rip-grep": ` + body + `, "ripgrep": ` + body + `, "rip_grep": ` + body + `, "com10": ` + body)
	c, warns, err := parse(t, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Packages) != 2 || c.Packages["ok"].Name != "ok" || c.Packages["com10"].Name != "com10" {
		t.Fatalf("packages: %v", keysOf(c.Packages))
	}
	if len(warns) != 10 {
		t.Fatalf("warnings (%d): %+v", len(warns), warns)
	}
	for _, w := range warns {
		if strings.Contains(w.Package, "rip") && !strings.Contains(w.Reason, "lookalike") {
			t.Errorf("lookalike reason: %+v", w)
		}
	}
	assertSafe(t, c, warns)
}

func TestParseIndexDeterministic(t *testing.T) {
	in := string(readFixture(t, "future-v1.json"))
	c1, w1, err1 := parse(t, in)
	c2, w2, err2 := parse(t, in)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if !reflect.DeepEqual(c1, c2) || !reflect.DeepEqual(w1, w2) {
		t.Fatal("two parses of the same index differ")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

func TestParseIndexReaders(t *testing.T) {
	if _, _, err := ParseIndex(nil); !errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("nil reader: %v", err)
	}
	if _, _, err := ParseIndex(failingReader{}); err == nil || errors.Is(err, ErrInvalidIndex) {
		t.Fatalf("read error must be reported as such: %v", err)
	}
}

func keysOf(m map[string]Package) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// hasRawControl reports whether s holds a control, format or line separator
// character that would reach a terminal raw.
func hasRawControl(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return true
		}
	}
	return false
}

// assertSafe checks the invariant of an index that survived parsing: every
// value is safe to print and every id is safe on a command line.
func assertSafe(t testing.TB, c *Catalog, warns []Warning) {
	t.Helper()
	for _, w := range warns {
		if hasRawControl(w.Package) || hasRawControl(w.Source) || hasRawControl(w.Reason) {
			t.Fatalf("raw control character in warning %+v", w)
		}
	}
	if c == nil {
		return
	}
	if err := pkgid.CheckText(c.ID, 64); err != nil || !pkgid.ValidName(c.ID) {
		t.Fatalf("catalog id %q", c.ID)
	}
	folds := map[string]string{}
	for name, p := range c.Packages {
		if p.Name != name {
			t.Fatalf("package %q has Name %q", name, p.Name)
		}
		if err := checkName(name); err != nil {
			t.Fatalf("kept invalid name: %v", err)
		}
		if other, dup := folds[fold(name)]; dup {
			t.Fatalf("kept lookalikes %q and %q", name, other)
		}
		folds[fold(name)] = name
		for _, s := range p.NeedsNewer {
			if pkgid.CheckText(s, 1000) != nil {
				t.Fatalf("unsafe NeedsNewer %q", s)
			}
		}
		if len(p.NeedsNewer) > 0 && p.Description == "" {
			if p.Sources != nil || p.Manual != nil || p.Binaries != nil || p.Homepage != "" {
				t.Fatalf("stub package %q holds data: %+v", name, p)
			}
			continue
		}
		if err := checkPackageFields(p); err != nil {
			t.Fatalf("kept package %q: %v", name, err)
		}
		for m, list := range p.Sources {
			if len(list) == 0 {
				t.Fatalf("%q: empty %s list kept", name, m)
			}
			for _, s := range list {
				if err := pkgid.CheckID(m, s.ID); err != nil {
					t.Fatalf("%q: kept id: %v", name, err)
				}
				if _, denied := pkgid.Denied(m, s.ID); denied {
					t.Fatalf("%q: kept denied %s id %q", name, m, s.ID)
				}
				if err := checkSource(m, s); err != nil {
					t.Fatalf("%q: kept source: %v", name, err)
				}
				if len(s.Requires) != 0 || s.SharedWith != nil {
					t.Fatalf("%q: kept requires or sharedWith: %+v", name, s)
				}
			}
		}
		for _, e := range p.Manual {
			if err := checkManual(e); err != nil {
				t.Fatalf("%q: kept manual: %v", name, err)
			}
		}
	}
}
