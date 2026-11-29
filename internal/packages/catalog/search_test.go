package catalog

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func searchCatalog() *Catalog {
	return &Catalog{Schema: 1, ID: "test", Revision: 1, Packages: map[string]Package{
		"ripgrep": {Name: "ripgrep", Description: "recursively search with a regex", Binaries: []string{"rg"},
			Sources: map[pkgid.Manager][]Source{pkgid.Apt: {{ID: "ripgrep"}}}},
		"rg-tools": {Name: "rg-tools", Description: "helpers"},
		"grep":     {Name: "grep", Description: "the classic"},
		"fd": {Name: "fd", Description: "find files fast", Binaries: []string{"fd"},
			Sources: map[pkgid.Manager][]Source{pkgid.Apt: {{ID: "fd-find", Binaries: []string{"fdfind"}}}}},
		"bat": {Name: "bat", Description: "cat with syntax highlighting", Manual: []Manual{{Note: "x", When: When{OS: []string{"linux"}}}}},
	}}
}

func names(ps []Package) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

func TestSearch(t *testing.T) {
	c := searchCatalog()
	cases := map[string][]string{
		"grep":     {"grep", "ripgrep"},     // exact, then substring
		"GREP ":    {"grep", "ripgrep"},     // case and space ignored
		"rg":       {"rg-tools", "ripgrep"}, // prefix, then binary
		"fdfind":   {"fd"},                  // source binary
		"find":     {"fd"},                  // binary (fdfind) ranks before description
		"syntax":   {"bat"},                 // description
		"nothing":  {},                      // no match
		"":         {"bat", "fd", "grep", "rg-tools", "ripgrep"},
		"   ":      {"bat", "fd", "grep", "rg-tools", "ripgrep"},
		"classic":  {"grep"},
		"r":        {"rg-tools", "ripgrep", "grep"}, // prefix (by name), then substring
		"\x1b[31m": {},
	}
	for q, want := range cases {
		got := names(c.Search(q))
		if len(got) != len(want) {
			t.Errorf("Search(%q) = %q, want %q", q, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("Search(%q) = %q, want %q", q, got, want)
				break
			}
		}
	}
}

func TestSearchReturnsCopies(t *testing.T) {
	c := searchCatalog()
	res := c.Search("ripgrep")
	res[0].Binaries[0] = "changed"
	res[0].Sources[pkgid.Apt][0].ID = "changed"
	res[0].Sources[pkgid.Dnf] = nil
	bat := c.Search("bat")[0]
	bat.Manual[0].When.OS[0] = "changed"
	p := c.Packages["ripgrep"]
	if p.Binaries[0] != "rg" || p.Sources[pkgid.Apt][0].ID != "ripgrep" || len(p.Sources) != 1 {
		t.Fatal("Search result shares memory with the catalog")
	}
	if c.Packages["bat"].Manual[0].When.OS[0] != "linux" {
		t.Fatal("Search result shares manual memory with the catalog")
	}
}

func TestSearchNilCatalog(t *testing.T) {
	var c *Catalog
	if c.Search("x") != nil {
		t.Fatal("nil catalog")
	}
}

func TestCloneKeepsNilAndEmpty(t *testing.T) {
	s := Source{ID: "x", Binaries: []string{}}
	if c := s.clone(); c.Binaries == nil || c.Requires != nil {
		t.Fatalf("clone changed nil/empty: %#v", c)
	}
}
