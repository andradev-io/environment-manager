package pkgfile

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

const sample = `version: 1                     # required
description: my workstation    # optional
prefer:                        # optional, per OS
  linux:   [native, nix, flatpak]
  darwin:  [brew]
  windows: [winget, scoop, choco]
groups:                        # required, at least one
  base: [git, ripgrep, neovim]
  dev:
    - go
    - docker: {os: [linux, darwin]}
  desktop:
    - firefox: {via: flatpak}
  work:
    - my-tool: {apt: my-tool-pkg, binaries: [mytool]}
    - other:   {scoop: {id: other, bucket: my-bucket}}
`

func TestParseSample(t *testing.T) {
	f, err := Parse([]byte(sample), Private)
	if err != nil {
		t.Fatal(err)
	}
	want := &File{
		Version: 1, Description: "my workstation", Effective: Private,
		Prefer: map[string][]string{
			"linux":   {"native", "nix", "flatpak"},
			"darwin":  {"brew"},
			"windows": {"winget", "scoop", "choco"},
		},
		Groups: []Group{
			{Name: "base", Items: []Item{{Name: "git", Line: 8}, {Name: "ripgrep", Line: 8}, {Name: "neovim", Line: 8}}},
			{Name: "dev", Items: []Item{{Name: "go", Line: 10}, {Name: "docker", OS: []string{"linux", "darwin"}, Line: 11}}},
			{Name: "desktop", Items: []Item{{Name: "firefox", Via: pkgid.Flatpak, Line: 13}}},
			{Name: "work", Items: []Item{
				{Name: "my-tool", Map: map[pkgid.Manager]Mapping{pkgid.Apt: {ID: "my-tool-pkg"}}, Binaries: []string{"mytool"}, Line: 15},
				{Name: "other", Map: map[pkgid.Manager]Mapping{pkgid.Scoop: {ID: "other", Bucket: "my-bucket"}}, Line: 16},
			}},
		},
	}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("got  %+v\nwant %+v", f, want)
	}
	// The same file under Public: the work group is refused.
	if _, err := Parse([]byte(sample), Public); err == nil || !strings.Contains(err.Error(), "line 15") {
		t.Fatalf("public sample: %v", err)
	}
}

func TestParseCRLFAndBOM(t *testing.T) {
	lf, err := Parse([]byte(sample), Private)
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(sample, "\n", "\r\n")
	for _, src := range []string{crlf, "\ufeff" + sample, "\ufeff" + crlf, strings.TrimSuffix(sample, "\n")} {
		f, err := Parse([]byte(src), Private)
		if err != nil {
			t.Fatalf("%q: %v", src[:12], err)
		}
		if !reflect.DeepEqual(f, lf) {
			t.Fatalf("%q reads differently", src[:12])
		}
	}
}

// pub is a file that is valid under both policies.
const pub = "version: 1\ngroups:\n  base: [git]\n"

