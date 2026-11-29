package packages

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// CheckRequest is what `envmgr packages check` validates.
type CheckRequest struct {
	// File is an explicit package file; empty: located as for a plan.
	File string
	// Public applies the publication rules (pkgfile.CheckPublishable) and
	// requires every name to be a catalog name.
	Public bool
	// CatalogPath is the index names are checked against; empty: the
	// built-in catalog.
	CatalogPath string
}

// CheckReport is the outcome of Check. Every text is safe for a terminal.
type CheckReport struct {
	Path    string
	Origin  pkgfile.Origin
	Ignored []string
	// Effective is the policy the file was read under (Public when it has
	// an origin key); valid only when Parsed.
	Effective pkgfile.Policy
	Parsed    bool
	// OriginRef and OwnerID are the file's origin key, when it has one.
	OriginRef     string
	OwnerID       int64
	Groups, Items int
	// Unknown lists names that are neither in the catalog nor mapped by the
	// file, each with close catalog names when there are some.
	Unknown []string
	// Problems lists every reason the file is not valid (or, with Public,
	// cannot be published), names that are not catalog names included.
	Problems []string
	// Catalog is the catalog the names were checked against.
	CatalogID       string
	CatalogRevision int64
	LocalCatalog    bool
	Warnings        []string
}

// OK reports whether the file passed.
func (r CheckReport) OK() bool { return len(r.Problems) == 0 && len(r.Unknown) == 0 }

// Check validates a package file. It reads only (the file, the catalog,
// the dotfiles state to find the file). Without Public an explicit or
// located local file is parsed as Private (its origin key still lowers it).
// The error is for what kept the check from running: no file (matches
// pkgfile.ErrNoFile), a file that cannot be read, a bad catalog. Problems
// of the file itself are in the report.
func (s *Service) Check(ctx context.Context, r CheckRequest) (CheckReport, error) {
	if err := ctx.Err(); err != nil {
		return CheckReport{}, err
	}
	env := shell.CleanEnviron(s.Environ)
	cat, local, warns, err := loadCatalog(r.CatalogPath)
	if err != nil {
		return CheckReport{}, err
	}
	rep := CheckReport{CatalogID: cat.ID, CatalogRevision: cat.Revision, LocalCatalog: local, Warnings: warns}

	home, err := s.home(env)
	if err != nil && r.File == "" {
		return CheckReport{}, err
	}
	loc, data, err := s.find(r.File, home, s.state(runtime.GOOS, home))
	if err != nil {
		return CheckReport{}, err
	}
	rep.Path, rep.Origin, rep.Ignored = loc.Path, loc.Origin, loc.Ignored

	var f *pkgfile.File // parsed under the rules that apply
	if r.Public {
		f, _ = pkgfile.Parse(data, pkgfile.Public)
	} else if f, err = pkgfile.Parse(data, pkgfile.Private); err != nil {
		rep.Problems = append(rep.Problems, err.Error())
	}
	// The names are checked even when the file fails for another reason:
	// every reason that can be found is listed.
	names, shift := f, 0
	if names == nil {
		names, shift = bestEffort(data)
	}
	if r.Public {
		if err := pkgfile.CheckPublishable(data); err != nil {
			var pe *pkgfile.PublishError
			reasons := []error{err}
			if errors.As(err, &pe) {
				reasons = pe.Reasons
			}
			for _, reason := range reasons {
				if names != nil && isItemRefusal(reason) {
					continue // reported below, per item, in words for a publisher
				}
				rep.Problems = append(rep.Problems, reason.Error())
			}
		}
	}
	if f != nil {
		rep.Parsed = true
		rep.Effective = f.Effective
		if f.Origin != nil {
			rep.OriginRef, rep.OwnerID = f.Origin.Ref, f.Origin.OwnerID // checked display text
		}
	}
	if names == nil {
		return rep, nil
	}
	rep.Groups = len(names.Groups)
	seen := map[string]bool{}
	for _, g := range names.Groups {
		rep.Items += len(g.Items)
		for _, it := range g.Items {
			line := it.Line
			if shift > 0 && line >= shift {
				line++ // names was read without the origin line
			}
			if r.Public {
				for _, m := range sortedMappings(it) {
					rep.Problems = append(rep.Problems, fmt.Sprintf("line %d: package %s gives its own %s id; a published setup may use catalog names only, without ids of its own", line, strconv.Quote(it.Name), m))
				}
				if it.Binaries != nil {
					rep.Problems = append(rep.Problems, fmt.Sprintf("line %d: package %s names its own binaries; a published setup may not", line, strconv.Quote(it.Name)))
				}
			}
			if seen[it.Name] {
				continue
			}
			seen[it.Name] = true
			if _, ok := cat.Packages[it.Name]; ok {
				continue
			}
			switch {
			case r.Public:
				rep.Problems = append(rep.Problems, fmt.Sprintf("line %d: package %s is not in the catalog %s; a published setup may name catalog packages only%s",
					line, strconv.Quote(it.Name), Safe(cat.ID), didYouMean(it.Name, cat)))
			case len(it.Map) == 0:
				rep.Unknown = append(rep.Unknown, fmt.Sprintf("line %d: %s is not in the catalog %s and the file maps it to no manager%s",
					line, strconv.Quote(it.Name), Safe(cat.ID), didYouMean(it.Name, cat)))
			}
		}
	}
	return rep, nil
}

// bestEffort reads the groups and items of a file that fails its rules, for
// the names check only: as a Private file, else (a copy with origin to
// which mappings were added) without its origin line. shift is the removed
// line (0 when none): items at or after it are one line further down in
// the file.
func bestEffort(data []byte) (*pkgfile.File, int) {
	if f, err := pkgfile.Parse(data, pkgfile.Private); err == nil {
		return f, 0
	}
	adopted, err := pkgfile.Adopt(data)
	if err != nil {
		return nil, 0
	}
	f, err := pkgfile.Parse(adopted, pkgfile.Private)
	if err != nil {
		return nil, 0
	}
	i := 0
	for i < len(adopted) && data[i] == adopted[i] {
		i++
	}
	return f, strings.Count(string(data[:i]), "\n") + 1
}

// isItemRefusal reports pkgfile's refusal of a mapping or binaries under
// the Public rules (its advice is for someone who copied a setup, not for a
// publisher); Check reports those per item instead.
func isItemRefusal(err error) bool {
	var se *strictyaml.Error
	if !errors.As(err, &se) || !strings.Contains(se.Msg, "is not allowed") {
		return false
	}
	return se.Key == "binaries" || pkgid.Known(pkgid.Manager(se.Key))
}

func sortedMappings(it pkgfile.Item) []string {
	out := make([]string, 0, len(it.Map))
	for m := range it.Map {
		out = append(out, string(m))
	}
	sort.Strings(out)
	return out
}

// didYouMean returns "; did you mean ...?" with up to three catalog names
// close to name, or "".
func didYouMean(name string, c *catalog.Catalog) string {
	s := Suggest(name, c)
	if len(s) == 0 {
		return ""
	}
	q := make([]string, len(s))
	for i, n := range s {
		q[i] = strconv.Quote(n)
	}
	return "; did you mean " + strings.Join(q, " or ") + "?"
}

// Suggest returns up to three catalog names close to name (edit distance at
// most 2, 1 for names of up to 4 characters, or names starting with it),
// closest first.
func Suggest(name string, c *catalog.Catalog) []string {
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
		out = append(out, hits[i].name)
	}
	return out
}

func distance(a, b string) int {
	if len(a) > 128 || len(b) > 128 {
		return 1 << 20
	}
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
