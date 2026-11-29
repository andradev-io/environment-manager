// Package catalog holds envmgr's package catalog: the types of a catalog
// (phase 4 plan, section 3.2), the reader of a built JSON index
// (ParseIndex, tolerant as section 4.5 says), search, the validation rules
// of sections 4.1-4.3, the strict reader of hand-written catalog source
// files (ParseSourceFile, ParseRetired, Validate), the index builder (Build)
// and the embedded built-in catalog (Builtin).
//
// A catalog index is untrusted input: whatever ParseIndex returns has passed
// pkgid.CheckID, the deny list, pkgid.CheckText and the URL rules, so it is
// safe to print and safe to put on a command line. Source files are read
// with strictyaml, the only YAML entry point; check.go and rules.go hold the
// rules both readers share.
//
// The package reads no clock, starts no process and opens no network
// connection: Validate and Build read only the fs.FS they are given.
package catalog

import (
	"sort"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// When limits where a source or manual entry applies. All present keys must
// match (AND); values inside a list are alternatives (OR). A nil list means
// the key is absent; an empty, non-nil list is invalid.
type When struct {
	OS, Arch, Distro []string
	// MinVersion maps a distro ID to the lowest VERSION_ID (numeric dot
	// segments) the entry needs. Linux only; it matches only the key equal
	// to the machine's ID (section 4.1).
	MinVersion map[string]string
}

// Source is one way to install a package with one manager.
type Source struct {
	ID, Bucket string
	// Binaries overrides the package's binaries for this source when
	// non-nil; an empty, non-nil list means no binary check is possible.
	Binaries []string
	When     When
	Requires []string
	// SharedWith is for source files only, checked by validate and build
	// (section 4.3); not in the index.
	SharedWith []string
}

// Manual is a note shown, never executed, where no source applies.
type Manual struct {
	When      When
	Note, URL string
}

// Package is one catalog entry.
type Package struct {
	Name, Description, Homepage, Repository string
	Binaries                                []string
	Sources                                 map[pkgid.Manager][]Source // first matching variant wins
	Manual                                  []Manual
	NeedsNewer                              []string // why parts were skipped
}

// Catalog is a parsed catalog index.
type Catalog struct {
	Schema   int
	ID       string
	Revision int64
	Packages map[string]Package
}

// Warning reports a part of an index that was skipped. Every field is safe
// to print: an invalid package name is shown quoted.
type Warning struct{ Package, Source, Reason string }

// Meta is what catalog build stamps into an index.
type Meta struct {
	ID        string
	Revision  int64
	Generated time.Time
	Commit    string
}

// Retired is a name that may never be used again (section 4.3).
type Retired struct{ Name, Reason string }

// Search returns the packages whose name, binaries or description contain
// text, ignoring case and surrounding space. Name matches come first (exact,
// then prefix, then substring), then binary matches, then description
// matches; ties are ordered by name. Empty text matches every package. The
// returned packages are copies: changing them does not change the catalog.
func (c *Catalog) Search(text string) []Package {
	if c == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(text))
	type hit struct {
		rank int
		name string
	}
	var hits []hit
	for name, p := range c.Packages {
		if r, ok := searchRank(name, p, q); ok {
			hits = append(hits, hit{r, name})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		return hits[i].name < hits[j].name
	})
	out := make([]Package, 0, len(hits))
	for _, h := range hits {
		p := c.Packages[h.name].clone()
		if p.Name == "" {
			p.Name = h.name
		}
		out = append(out, p)
	}
	return out
}

// searchRank returns how well p matches q (lower is better).
func searchRank(name string, p Package, q string) (int, bool) {
	switch {
	case name == q:
		return 0, true
	case strings.HasPrefix(name, q):
		return 1, true
	case strings.Contains(name, q):
		return 2, true
	}
	for _, b := range p.Binaries {
		if strings.Contains(strings.ToLower(b), q) {
			return 3, true
		}
	}
	for _, list := range p.Sources {
		for _, s := range list {
			for _, b := range s.Binaries {
				if strings.Contains(strings.ToLower(b), q) {
					return 3, true
				}
			}
		}
	}
	if strings.Contains(strings.ToLower(p.Description), q) {
		return 4, true
	}
	return 0, false
}

// clone returns a deep copy of p.
func (p Package) clone() Package {
	out := p
	out.Binaries = cloneStrings(p.Binaries)
	out.NeedsNewer = cloneStrings(p.NeedsNewer)
	if p.Sources != nil {
		out.Sources = make(map[pkgid.Manager][]Source, len(p.Sources))
		for m, list := range p.Sources {
			cp := make([]Source, len(list))
			for i, s := range list {
				cp[i] = s.clone()
			}
			out.Sources[m] = cp
		}
	}
	if p.Manual != nil {
		out.Manual = make([]Manual, len(p.Manual))
		for i, m := range p.Manual {
			out.Manual[i] = Manual{When: m.When.clone(), Note: m.Note, URL: m.URL}
		}
	}
	return out
}

func (s Source) clone() Source {
	out := s
	out.Binaries = cloneStrings(s.Binaries)
	out.When = s.When.clone()
	out.Requires = cloneStrings(s.Requires)
	out.SharedWith = cloneStrings(s.SharedWith)
	return out
}

func (w When) clone() When {
	out := When{OS: cloneStrings(w.OS), Arch: cloneStrings(w.Arch), Distro: cloneStrings(w.Distro)}
	if w.MinVersion != nil {
		out.MinVersion = make(map[string]string, len(w.MinVersion))
		for k, v := range w.MinVersion {
			out.MinVersion[k] = v
		}
	}
	return out
}

// cloneStrings copies s, keeping nil as nil and empty as empty.
func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append(make([]string, 0, len(s)), s...)
}