func TestParseAccepted(t *testing.T) {
	cases := []struct {
		name string
		src  string
		p    Policy
		chk  func(*File) bool
	}{
		{"minimal public", pub, Public, func(f *File) bool { return f.Effective == Public && f.Groups[0].Items[0].Name == "git" }},
		{"minimal private", pub, Private, func(f *File) bool { return f.Effective == Private }},
		{"unknown policy is public", pub, Policy(7), func(f *File) bool { return f.Effective == Public }},
		{"negative policy is public", pub, Policy(-1), func(f *File) bool { return f.Effective == Public }},
		{"flow root", "{version: 1, groups: {base: [git]}}", Private, func(f *File) bool { return f.Groups[0].Name == "base" }},
		{"empty group", "version: 1\ngroups:\n  base: []\n", Public, func(f *File) bool { return len(f.Groups[0].Items) == 0 }},
		{"quoted name", "version: 1\ngroups:\n  base: [\"git\"]\n", Public, func(f *File) bool { return f.Groups[0].Items[0].Name == "git" }},
		{"empty options", "version: 1\ngroups:\n  base:\n    - git: {}\n", Public, func(f *File) bool { return reflect.DeepEqual(f.Groups[0].Items[0], Item{Name: "git", Line: 4}) }},
		{"block options", "version: 1\ngroups:\n  base:\n    - git:\n        os: [linux]\n        arch: [arm64, amd64]\n        distro: [ubuntu, fedora]\n", Public,
			func(f *File) bool {
				it := f.Groups[0].Items[0]
				return reflect.DeepEqual(it.OS, []string{"linux"}) && reflect.DeepEqual(it.Arch, []string{"arm64", "amd64"}) && reflect.DeepEqual(it.Distro, []string{"ubuntu", "fedora"})
			}},
		{"via every manager", "version: 1\ngroups:\n  g:\n    - a: {via: brew-cask}\n", Public, func(f *File) bool { return f.Groups[0].Items[0].Via == pkgid.BrewCask }},
		{"prefer release accepted", "version: 1\nprefer: {linux: [release, native], darwin: [release], windows: [release, winget]}\ngroups: {g: [a]}\n", Public,
			func(f *File) bool { return reflect.DeepEqual(f.Prefer["linux"], []string{"release", "native"}) }},
		{"prefer empty", "version: 1\nprefer: {}\ngroups: {g: [a]}\n", Public, func(f *File) bool { return f.Prefer != nil && len(f.Prefer) == 0 }},
		{"prefer empty list", "version: 1\nprefer: {linux: []}\ngroups: {g: [a]}\n", Public, func(f *File) bool { return f.Prefer["linux"] != nil }},
		{"no prefer", pub, Public, func(f *File) bool { return f.Prefer == nil }},
		{"description empty", "version: 1\ndescription: \"\"\ngroups: {g: [a]}\n", Public, func(f *File) bool { return f.Description == "" }},
		{"description unicode", "version: 1\ndescription: café ☕\ngroups: {g: [a]}\n", Public, func(f *File) bool { return f.Description == "café ☕" }},
		{"binaries empty private", "version: 1\ngroups:\n  g:\n    - a: {binaries: []}\n", Private, func(f *File) bool { b := f.Groups[0].Items[0].Binaries; return b != nil && len(b) == 0 }},
		{"mapping forms", "version: 1\ngroups:\n  g:\n    - a: {apt: a1, dnf: {id: a2}, brew: \"a3\", winget: Vendor.A, nix: python3Packages.a, flatpak: org.a.App, choco: a.b, pacman: a@b, brew-cask: a, scoop: {id: a, bucket: extras}}\n", Private,
			func(f *File) bool {
				m := f.Groups[0].Items[0].Map
				return len(m) == 10 && m[pkgid.Dnf].ID == "a2" && m[pkgid.Scoop].Bucket == "extras" && m[pkgid.Brew].ID == "a3"
			}},
		{"comments anywhere", "# head\nversion: 1 # v\ngroups: # g\n  base: [git] # x\n# tail\n", Public, func(f *File) bool { return true }},
		{"document markers", "---\nversion: 1\ngroups: {g: [a]}\n...\n", Public, func(f *File) bool { return true }},
		{"origin with owner", "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups: {g: [a]}\n", Private,
			func(f *File) bool {
				return f.Effective == Public && *f.Origin == FileOrigin{Ref: "hub:ana/work", OwnerID: 123}
			}},
		{"origin single quotes", "version: 1\norigin: {ref: 'hub:x'}\ngroups: {g: [a]}\n", Public, func(f *File) bool { return f.Origin.Ref == "hub:x" && f.Origin.OwnerID == 0 }},
		{"origin quoted key", "version: 1\n\"origin\": {ref: \"hub:x\"}\ngroups: {g: [a]}\n", Private, func(f *File) bool { return f.Origin != nil && f.Effective == Public }},
		{"origin escaped key", "version: 1\n\"\\x6frigin\": {ref: \"hub:x\"}\ngroups: {g: [a]}\n", Private, func(f *File) bool { return f.Origin != nil && f.Effective == Public }},
		{"origin in flow root", "{version: 1, origin: {ref: \"hub:x\"}, groups: {g: [a]}}", Private, func(f *File) bool { return f.Effective == Public }},
		{"origin last", "version: 1\ngroups: {g: [a]}\norigin: {ref: \"hub:x\"}", Private, func(f *File) bool { return f.Effective == Public }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte(tc.src), tc.p)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.chk(f) {
				t.Fatalf("unexpected result %+v", f)
			}
			if f.Origin != nil && f.Effective != Public {
				t.Fatal("origin must make the file public")
			}
		})
	}
}

