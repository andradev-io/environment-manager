package catalog

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func pkg(name string, sources map[pkgid.Manager][]Source) Package {
	return Package{Name: name, Description: "a tool", Homepage: "https://example.org/" + name, Sources: sources}
}

func one(m pkgid.Manager, s Source) map[pkgid.Manager][]Source {
	return map[pkgid.Manager][]Source{m: {s}}
}

func TestCheckCatalogRules(t *testing.T) {
	cases := []struct {
		name    string
		pkgs    []Package
		retired []Retired
		want    []string // substrings of the error; nil means no error
	}{
		{name: "fine", pkgs: []Package{
			pkg("bat", one(pkgid.Apt, Source{ID: "bat"})),
			pkg("ripgrep", one(pkgid.Apt, Source{ID: "ripgrep"})),
		}},
		{name: "device name", pkgs: []Package{pkg("nul", one(pkgid.Apt, Source{ID: "nul-tool"}))}, want: []string{"device name"}},
		{name: "device name with dot", pkgs: []Package{pkg("com1.tool", one(pkgid.Apt, Source{ID: "x1"}))}, want: []string{"device name"}},
		{name: "no source or manual", pkgs: []Package{pkg("bat", nil)}, want: []string{"at least one source"}},
		{name: "manual only", pkgs: []Package{{Name: "bat", Description: "x", Homepage: "https://example.org/", Manual: []Manual{{Note: "see"}}}}},
		{name: "empty variant list", pkgs: []Package{pkg("bat", map[pkgid.Manager][]Source{pkgid.Apt: {}})}, want: []string{"no variants"}},
		{name: "unknown manager", pkgs: []Package{pkg("bat", one("zypper", Source{ID: "bat"}))}, want: []string{"not supported yet"}},
		{name: "unknown requires", pkgs: []Package{pkg("bat", one(pkgid.Apt, Source{ID: "bat", Requires: []string{"x"}}))}, want: []string{"unknown requires"}},
		{name: "defined twice", pkgs: []Package{
			pkg("bat", one(pkgid.Apt, Source{ID: "bat"})), pkg("bat", one(pkgid.Dnf, Source{ID: "bat"})),
		}, want: []string{"defined twice"}},
		{name: "lookalikes", pkgs: []Package{
			pkg("ripgrep", one(pkgid.Apt, Source{ID: "ripgrep"})),
			pkg("rip-grep", one(pkgid.Apt, Source{ID: "rip-grep"})),
			pkg("rip_grep", one(pkgid.Apt, Source{ID: "rip-grep2"})),
		}, want: []string{`lookalike package names "rip-grep", "rip_grep", "ripgrep"`}},
		{name: "retired", pkgs: []Package{pkg("oldtool", one(pkgid.Apt, Source{ID: "oldtool"}))},
			retired: []Retired{{Name: "oldtool", Reason: "abandoned"}}, want: []string{"is retired (abandoned)"}},
		{name: "retired folded", pkgs: []Package{pkg("old-tool", one(pkgid.Apt, Source{ID: "oldtool"}))},
			retired: []Retired{{Name: "oldtool", Reason: "abandoned"}}, want: []string{"old-tool: the name oldtool is retired"}},
		{name: "retired invalid", pkgs: nil, retired: []Retired{{Name: "Bad", Reason: "x"}}, want: []string{"retired name"}},
		{name: "retired no reason", pkgs: nil, retired: []Retired{{Name: "old"}}, want: []string{"retired reason is required"}},
		{name: "shared id without sharedWith", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node"})),
			pkg("npm", one(pkgid.Brew, Source{ID: "node"})),
		}, want: []string{"package node: brew id node is also used by npm", "package npm: brew id node is also used by node"}},
		{name: "shared id both sides", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node", SharedWith: []string{"npm"}})),
			pkg("npm", map[pkgid.Manager][]Source{
				pkgid.Brew: {{ID: "node", SharedWith: []string{"node"}}},
				pkgid.Apt:  {{ID: "npm"}},
			}),
		}},
		{name: "shared one-sided", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node", SharedWith: []string{"npm"}})),
			pkg("npm", one(pkgid.Brew, Source{ID: "node"})),
		}, want: []string{"package npm: brew id node is also used by node"}},
		{name: "shared unknown", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node", SharedWith: []string{"ghost"}})),
		}, want: []string{`sharedWith names "ghost", which is not a package`}},
		{name: "shared unused", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node", SharedWith: []string{"npm"}})),
			pkg("npm", one(pkgid.Brew, Source{ID: "npm"})),
		}, want: []string{"sharedWith names npm, but npm has no source with brew id node"}},
		{name: "shared self", pkgs: []Package{
			pkg("node", one(pkgid.Brew, Source{ID: "node", SharedWith: []string{"node"}})),
		}, want: []string{"lists the package itself"}},
		{name: "winget case twins", pkgs: []Package{
			pkg("a", one(pkgid.Winget, Source{ID: "Foo.Bar"})),
			pkg("b", one(pkgid.Winget, Source{ID: "foo.bar"})),
		}, want: []string{"winget id foo.bar is also used"}},
		{name: "choco case twins", pkgs: []Package{
			pkg("a", one(pkgid.Choco, Source{ID: "Git"})),
			pkg("b", one(pkgid.Choco, Source{ID: "git"})),
		}, want: []string{"choco id git is also used"}},
		{name: "scoop case twins", pkgs: []Package{
			pkg("a", one(pkgid.Scoop, Source{ID: "Git", Bucket: "main"})),
			pkg("b", one(pkgid.Scoop, Source{ID: "git", Bucket: "main"})),
		}, want: []string{"scoop id main/git is also used"}},
		{name: "scoop two buckets", pkgs: []Package{
			pkg("a", one(pkgid.Scoop, Source{ID: "tool", Bucket: "main"})),
			pkg("b", one(pkgid.Scoop, Source{ID: "tool", Bucket: "extras"})),
		}},
		{name: "dnf case is not folded", pkgs: []Package{
			pkg("a", one(pkgid.Dnf, Source{ID: "Tool"})),
			pkg("b", one(pkgid.Dnf, Source{ID: "tool"})),
		}},
		{name: "brew and cask differ", pkgs: []Package{
			pkg("a", one(pkgid.Brew, Source{ID: "tool"})),
			pkg("b", one(pkgid.BrewCask, Source{ID: "tool"})),
		}},
		{name: "variants repeat an id", pkgs: []Package{
			pkg("fd", map[pkgid.Manager][]Source{pkgid.Apt: {
				{ID: "fd-find", When: When{Distro: []string{"debian"}}},
				{ID: "fd-find"},
			}}),
		}},
		{name: "denied", pkgs: []Package{pkg("gopass", one(pkgid.Apt, Source{ID: "gopass"}))}, want: []string{"deny list"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCatalogRules(tc.pkgs, tc.retired)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err.Error(), w)
				}
			}
		})
	}
}

func TestCheckCatalogRulesDeterministic(t *testing.T) {
	pkgs := []Package{
		pkg("a", one(pkgid.Brew, Source{ID: "x"})),
		pkg("b", one(pkgid.Brew, Source{ID: "x"})),
		pkg("c", one(pkgid.Brew, Source{ID: "x"})),
		pkg("d-d", one(pkgid.Apt, Source{ID: "dd"})),
		pkg("dd", one(pkgid.Apt, Source{ID: "dd2"})),
	}
	first := checkCatalogRules(pkgs, nil).Error()
	for i := 0; i < 20; i++ {
		if got := checkCatalogRules(pkgs, nil).Error(); got != first {
			t.Fatalf("order changed:\n%s\n%s", first, got)
		}
	}
}
