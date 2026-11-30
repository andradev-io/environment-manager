package catalog

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// checkCatalogRules applies the rules of section 4.3 that span a whole set
// of catalog source packages, for catalog validate and build (not for the
// index reader, whose index has no sharedWith):
//
//   - every package passes checkPackage, so names are valid and not Windows
//     device names;
//   - no two names are lookalikes (equal after removing '.', '_' and '-');
//   - no name equals a retired name, also after that folding;
//   - one id, one package: the same (manager, bucket, id), compared
//     case-folded for winget, scoop and choco, may not appear in two
//     packages unless each of the sources lists the other package in
//     sharedWith; sharedWith names that are unknown, the package itself, or
//     unused (the id is not actually shared with that package) are errors.
//
// It returns every problem found, joined, in a fixed order, or nil.
func checkCatalogRules(pkgs []Package, retired []Retired) error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	known := map[string]bool{}
	byFold := map[string][]string{}
	for _, p := range pkgs {
		if err := checkPackage(p); err != nil {
			add("package %s: %w", quote(p.Name), err)
			continue
		}
		if known[p.Name] {
			add("package %s: defined twice", p.Name)
			continue
		}
		known[p.Name] = true
		f := fold(p.Name)
		byFold[f] = append(byFold[f], p.Name)
	}
	for _, f := range sortedKeys(byFold) {
		if names := byFold[f]; len(names) > 1 {
			sort.Strings(names)
			add("lookalike package names %s: they differ only in '.', '_' or '-'", quoteList(names))
		}
	}

	retiredFold := map[string]Retired{}
	for _, r := range retired {
		if err := checkName(r.Name); err != nil {
			add("retired name: %w", err)
			continue
		}
		if err := checkText("retired reason", r.Reason, MaxNote, true); err != nil {
			add("retired name %s: %w", r.Name, err)
			continue
		}
		retiredFold[fold(r.Name)] = r
	}
	for _, f := range sortedKeys(byFold) {
		if r, ok := retiredFold[f]; ok {
			for _, name := range byFold[f] {
				add("package %s: the name %s is retired (%s) and may not come back", name, r.Name, r.Reason)
			}
		}
	}

	// key -> package name -> the sharedWith names of that package's sources
	// with this key.
	type idKey struct {
		m      pkgid.Manager
		bucket string
		id     string
	}
	users := map[idKey]map[string]map[string]bool{}
	type declared struct {
		pkg, with string
		key       idKey
	}
	var decls []declared
	for _, p := range pkgs {
		if !known[p.Name] {
			continue
		}
		for _, m := range sortedManagers(p.Sources) {
			for _, s := range p.Sources[m] {
				k := idKey{m: m, bucket: s.Bucket, id: s.ID}
				if m == pkgid.Winget || m == pkgid.Scoop || m == pkgid.Choco {
					k.bucket = strings.ToLower(k.bucket)
					k.id = strings.ToLower(k.id)
				}
				if users[k] == nil {
					users[k] = map[string]map[string]bool{}
				}
				if users[k][p.Name] == nil {
					users[k][p.Name] = map[string]bool{}
				}
				for _, w := range s.SharedWith {
					users[k][p.Name][w] = true
					decls = append(decls, declared{pkg: p.Name, with: w, key: k})
				}
			}
		}
	}
	describe := func(k idKey) string {
		if k.m == pkgid.Scoop {
			return fmt.Sprintf("%s id %s/%s", k.m, k.bucket, k.id)
		}
		return fmt.Sprintf("%s id %s", k.m, k.id)
	}
	keys := make([]idKey, 0, len(users))
	for k := range users {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.m != b.m {
			return a.m < b.m
		}
		if a.bucket != b.bucket {
			return a.bucket < b.bucket
		}
		return a.id < b.id
	})
	for _, k := range keys {
		owners := sortedKeys(users[k])
		if len(owners) < 2 {
			continue
		}
		for _, p := range owners {
			for _, q := range owners {
				if p != q && !users[k][p][q] {
					add("package %s: %s is also used by %s; if that is intended, both sources must list each other in sharedWith", p, describe(k), q)
				}
			}
		}
	}
	for _, d := range decls {
		switch {
		case d.with == d.pkg:
			add("package %s: sharedWith lists the package itself", d.pkg)
		case !known[d.with]:
			add("package %s: sharedWith names %s, which is not a package", d.pkg, quote(d.with))
		case users[d.key][d.with] == nil:
			add("package %s: sharedWith names %s, but %s has no source with %s", d.pkg, d.with, d.with, describe(d.key))
		}
	}
	return errors.Join(dedupeErrors(errs)...)
}

// checkPackage validates one source-file package on its own: the package
// fields, every source and manual entry, and at least one of either.
// Unknown requires tokens are errors here: a source file must not use a
// token this version does not know.
func checkPackage(p Package) error {
	if err := checkPackageFields(p); err != nil {
		return err
	}
	if len(p.Sources) == 0 && len(p.Manual) == 0 {
		return errors.New("a package needs at least one source or one manual entry")
	}
	for _, m := range sortedManagers(p.Sources) {
		if !pkgid.Known(m) {
			return pkgid.CheckID(m, "x") // names why: unknown or reserved
		}
		list := p.Sources[m]
		if len(list) == 0 {
			return fmt.Errorf("sources: %s has no variants", m)
		}
		for i, s := range list {
			if err := checkSource(m, s); err != nil {
				return fmt.Errorf("%s variant %d: %w", m, i+1, err)
			}
			if u := unknownRequires(s.Requires); len(u) > 0 {
				return fmt.Errorf("%s variant %d: unknown requires %s", m, i+1, quoteList(u))
			}
		}
	}
	for i, e := range p.Manual {
		if err := checkManual(e); err != nil {
			return fmt.Errorf("manual %d: %w", i+1, err)
		}
	}
	return nil
}

func sortedManagers(m map[pkgid.Manager][]Source) []pkgid.Manager {
	out := make([]pkgid.Manager, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func dedupeErrors(errs []error) []error {
	seen := map[string]bool{}
	out := errs[:0]
	for _, e := range errs {
		if !seen[e.Error()] {
			seen[e.Error()] = true
			out = append(out, e)
		}
	}
	return out
}