func TestParseRejected(t *testing.T) {
	g := func(items string) string { return "version: 1\ngroups:\n  g:\n    - " + items + "\n" }
	cases := []struct {
		name string
		src  string
		p    Policy
		line int // 0: not checked; -1: no line
		want string
	}{
		// File level (section 8 row 1-2).
		{"typo prefer", "version: 1\nperfer: {linux: [nix]}\ngroups: {g: [a]}\n", Private, 2, `key "perfer": unknown key; did you mean "prefer"? (a newer envmgr may support it)`},
		{"typo Groups", "version: 1\nGroups: {g: [a]}\n", Private, 2, `did you mean "groups"?`},
		{"unknown key", "version: 1\ngroups: {g: [a]}\nenv: {A: b}\n", Private, 3, "a newer envmgr may support it"},
		{"tabs", "version: 1\ngroups:\n\tg: [a]\n", Private, 3, "tab"},
		{"utf16", "\xff\xfev\x00", Private, -1, "Set-Content -Encoding utf8"},
		{"empty", "", Private, -1, "empty"},
		{"only comments", "# nothing\n", Private, -1, "only comments"},
		{"not a mapping", "- git\n", Private, 1, "must be a mapping"},
		{"scalar root", "git\n", Private, 1, "must be a mapping"},
		{"two documents", pub + "---\n" + pub, Private, 4, "second YAML document"},
		{"anchor", "version: 1\ngroups:\n  a: &x [git]\n  b: *x\n", Private, 3, "anchors"},
		{"merge key", "version: 1\ngroups:\n  g:\n    - a: {<<: {apt: x}}\n", Private, 4, ""},
		{"tag", "version: 1\ngroups: !!map {g: [a]}\n", Private, 2, "tags"},
		{"duplicate key", "version: 1\ngroups: {g: [a]}\ngroups: {h: [b]}\n", Private, 3, "duplicate key"},
		{"duplicate origin", "version: 1\norigin: {ref: \"a\"}\norigin: {ref: \"b\"}\ngroups: {g: [a]}\n", Private, 3, "duplicate key"},
		{"duplicate group", "version: 1\ngroups:\n  g: [a]\n  g: [b]\n", Private, 4, "duplicate key"},

		// version.
		{"no version", "groups: {g: [a]}\n", Private, -1, `"version" is required`},
		{"version capitalised", "Version: 1\ngroups: {g: [a]}\n", Private, 1, `key "Version": unknown key; did you mean "version"?`},
		{"version typo", "groups: {g: [a]}\nverison: 1\n", Private, 2, `did you mean "version"?`},
		{"version newer before unknown keys", "newkey: 1\nversion: 3\n", Private, 2, "update envmgr"},
		{"version newer", "version: 2\ngroups: {g: [a]}\nnewkey: 1\n", Private, 1, "this file is version 2; this envmgr reads version 1 only: update envmgr"},
		{"version zero", "version: 0\ngroups: {g: [a]}\n", Private, 1, "version 0 is not valid"},
		{"version negative", "version: -1\ngroups: {g: [a]}\n", Private, 1, "out of range"},
		{"version quoted", "version: \"1\"\ngroups: {g: [a]}\n", Private, 1, "without quotes"},
		{"version float", "version: 1.0\ngroups: {g: [a]}\n", Private, 1, "whole number"},
		{"version huge", "version: 99999999999999999999\ngroups: {g: [a]}\n", Private, 1, ""},
		{"version empty", "version:\ngroups: {g: [a]}\n", Private, 1, "required"},

		// description.
		{"description long", "version: 1\ndescription: " + strings.Repeat("x", 201) + "\ngroups: {g: [a]}\n", Private, 2, "longer than 200"},
		{"description format char", "version: 1\ndescription: \"a\\u200bb\"\ngroups: {g: [a]}\n", Private, 2, "invisible"},
		{"description number", "version: 1\ndescription: 12\ngroups: {g: [a]}\n", Private, 2, "quote it"},
		{"description list", "version: 1\ndescription: [a]\ngroups: {g: [a]}\n", Private, 2, "expected text"},

		// prefer.
		{"prefer os unknown", "version: 1\nprefer: {linux: [nix], freebsd: [pkg]}\ngroups: {g: [a]}\n", Private, 2, `key "freebsd": unknown key`},
		{"prefer macos", "version: 1\nprefer: {macos: [brew]}\ngroups: {g: [a]}\n", Private, 2, "write darwin"},
		{"prefer not list", "version: 1\nprefer: {linux: nix}\ngroups: {g: [a]}\n", Private, 2, "prefer linux is a list"},
		{"prefer not mapping", "version: 1\nprefer: [nix]\ngroups: {g: [a]}\n", Private, 2, "expected a mapping"},
		{"prefer unknown token", "version: 1\nprefer: {linux: [nixx]}\ngroups: {g: [a]}\n", Private, 2, `did you mean "nix"?`},
		{"prefer reserved", "version: 1\nprefer: {linux: [zypper]}\ngroups: {g: [a]}\n", Private, 2, "zypper is not supported yet"},
		{"prefer native on darwin", "version: 1\nprefer: {darwin: [native]}\ngroups: {g: [a]}\n", Private, 2, "native means the Linux"},
		{"prefer case", "version: 1\nprefer: {linux: [Nix]}\ngroups: {g: [a]}\n", Private, 2, `did you mean "nix"?`},
		{"prefer line of token", "version: 1\nprefer:\n  linux:\n    - nix\n    - bogus\ngroups: {g: [a]}\n", Private, 5, "bogus"},

		// groups.
		{"no groups", "version: 1\n", Private, -1, `"groups" is required`},
		{"groups empty", "version: 1\ngroups: {}\n", Private, 2, "groups is empty"},
		{"groups null", "version: 1\ngroups:\n", Private, 2, "groups is a mapping"},
		{"groups list", "version: 1\ngroups: [git]\n", Private, 2, "groups is a mapping"},
		{"group scalar", "version: 1\ngroups:\n  base: git\n", Private, 3, `a group is a list of package names, such as base: [git, ripgrep]`},
		{"group null", "version: 1\ngroups:\n  base:\n", Private, 3, "found no value"},
		{"group name bad", "version: 1\ngroups:\n  Base: [git]\n", Private, 3, `invalid group name "Base"`},
		{"group name dots", "version: 1\ngroups:\n  a..b: [git]\n", Private, 3, "invalid group name"},
		{"group name number", "version: 1\ngroups:\n  1: [git]\n", Private, 3, "quote it"},

		// items (section 8 row 3).
		{"comma item", "version: 1\ngroups:\n  base:\n    - go, git\n", Private, 4, "one name per item"},
		{"item bad name", g("Git"), Private, 4, `invalid package name "Git"`},
		{"item hostile name", g("\"a\\u001b[31m\""), Private, 4, "control character"},
		{"item number", g("7"), Private, 4, "quote it"},
		{"item null", g("null"), Private, 4, "quote it"},
		{"item list", "version: 1\ngroups:\n  g:\n    - [a, b]\n", Private, 4, "found a list"},
		{"item two keys", "version: 1\ngroups:\n  g:\n    - a: {os: [linux]}\n      b: {os: [linux]}\n", Private, 4, "found 2 keys"},
		{"item misindented option", "version: 1\ngroups:\n  g:\n    - a:\n      os: [linux]\n", Private, 4, "found 2 keys"},
		{"item null options", "version: 1\ngroups:\n  g:\n    - a:\n", Private, 4, "for no options write the name alone"},
		{"item scalar options", g("a: linux"), Private, 4, "are a mapping"},
		{"item key number", g("1: {os: [linux]}"), Private, 4, "quote it"},

		// options.
		{"option unknown", g("a: {oss: [linux]}"), Private, 4, `did you mean "os"?`},
		{"option binary", g("a: {binries: [x]}"), Private, 4, `did you mean "binaries"?`},
		{"option version", g("a: {version: \"1.2\"}"), Private, 4, "version pinning is not supported"},
		{"option version public", g("a: {version: \"1.2\"}"), Public, 4, "version pinning is not supported"},
		{"os scalar", g("a: {os: linux}"), Private, 4, "os is a list"},
		{"os empty", g("a: {os: []}"), Private, 4, "empty list"},
		{"os bad", g("a: {os: [macos]}"), Private, 4, "macOS is darwin"},
		{"os case", g("a: {os: [Linux]}"), Private, 4, `did you mean "linux"?`},
		{"arch bad", g("a: {arch: [x86_64]}"), Private, 4, "not a valid arch"},
		{"distro bad", g("a: {distro: [Ubuntu]}"), Private, 4, "not a valid distro"},
		{"distro long", g("a: {distro: [" + strings.Repeat("a", 33) + "]}"), Private, 4, "not a valid distro"},
		{"via bad", g("a: {via: aptt}"), Private, 4, `did you mean "apt"?`},
		{"via release", g("a: {via: release}"), Private, 4, "via: release is not supported in version 1"},
		{"via reserved", g("a: {via: apk}"), Private, 4, "apk is not supported yet"},
		{"via list", g("a: {via: [apt]}"), Private, 4, "expected text"},
		{"reserved manager key", g("a: {zypper: a}"), Private, 4, "zypper is not supported yet"},
		{"reserved release key", g("a: {release: a}"), Private, 4, "reserved for pinned releases"},
		{"reserved key public", g("a: {apk: a}"), Public, 4, "apk is not supported yet"},
		{"manager key case", g("a: {Apt: a}"), Private, 4, `did you mean "apt"?`},
		{"binaries bad", g("a: {binaries: [rg.exe]}"), Private, 4, "without the .exe extension"},
		{"binaries path", g("a: {binaries: [bin/rg]}"), Private, 4, "no path"},
		{"binaries scalar", g("a: {binaries: rg}"), Private, 4, "expected a list"},

		// mappings (section 8 rows 5 and 6).
		{"brew tap", g(`a: {brew: "user/tap/tool"}`), Private, 4, "invalid brew id"},
		{"scoop url", g(`a: {scoop: {id: "https://example.com/x.json", bucket: main}}`), Private, 4, "invalid scoop id"},
		{"scoop string url", g(`a: {scoop: "https://example.com/x.json"}`), Private, 4, "invalid scoop id"},
		{"scoop string", g(`a: {scoop: xx}`), Private, 4, `scoop needs a bucket: write scoop: {id: "xx", bucket: main}`},
		{"scoop no bucket bad id", g(`a: {scoop: {id: "a/b"}}`), Private, 4, "invalid scoop id"},
		{"scoop denied before bucket", g(`a: {apt: {id: gopass, bucket: main}}`), Private, 4, "deny list"},
		{"scoop no bucket", g(`a: {scoop: {id: x}}`), Private, 4, "scoop needs a bucket"},
		{"scoop bad bucket", g(`a: {scoop: {id: x, bucket: "a/b"}}`), Private, 4, "invalid scoop bucket"},
		{"scoop device bucket", g(`a: {scoop: {id: x, bucket: nul}}`), Private, 4, "device"},
		{"bucket not scoop", g(`a: {apt: {id: xx, bucket: main}}`), Private, 4, "a bucket is for scoop only"},
		{"apt trailing dash", g(`a: {apt: "pkg-"}`), Private, 4, "invalid apt id"},
		{"apt space", g(`a: {apt: "a b"}`), Private, 4, "invalid apt id"},
		{"choco config", g(`a: {choco: "x.config"}`), Private, 4, "invalid choco id"},
		{"winget option", g(`a: {winget: "-h"}`), Private, 4, "invalid winget id"},
		{"apt option", g(`a: {apt: "-o"}`), Private, 4, "invalid apt id"},
		{"nix flake ref", g(`a: {nix: "github:x/y#z"}`), Private, 4, "invalid nix id"},
		{"empty id", g(`a: {apt: ""}`), Private, 4, "invalid apt id"},
		{"null id", g(`a: {apt: }`), Private, 4, "a value is required"},
		{"id number", g(`a: {apt: 7}`), Private, 4, "quote it"},
		{"mapping unknown key", g(`a: {apt: {id: x, repo: y}}`), Private, 4, `key "repo": unknown key`},
		{"mapping no id", g(`a: {apt: {}}`), Private, 4, "needs id"},
		{"mapping list", g(`a: {apt: [x]}`), Private, 4, "found a list"},
		{"deny list", g(`a: {apt: gopass}`), Private, 4, "deny list: the Debian and Ubuntu package of this name is an unrelated tool"},
		{"deny list case", g(`a: {apt: GoPass}`), Private, 4, ""},

		// Public refuses each private key (section 4.4 table).
		{"public apt", g(`a: {apt: a}`), Public, 4, "a manager id for a is not allowed in someone else's package file"},
		{"public binaries", g(`a: {binaries: [a]}`), Public, 4, "binaries for a is not allowed"},
		{"public binaries empty", g(`a: {binaries: []}`), Public, 4, "binaries for a is not allowed"},
		{"public invalid id still refused", g(`a: {apt: "-x"}`), Public, 4, "not allowed in someone else's"},
		{"public flow root", "{version: 1, groups: {g: [{a: {apt: a}}]}}", Public, 1, "not allowed"},

		// releases (4.4).
		{"releases", "version: 1\nreleases: {}\ngroups: {g: [a]}\n", Private, 2, "reserved for pinned releases"},
		{"releases public", "version: 1\nreleases: true\ngroups: {g: [a]}\n", Public, 2, "reserved for pinned releases"},

		// origin (section 8 rows 12, 13).
		{"origin makes public", "version: 1\norigin: {ref: \"hub:ana/work\"}\ngroups:\n  g:\n    - a: {apt: a}\n", Private, 5, `this file is a copy of someone else's setup (origin "hub:ana/work"), which may use catalog names only; to make the copy your own, run envmgr packages adopt`},
		{"origin binaries", "version: 1\norigin: {ref: \"x\"}\ngroups:\n  g:\n    - a: {binaries: [a]}\n", Private, 5, "envmgr packages adopt"},
		{"origin after groups", "version: 1\ngroups:\n  g:\n    - a: {apt: a}\norigin: {ref: \"x\"}\n", Private, 4, "envmgr packages adopt"},
		{"origin multi-line flow", "version: 1\norigin: {ref: \"x\",\n  ownerId: 1}\ngroups: {g: [a]}\n", Private, 2, "one line"},
		{"origin block", "version: 1\norigin:\n  ref: \"x\"\ngroups: {g: [a]}\n", Private, 2, "one line"},
		{"origin scalar", "version: 1\norigin: hub:ana\ngroups: {g: [a]}\n", Private, 2, "one line"},
		{"origin null", "version: 1\norigin:\ngroups: {g: [a]}\n", Private, 2, "found no value"},
		{"origin empty", "version: 1\norigin: {}\ngroups: {g: [a]}\n", Private, 2, "needs ref"},
		{"origin unquoted ref", "version: 1\norigin: {ref: hub}\ngroups: {g: [a]}\n", Private, 2, "in quotes"},
		{"origin empty ref", "version: 1\norigin: {ref: \"\"}\ngroups: {g: [a]}\n", Private, 2, "ref is empty"},
		{"origin blank ref", "version: 1\norigin: {ref: \" \"}\ngroups: {g: [a]}\n", Private, 2, "ref is empty or blank"},
		{"origin wide blank ref", "version: 1\norigin: {ref: \"\u3000\u00a0\"}\ngroups: {g: [a]}\n", Private, 2, "ref is empty or blank"},
		{"origin padded ref", "version: 1\norigin: {ref: \" hub:a\"}\ngroups: {g: [a]}\n", Private, 2, "starts or ends with a space"},
		{"origin trailing space ref", "version: 1\norigin: {ref: 'hub:a '}\ngroups: {g: [a]}\n", Private, 2, "starts or ends with a space"},
		{"origin long ref", "version: 1\norigin: {ref: \"" + strings.Repeat("x", 201) + "\"}\ngroups: {g: [a]}\n", Private, 2, "longer than 200"},
		{"origin bidi ref", "version: 1\norigin: {ref: \"a\\u2066b\"}\ngroups: {g: [a]}\n", Private, 2, ""},
		{"origin format ref", "version: 1\norigin: {ref: \"a\\u200bb\"}\ngroups: {g: [a]}\n", Private, 2, "invisible"},
		{"origin ref list", "version: 1\norigin: {ref: [a]}\ngroups: {g: [a]}\n", Private, 2, "expected text"},
		{"origin unknown key", "version: 1\norigin: {ref: \"x\", trust: private}\ngroups: {g: [a]}\n", Private, 2, `key "trust": unknown key`},
		{"origin owner zero", "version: 1\norigin: {ref: \"x\", ownerId: 0}\ngroups: {g: [a]}\n", Private, 2, "out of range"},
		{"origin owner negative", "version: 1\norigin: {ref: \"x\", ownerId: -4}\ngroups: {g: [a]}\n", Private, 2, "out of range"},
		{"origin owner quoted", "version: 1\norigin: {ref: \"x\", ownerId: \"4\"}\ngroups: {g: [a]}\n", Private, 2, "without quotes"},
		{"origin owner hex", "version: 1\norigin: {ref: \"x\", ownerId: 0x10}\ngroups: {g: [a]}\n", Private, 2, "decimal"},
		{"origin key case", "version: 1\nOrigin: {ref: \"x\"}\ngroups: {g: [a]}\n", Private, 2, `did you mean "origin"?`},
		{"origin nested", g("a: {origin: {ref: \"x\"}}"), Private, 4, "unknown key"},
		{"origin complex key", "version: 1\n? origin\n: {ref: \"x\"}\ngroups: {g: [a]}\n", Private, 2, "one line"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte(tc.src), tc.p)
			if err == nil {
				t.Fatalf("accepted: %+v", f)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %q does not match ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			if strings.ContainsAny(err.Error(), "\x1b\n\r\u202e\u2066\u200b") {
				t.Fatalf("raw control in %q", err)
			}
			var se *strictyaml.Error
			if !errors.As(err, &se) {
				t.Fatalf("not a *strictyaml.Error: %T", err)
			}
			switch {
			case tc.line > 0 && se.Line != tc.line:
				t.Fatalf("line %d, want %d (%v)", se.Line, tc.line, err)
			case tc.line < 0 && se.Line != 0:
				t.Fatalf("line %d, want none (%v)", se.Line, err)
			}
		})
	}
}

