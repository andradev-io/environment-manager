package catalog

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// head is the start of a valid source file for the package bat.
const head = "schema: 1\nname: bat\ndescription: cat with wings\nhomepage: https://github.com/sharkdp/bat\n"

func TestParseSourceFileFull(t *testing.T) {
	src := `# a comment
schema: 1
name: bat
description: cat with syntax highlighting
homepage: https://github.com/sharkdp/bat
repository: https://github.com/sharkdp/bat
binaries: [bat]
sources:
  apt: {id: bat, binaries: [batcat]}
  dnf:
    - {id: bat, when: {minVersion: {fedora: "40"}}}
    - id: bat-legacy
      when:
        os: [linux]
        arch: [amd64, arm64]
        distro: [rhel]
  scoop: {id: bat, bucket: main}
  brew: {id: bat, sharedWith: [cat2]}
  winget: {id: sharkdp.bat, requires: []}
  nix: {id: bat, binaries: []}
manual:
  - when: {distro: [example]}
    note: See the project's installation page.
    url: https://github.com/sharkdp/bat#installation
  - note: Or build it.
`
	p, err := ParseSourceFile("bat.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := Package{
		Name: "bat", Description: "cat with syntax highlighting",
		Homepage: "https://github.com/sharkdp/bat", Repository: "https://github.com/sharkdp/bat",
		Binaries: []string{"bat"},
		Sources: map[pkgid.Manager][]Source{
			pkgid.Apt: {{ID: "bat", Binaries: []string{"batcat"}}},
			pkgid.Dnf: {
				{ID: "bat", When: When{MinVersion: map[string]string{"fedora": "40"}}},
				{ID: "bat-legacy", When: When{OS: []string{"linux"}, Arch: []string{"amd64", "arm64"}, Distro: []string{"rhel"}}},
			},
			pkgid.Scoop:  {{ID: "bat", Bucket: "main"}},
			pkgid.Brew:   {{ID: "bat", SharedWith: []string{"cat2"}}},
			pkgid.Winget: {{ID: "sharkdp.bat"}},
			pkgid.Nix:    {{ID: "bat", Binaries: []string{}}},
		},
		Manual: []Manual{
			{When: When{Distro: []string{"example"}}, Note: "See the project's installation page.", URL: "https://github.com/sharkdp/bat#installation"},
			{Note: "Or build it."},
		},
	}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("got  %+v\nwant %+v", p, want)
	}
}

