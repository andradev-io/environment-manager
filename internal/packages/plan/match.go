package plan

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// itemMatches applies a package file item's os, arch and distro filters.
func (b *builder) itemMatches(it pkgfile.Item) bool {
	m := b.in.Machine
	return listMatches(it.OS, m.OS) && listMatches(it.Arch, m.Arch) && distroMatches(it.Distro, m)
}

// whenMatches applies a catalog when (section 4.1): every present key must
// match (AND); the values of a list are alternatives (OR). An empty, non-nil
// list matches nothing.
func (b *builder) whenMatches(w catalog.When) bool {
	m := b.in.Machine
	if !listMatches(w.OS, m.OS) || !listMatches(w.Arch, m.Arch) || !distroMatches(w.Distro, m) {
		return false
	}
	if w.MinVersion != nil {
		return minVersionMatches(w.MinVersion, m)
	}
	return true
}

// listMatches: a nil list (key absent) matches; otherwise v must be listed.
func listMatches(list []string, v string) bool {
	return list == nil || contains(list, v)
}

// distroMatches: a value matches the os-release ID or any ID_LIKE entry.
// Only Linux has a distribution.
func distroMatches(list []string, m platform.Machine) bool {
	if list == nil {
		return true
	}
	if m.OS != "linux" {
		return false
	}
	for _, v := range list {
		if v == m.Distro.ID || contains(m.Distro.IDLike, v) {
			return true
		}
	}
	return false
}

// minVersionMatches (section 4.1): Linux only, and only the key equal to the
// os-release ID counts (ID_LIKE does not). A missing key, a missing or
// non-numeric VERSION_ID, or an empty map do not match.
func minVersionMatches(min map[string]string, m platform.Machine) bool {
	if m.OS != "linux" || len(min) == 0 {
		return false
	}
	want, ok := min[m.Distro.ID]
	if !ok {
		return false
	}
	have, ok := versionSegments(m.Distro.VersionID)
	if !ok {
		return false
	}
	need, ok := versionSegments(want)
	if !ok {
		return false
	}
	return compareVersions(have, need) >= 0
}

// versionSegments splits "24.04" into numeric segments without leading zeros
// (kept as strings, so no length overflows).
func versionSegments(v string) ([]string, bool) {
	if v == "" || len(v) > 64 {
		return nil, false
	}
	parts := strings.Split(v, ".")
	for i, p := range parts {
		if p == "" {
			return nil, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return nil, false
			}
		}
		p = strings.TrimLeft(p, "0")
		if p == "" {
			p = "0"
		}
		parts[i] = p
	}
	return parts, true
}

// compareVersions compares numeric segments; a missing segment is 0.
func compareVersions(a, b []string) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := "0", "0"
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if len(x) != len(y) {
			if len(x) < len(y) {
				return -1
			}
			return 1
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// suggest returns up to three catalog names close to name (edit distance at
// most 2, 1 for names of up to 4 characters, or a name that starts with it),
// closest first, quoted.
func suggest(name string, c *catalog.Catalog) []string {
	type hit struct {
		d    int
		name string
	}
	limit := 2
	if len(name) <= 4 {
		limit = 1
	}
	var hits []hit
	for n := range c.Packages {
		d := distance(name, n)
		if d <= limit || (len(name) >= 3 && strings.HasPrefix(n, name)) {
			hits = append(hits, hit{d, n})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].d != hits[j].d {
			return hits[i].d < hits[j].d
		}
		return hits[i].name < hits[j].name
	})
	var out []string
	for i := 0; i < len(hits) && i < 3; i++ {
		out = append(out, strconv.Quote(hits[i].name))
	}
	return out
}

// distance is the Levenshtein distance of two short ASCII names (package
// names are at most 64 bytes).
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

const maxQuoted = 64

// quote returns s quoted with Go escapes, shortened when long.
func quote(s string) string {
	if len(s) <= maxQuoted {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:maxQuoted]) + fmt.Sprintf("... (%d bytes)", len(s))
}