// TestPublicRejectsEveryPrivateKey: every manager key and binaries, under
// Public and under an origin.
func TestPublicRejectsEveryPrivateKey(t *testing.T) {
	keys := map[string]string{"binaries": "[x]"}
	for _, m := range pkgid.All() {
		v := "xx"
		if m == pkgid.Scoop {
			v = "{id: xx, bucket: main}"
		}
		if m == pkgid.Winget || m == pkgid.Flatpak {
			v = "a.b.c"
		}
		keys[string(m)] = v
	}
	for k, v := range keys {
		item := fmt.Sprintf("    - a: {%s: %s}\n", k, v)
		priv := "version: 1\ngroups:\n  g:\n" + item
		if _, err := Parse([]byte(priv), Private); err != nil {
			t.Fatalf("%s private: %v", k, err)
		}
		if _, err := Parse([]byte(priv), Public); err == nil || !strings.Contains(err.Error(), "not allowed") || strings.Contains(err.Error(), "adopt") {
			t.Fatalf("%s public: %v", k, err)
		}
		withOrigin := "version: 1\norigin: {ref: \"hub:a/b\"}\ngroups:\n  g:\n" + item
		for _, p := range []Policy{Private, Public} {
			if _, err := Parse([]byte(withOrigin), p); err == nil || !strings.Contains(err.Error(), "envmgr packages adopt") {
				t.Fatalf("%s origin %v: %v", k, p, err)
			}
		}
	}
}