func TestParseSourceFileMinimal(t *testing.T) {
	p, err := ParseSourceFile("bat.yaml", []byte(head+"manual:\n  - note: see the site\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Binaries != nil || p.Sources != nil || p.Repository != "" || len(p.Manual) != 1 {
		t.Fatalf("%+v", p)
	}
	// BOM and CRLF are accepted.
	crlf := "\xef\xbb\xbf" + strings.ReplaceAll(head+"sources:\n  apt: {id: bat}\n", "\n", "\r\n")
	if _, err := ParseSourceFile("bat.yaml", []byte(crlf)); err != nil {
		t.Fatal(err)
	}
}

func TestParseSourceFileErrors(t *testing.T) {
	apt := "sources:\n  apt: {id: bat}\n"
	cases := []struct {
		name, file, src string
		want            []string // substrings, all required
	}{
		// File name.
		{name: "folder", file: "packages/bat.yaml", src: head + apt, want: []string{"without a folder"}},
		{name: "backslash", file: `p\bat.yaml`, src: head + apt, want: []string{"without a folder"}},
		{name: "yml", file: "bat.yml", src: head + apt, want: []string{"not .yml"}},
		{name: "upper ext", file: "bat.YAML", src: head + apt, want: []string{"exactly"}},
		{name: "no ext", file: "bat", src: head + apt, want: []string{"<name>.yaml"}},
		{name: "upper stem", file: "Bat.yaml", src: head + apt, want: []string{"invalid package name"}},
		{name: "device file", file: "nul.yaml", src: strings.Replace(head, "bat", "nul", 1) + apt, want: []string{"device name"}},
		{name: "device file dot", file: "aux.x.yaml", src: head + apt, want: []string{"device name"}},
		{name: "name mismatch", file: "cat.yaml", src: head + apt, want: []string{"line 2", `key "name"`, `"bat.yaml"`}},

		// YAML level (strictyaml).
		{name: "empty", file: "bat.yaml", src: "", want: []string{"empty"}},
		{name: "comments only", file: "bat.yaml", src: "# x\n", want: []string{"only comments"}},
		{name: "utf16", file: "bat.yaml", src: "\xff\xfes\x00", want: []string{"UTF-16"}},
		{name: "tab", file: "bat.yaml", src: head + "sources:\n\tapt: {id: bat}\n", want: []string{"tab"}},
		{name: "anchor", file: "bat.yaml", src: head + "sources:\n  apt: &a {id: bat}\n  dnf: *a\n", want: []string{"anchors"}},
		{name: "merge", file: "bat.yaml", src: head + "x: &b {id: bat}\nsources:\n  apt:\n    <<: *b\n", want: []string{"line"}},
		{name: "tag", file: "bat.yaml", src: head + "sources:\n  apt: {id: !!str bat}\n", want: []string{"tags"}},
		{name: "duplicate key", file: "bat.yaml", src: head + "name: bat\n" + apt, want: []string{"duplicate key"}},
		{name: "two documents", file: "bat.yaml", src: head + apt + "---\nschema: 1\n", want: []string{"second YAML document"}},
		{name: "not a mapping", file: "bat.yaml", src: "- a\n", want: []string{"expected a mapping"}},
		{name: "too big", file: "bat.yaml", src: head + apt + "# " + strings.Repeat("x", strictyaml.MaxBytesNormal) + "\n", want: []string{"limit is"}},

		// Top-level keys.
		{name: "no schema", file: "bat.yaml", src: strings.TrimPrefix(head, "schema: 1\n") + apt, want: []string{`"schema" is required`}},
		{name: "schema capital", file: "bat.yaml", src: strings.Replace(head, "schema: 1", "Schema: 1", 1) + apt, want: []string{"line 1", `key "Schema"`, `did you mean "schema"`}},
		{name: "schema typo late", file: "bat.yaml", src: strings.Replace(head, "schema: 1\n", "", 1) + "shcema: 1\n" + apt, want: []string{"line 4", `key "shcema"`, `did you mean "schema"`}},
		{name: "schema 2", file: "bat.yaml", src: strings.Replace(head, "schema: 1", "schema: 2", 1) + apt + "newkey: x\n", want: []string{"schema 2 is not supported", "newer envmgr"}},
		{name: "schema quoted", file: "bat.yaml", src: strings.Replace(head, "schema: 1", `schema: "1"`, 1) + apt, want: []string{"whole number"}},
		{name: "schema 0", file: "bat.yaml", src: strings.Replace(head, "schema: 1", "schema: 0", 1) + apt, want: []string{"out of range"}},
		{name: "unknown key", file: "bat.yaml", src: head + apt + "homepge: https://x.org\n", want: []string{`key "homepge"`, "did you mean", "newer envmgr"}},
		{name: "release top", file: "bat.yaml", src: head + apt + "release: {}\n", want: []string{`key "release"`, "unknown key"}},
		{name: "no name", file: "bat.yaml", src: strings.Replace(head, "name: bat\n", "", 1) + apt, want: []string{`"name" is required`}},
		{name: "no description", file: "bat.yaml", src: strings.Replace(head, "description: cat with wings\n", "", 1) + apt, want: []string{`"description" is required`}},
		{name: "no homepage", file: "bat.yaml", src: strings.Replace(head, "homepage: https://github.com/sharkdp/bat\n", "", 1) + apt, want: []string{`"homepage" is required`}},
		{name: "nothing to install", file: "bat.yaml", src: head, want: []string{"at least one source or one manual"}},
		{name: "name number", file: "bat.yaml", src: strings.Replace(head, "name: bat", "name: 1.0", 1) + apt, want: []string{"quote it"}},
		{name: "name invalid", file: "bat.yaml", src: strings.Replace(head, "name: bat", "name: Bat", 1) + apt, want: []string{"line 2", "invalid package name"}},
		{name: "description empty", file: "bat.yaml", src: strings.Replace(head, "cat with wings", `""`, 1) + apt, want: []string{"description is required"}},
		{name: "description long", file: "bat.yaml", src: strings.Replace(head, "cat with wings", strings.Repeat("a", 201), 1) + apt, want: []string{"longer than 200"}},
		{name: "description bidi", file: "bat.yaml", src: strings.Replace(head, "cat with wings", `"cat \u202e"`, 1) + apt, want: []string{"line 3"}},
		{name: "description null", file: "bat.yaml", src: strings.Replace(head, "cat with wings", "null", 1) + apt, want: []string{"quote it"}},
		{name: "homepage http", file: "bat.yaml", src: strings.Replace(head, "https://github.com", "http://github.com", 1) + apt, want: []string{"line 4", "only https"}},
		{name: "homepage ip", file: "bat.yaml", src: strings.Replace(head, "github.com/sharkdp/bat", "127.0.0.1/x", 1) + apt, want: []string{"no IP address"}},
		{name: "homepage port", file: "bat.yaml", src: strings.Replace(head, "github.com", "github.com:443", 1) + apt, want: []string{"port"}},
		{name: "homepage punycode", file: "bat.yaml", src: strings.Replace(head, "github.com", "xn--gthub-n4a.com", 1) + apt, want: []string{"xn--"}},
		{name: "homepage idn", file: "bat.yaml", src: strings.Replace(head, "github.com", "gіthub.com", 1) + apt, want: []string{"printable ASCII"}},
		{name: "homepage userinfo", file: "bat.yaml", src: strings.Replace(head, "github.com", "a@github.com", 1) + apt, want: []string{"user info"}},
		{name: "repository empty", file: "bat.yaml", src: head + "repository: \"\"\n" + apt, want: []string{`key "repository"`, "empty"}},
		{name: "repository bad", file: "bat.yaml", src: head + "repository: https://localhost/x\n" + apt, want: []string{"two labels"}},
		{name: "binaries not list", file: "bat.yaml", src: head + "binaries: bat\n" + apt, want: []string{"expected a list"}},
		{name: "binary path", file: "bat.yaml", src: head + "binaries: [bin/bat]\n" + apt, want: []string{"line 5", "binary name"}},
		{name: "binary exe", file: "bat.yaml", src: head + "binaries: [bat.exe]\n" + apt, want: []string{".exe"}},

		// Sources.
		{name: "sources empty", file: "bat.yaml", src: head + "sources: {}\n", want: []string{"no sources"}},
		{name: "sources list", file: "bat.yaml", src: head + "sources: [apt]\n", want: []string{"expected a mapping"}},
		{name: "unknown manager", file: "bat.yaml", src: head + "sources:\n  aptt: {id: bat}\n", want: []string{`key "aptt"`, `did you mean "apt"`, "newer envmgr"}},
		{name: "upper manager", file: "bat.yaml", src: head + "sources:\n  Apt: {id: bat}\n", want: []string{`key "Apt"`, "unknown key"}},
		{name: "aur", file: "bat.yaml", src: head + "sources:\n  aur: {id: bat}\n", want: []string{`key "aur"`, "unknown key"}},
		{name: "zypper", file: "bat.yaml", src: head + "sources:\n  zypper: {id: bat}\n", want: []string{"line 6", `key "zypper"`, "not supported yet"}},
		{name: "apk", file: "bat.yaml", src: head + "sources:\n  apk: {id: bat}\n", want: []string{"not supported yet"}},
		{name: "release", file: "bat.yaml", src: head + "sources:\n  release: {version: 1}\n", want: []string{`key "release"`, "reserved for pinned releases"}},
		{name: "source scalar", file: "bat.yaml", src: head + "sources:\n  apt: bat\n", want: []string{"expected a source"}},
		{name: "source empty list", file: "bat.yaml", src: head + "sources:\n  apt: []\n", want: []string{"empty list"}},
		{name: "variant scalar", file: "bat.yaml", src: head + "sources:\n  apt: [bat]\n", want: []string{"expected a mapping"}},
		{name: "no id", file: "bat.yaml", src: head + "sources:\n  apt: {binaries: [bat]}\n", want: []string{`"id" is required`}},
		{name: "unknown source key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, script: x}\n", want: []string{`key "script"`, "unknown key"}},
		{name: "repo key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, repository: x}\n", want: []string{`key "repository"`}},
		{name: "env key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, env: {A: b}}\n", want: []string{`key "env"`}},
		{name: "version key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, version: x}\n", want: []string{`key "version"`}},
		{name: "id option", file: "bat.yaml", src: head + "sources:\n  apt: {id: -y}\n", want: []string{"line 6", `key "id"`, "apt id"}},
		{name: "id trailing dash", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat-}\n", want: []string{"remove the package"}},
		{name: "id space", file: "bat.yaml", src: head + "sources:\n  apt: {id: \"a b\"}\n", want: []string{"space"}},
		{name: "id tap", file: "bat.yaml", src: head + "sources:\n  brew: {id: user/tap/bat}\n", want: []string{"contains '/'"}},
		{name: "id url", file: "bat.yaml", src: head + "sources:\n  scoop: {id: \"https://x.org/a.json\", bucket: main}\n", want: []string{"scoop id"}},
		{name: "id choco config", file: "bat.yaml", src: head + "sources:\n  choco: {id: x.config}\n", want: []string{".config"}},
		{name: "id winget store", file: "bat.yaml", src: head + "sources:\n  winget: {id: 9NBLGGH4NNS1}\n", want: []string{"Store ids"}},
		{name: "id winget option", file: "bat.yaml", src: head + "sources:\n  winget: {id: -h}\n", want: []string{"winget id"}},
		{name: "id number", file: "bat.yaml", src: head + "sources:\n  apt: {id: 7}\n", want: []string{"quote it"}},
		{name: "id control escape", file: "bat.yaml", src: head + "sources:\n  apt: {id: \"bat\\u0007\"}\n", want: []string{"control character"}},
		{name: "denied", file: "bat.yaml", src: head + "sources:\n  apt: {id: gopass}\n", want: []string{"deny list", "unrelated tool"}},
		{name: "denied case", file: "bat.yaml", src: head + "sources:\n  dnf: {id: x}\n  apt: {id: gopass}\n", want: []string{"line 7", "deny list"}},
		{name: "bucket on apt", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, bucket: main}\n", want: []string{`key "bucket"`, "scoop only"}},
		{name: "scoop no bucket", file: "bat.yaml", src: head + "sources:\n  scoop: {id: bat}\n", want: []string{"needs a bucket"}},
		{name: "scoop bucket other", file: "bat.yaml", src: head + "sources:\n  scoop: {id: bat, bucket: versions}\n", want: []string{"main or extras"}},
		{name: "scoop bucket path", file: "bat.yaml", src: head + "sources:\n  scoop: {id: bat, bucket: a/b}\n", want: []string{"scoop bucket"}},
		{name: "scoop bucket case", file: "bat.yaml", src: head + "sources:\n  scoop: {id: bat, bucket: Main}\n", want: []string{"main or extras"}},
		{name: "requires token", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, requires: [libc-v2]}\n", want: []string{"unknown requires", "newer envmgr"}},
		{name: "requires scalar", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, requires: x}\n", want: []string{"expected a list"}},
		{name: "sharedWith empty", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, sharedWith: []}\n", want: []string{"empty list"}},
		{name: "sharedWith invalid", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, sharedWith: [Cat]}\n", want: []string{"invalid package name"}},
		{name: "sharedWith twice", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, sharedWith: [cat, cat]}\n", want: []string{"listed twice"}},
		{name: "source binaries bad", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, binaries: [\"a b\"]}\n", want: []string{"binary name"}},

		// When.
		{name: "when empty", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {}}\n", want: []string{"when is empty"}},
		{name: "when unknown key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {oss: [linux]}}\n", want: []string{`key "oss"`, `did you mean "os"`}},
		{name: "when libc", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {libc: [musl]}}\n", want: []string{`key "libc"`}},
		{name: "when os bad", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {os: [macos]}}\n", want: []string{`"macos" is not valid`}},
		{name: "when os empty", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {os: []}}\n", want: []string{"empty list"}},
		{name: "when os scalar", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {os: linux}}\n", want: []string{"expected a list"}},
		{name: "when arch bad", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {arch: [x86_64]}}\n", want: []string{`"x86_64" is not valid`}},
		{name: "when distro bad", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {distro: [Ubuntu]}}\n", want: []string{`"Ubuntu" is not valid`}},
		{name: "minVersion unquoted", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {minVersion: {ubuntu: 24.04}}}\n", want: []string{"quote it"}},
		{name: "minVersion int", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {minVersion: {fedora: 1}}}\n", want: []string{"quote it"}},
		{name: "minVersion bad", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {minVersion: {ubuntu: \"24.04-lts\"}}}\n", want: []string{"numbers separated"}},
		{name: "minVersion empty", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {minVersion: {}}}\n", want: []string{"minVersion is empty"}},
		{name: "minVersion windows", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {os: [windows], minVersion: {ubuntu: \"1\"}}}\n", want: []string{"linux only"}},
		{name: "minVersion key", file: "bat.yaml", src: head + "sources:\n  apt: {id: bat, when: {minVersion: {\"Ubuntu\": \"1\"}}}\n", want: []string{"not a distro ID"}},

		// Manual.
		{name: "manual empty", file: "bat.yaml", src: head + "manual: []\n", want: []string{"empty list"}},
		{name: "manual mapping", file: "bat.yaml", src: head + "manual: {note: x}\n", want: []string{"expected a list"}},
		{name: "manual no note", file: "bat.yaml", src: head + "manual:\n  - url: https://x.org\n", want: []string{`"note" is required`}},
		{name: "manual note empty", file: "bat.yaml", src: head + "manual:\n  - note: \"\"\n", want: []string{"note is required"}},
		{name: "manual note long", file: "bat.yaml", src: head + "manual:\n  - note: " + strings.Repeat("n", 501) + "\n", want: []string{"longer than 500"}},
		{name: "manual command", file: "bat.yaml", src: head + "manual:\n  - note: x\n    command: rm -rf /\n", want: []string{`key "command"`, "unknown key"}},
		{name: "manual url empty", file: "bat.yaml", src: head + "manual:\n  - note: x\n    url: \"\"\n", want: []string{"empty"}},
		{name: "manual url http", file: "bat.yaml", src: head + "manual:\n  - note: x\n    url: http://x.org\n", want: []string{"line 7", "only https"}},
		{name: "manual when bad", file: "bat.yaml", src: head + "manual:\n  - note: x\n    when: {os: [beos]}\n", want: []string{"not valid"}},
		{name: "manual requires", file: "bat.yaml", src: head + "manual:\n  - note: x\n    requires: []\n", want: []string{`key "requires"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseSourceFile(tc.file, []byte(tc.src))
			if err == nil {
				t.Fatalf("accepted: %+v", p)
			}
			if !errors.Is(err, ErrInvalidSource) || !errors.Is(err, strictyaml.ErrInvalid) {
				t.Errorf("error does not match the sentinels: %v", err)
			}
			msg := err.Error()
			t.Log(msg)
			for _, w := range tc.want {
				if !strings.Contains(msg, w) {
					t.Errorf("error %q does not contain %q", msg, w)
				}
			}
			if hasRawControl(msg) {
				t.Errorf("raw control or bidi character in %q", msg)
			}
			if !reflect.DeepEqual(p, Package{}) {
				t.Errorf("a partial package was returned: %+v", p)
			}
		})
	}
}

// TestParseSourceFileNamesFile: every error starts with the file name, and
// an unsafe file name is quoted.
func TestParseSourceFileNamesFile(t *testing.T) {
	_, err := ParseSourceFile("bat.yaml", []byte(head))
	if err == nil || !strings.HasPrefix(err.Error(), "bat.yaml: line 1: ") {
		t.Fatalf("%v", err)
	}
	_, err = ParseSourceFile("b\x1bat.yaml", []byte(head))
	if err == nil || !strings.HasPrefix(err.Error(), `"b\x1bat.yaml": `) {
		t.Fatalf("%v", err)
	}
}

func TestParseSourceFileVariantOrder(t *testing.T) {
	src := head + "sources:\n  apt:\n    - {id: b2, when: {distro: [ubuntu]}}\n    - {id: b1}\n    - {id: b2}\n"
	p, err := ParseSourceFile("bat.yaml", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range p.Sources[pkgid.Apt] {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "b2,b1,b2" {
		t.Fatalf("order %v", ids)
	}
}