// TestOriginTrust: the origin key lowers trust under both policies, and no
// value raises it.
func TestOriginTrust(t *testing.T) {
	src := "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 7}\ngroups:\n  base: [git, ripgrep]\n"
	for _, p := range []Policy{Private, Public, Policy(2), Policy(-3)} {
		f, err := Parse([]byte(src), p)
		if err != nil {
			t.Fatal(err)
		}
		if f.Effective != Public || f.Origin == nil || f.Origin.Ref != "hub:ana/work" || f.Origin.OwnerID != 7 {
			t.Fatalf("policy %v: %+v", p, f)
		}
	}
	// Only Private without origin is Private.
	for p, want := range map[Policy]Policy{Private: Private, Public: Public, Policy(2): Public, Policy(-1): Public} {
		f, err := Parse([]byte(pub), p)
		if err != nil || f.Effective != want {
			t.Fatalf("policy %v: %v %v", p, f, err)
		}
	}
	// An origin file is held to the public size limit, even under Private.
	pad := "# " + strings.Repeat("x", MaxBytesPublic) + "\n"
	if _, err := Parse([]byte(src+pad), Private); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("large origin file: %v", err)
	}
	if _, err := Parse([]byte(pub+pad), Private); err != nil {
		t.Fatalf("large private file: %v", err)
	}
	if _, err := Parse([]byte(pub+pad), Public); err == nil || !strings.Contains(err.Error(), "limit is 65536") {
		t.Fatalf("large public file: %v", err)
	}
	big := "# " + strings.Repeat("x", MaxBytes) + "\n" + pub
	if _, err := Parse([]byte(big), Private); err == nil {
		t.Fatal("over 256 KiB accepted")
	}
}

func TestParseLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString("version: 1\ngroups:\n")
	for i := 0; i < MaxGroups; i++ {
		fmt.Fprintf(&b, "  g%d: [a]\n", i)
	}
	if _, err := Parse([]byte(b.String()), Public); err != nil {
		t.Fatalf("%d groups: %v", MaxGroups, err)
	}
	b.WriteString("  extra: [a]\n")
	if _, err := Parse([]byte(b.String()), Public); err == nil || !strings.Contains(err.Error(), "101 groups; the limit is 100") {
		t.Fatalf("too many groups: %v", err)
	}

	items := func(n int) string {
		var b strings.Builder
		b.WriteString("version: 1\ngroups:\n")
		for i := 0; i < n; i++ {
			if i%100 == 0 {
				fmt.Fprintf(&b, "  g%d:\n", i/100)
			}
			fmt.Fprintf(&b, "    - p%d\n", i)
		}
		return b.String()
	}
	if _, err := Parse([]byte(items(MaxItems)), Private); err != nil {
		t.Fatalf("%d items: %v", MaxItems, err)
	}
	if _, err := Parse([]byte(items(MaxItems+1)), Private); err == nil || !strings.Contains(err.Error(), "more than 1000 items") {
		t.Fatalf("too many items: %v", err)
	}
}

func TestStarterExample(t *testing.T) {
	for _, p := range []Policy{Private, Public} {
		f, err := Parse([]byte(StarterExample), p)
		if err != nil {
			t.Fatalf("%v: %v", p, err)
		}
		if len(f.Groups) == 0 || f.Origin != nil {
			t.Fatalf("starter: %+v", f)
		}
	}
	if _, err := Adopt([]byte(StarterExample)); !errors.Is(err, ErrNothingToAdopt) {
		t.Fatalf("starter adopt: %v", err)
	}
	// It has comments, so it is not publishable as it is.
	if err := CheckPublishable([]byte(StarterExample)); err == nil {
		t.Fatal("starter with comments is publishable")
	}
}

func TestParseThenSelect(t *testing.T) {
	src := "version: 1\ngroups:\n  a: [git]\n  b:\n    - git: {os: [linux]}\n"
	f, err := Parse([]byte(src), Public)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Select(nil, nil); err == nil || !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "line 5") {
		t.Fatalf("conflict: %v", err)
	}
	if _, err := f.Select([]string{"dve"}, nil); err == nil || !strings.Contains(err.Error(), `the groups are "a", "b"`) {
		t.Fatalf("--group dve: %v", err)
	}
}

func TestParseDoesNotModifyInput(t *testing.T) {
	data := []byte(sample)
	before := string(data)
	if _, err := Parse(data, Private); err != nil {
		t.Fatal(err)
	}
	if string(data) != before {
		t.Fatal("Parse modified its input")
	}
}
