package pkgfile

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// Select returns the items to plan, in a fixed order, deduplicated by name.
//
//   - No groups and no names: every item of every group.
//   - groups: the items of those groups. Each must exist (exact name);
//     otherwise the error lists the file's groups. Groups are taken in file
//     order, whatever the order of the arguments, so the result does not
//     depend on flag order.
//   - names: each name must be a valid package name. A name defined in the
//     file (in any group) gives that item; a name not in the file gives a
//     bare Item{Name: name} (Line 0), to be looked up in the catalog.
//     Named items follow the group items, in argument order.
//   - groups and names together: the union of both.
//
// The same name defined twice with different options (os, arch, distro,
// via, mappings, binaries; lists compared as sets) is an error: in two
// selected groups, or anywhere in the file for a name given in names. A nil
// File has no groups: names give bare items, groups are an error. The
// returned items are copies.
func (f *File) Select(groups, names []string) ([]Item, error) {
	for _, n := range names {
		if !pkgid.ValidName(n) {
			return nil, fmt.Errorf("invalid package name %s: use 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit", quote(n))
		}
	}
	var fileGroups []Group
	if f != nil {
		fileGroups = f.Groups
	}

	selected := map[string]bool{}
	for _, g := range groups {
		if !hasGroup(fileGroups, g) {
			return nil, unknownGroup(fileGroups, g)
		}
		selected[g] = true
	}
	all := len(groups) == 0 && len(names) == 0

	var out []Item
	seen := map[string]int{}   // name -> index in out
	from := map[string]where{} // name -> first definition, for messages
	add := func(it Item, w where) error {
		if i, ok := seen[it.Name]; ok {
			if !sameOptions(out[i], it) {
				return conflict(it.Name, from[it.Name], w)
			}
			return nil
		}
		seen[it.Name] = len(out)
		from[it.Name] = w
		out = append(out, cloneItem(it))
		return nil
	}

	for _, g := range fileGroups {
		if !all && !selected[g.Name] {
			continue
		}
		for _, it := range g.Items {
			if err := add(it, where{group: g.Name, line: it.Line}); err != nil {
				return nil, err
			}
		}
	}

	for _, n := range names {
		var def *Item
		var defAt where
		for _, g := range fileGroups {
			for i := range g.Items {
				it := g.Items[i]
				if it.Name != n {
					continue
				}
				w := where{group: g.Name, line: it.Line}
				if def == nil {
					def, defAt = &it, w
				} else if !sameOptions(*def, it) {
					return nil, conflict(n, defAt, w)
				}
			}
		}
		if def == nil {
			if err := add(Item{Name: n}, where{}); err != nil {
				return nil, err
			}
			continue
		}
		if err := add(*def, defAt); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// where is a definition's group and line, for messages.
type where struct {
	group string
	line  int
}

func (w where) String() string {
	if w.group == "" {
		return "the command line"
	}
	if w.line > 0 {
		return fmt.Sprintf("group %s (line %d)", quote(w.group), w.line)
	}
	return "group " + quote(w.group)
}

func conflict(name string, a, b where) error {
	return fmt.Errorf("package %s is defined in %s and %s with different options; give it the same options in both, or keep it in one group", quote(name), a, b)
}

func hasGroup(groups []Group, name string) bool {
	for _, g := range groups {
		if g.Name == name {
			return true
		}
	}
	return false
}

// ErrUnknownGroup is matched (errors.Is) by Select's error for a group the
// file does not have. The error's text starts with this sentinel's text, so
// wrapping it changes nothing that is shown.
var ErrUnknownGroup = errors.New("unknown group")

func unknownGroup(groups []Group, name string) error {
	if len(groups) == 0 {
		return fmt.Errorf("%w %s: there is no package file with groups", ErrUnknownGroup, quote(name))
	}
	list := make([]string, len(groups))
	for i, g := range groups {
		list[i] = quote(g.Name)
	}
	return fmt.Errorf("%w %s; the groups are %s", ErrUnknownGroup, quote(name), strings.Join(list, ", "))
}

// sameOptions reports whether a and b ask for the same thing. Line is not
// an option.
func sameOptions(a, b Item) bool {
	if a.Name != b.Name || a.Via != b.Via {
		return false
	}
	if !sameSet(a.OS, b.OS) || !sameSet(a.Arch, b.Arch) || !sameSet(a.Distro, b.Distro) || !sameSet(a.Binaries, b.Binaries) {
		return false
	}
	if len(a.Map) != len(b.Map) {
		return false
	}
	for m, x := range a.Map {
		if y, ok := b.Map[m]; !ok || x != y {
			return false
		}
	}
	return true
}

// sameSet compares two lists as sets; a nil list (key absent) differs from
// an empty one.
func sameSet(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	x, y := normalize(a), normalize(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func normalize(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	n := 0
	for i, v := range out {
		if i == 0 || v != out[n-1] {
			out[n] = v
			n++
		}
	}
	return out[:n]
}

func cloneItem(it Item) Item {
	out := it
	out.OS = cloneStrings(it.OS)
	out.Arch = cloneStrings(it.Arch)
	out.Distro = cloneStrings(it.Distro)
	out.Binaries = cloneStrings(it.Binaries)
	if it.Map != nil {
		out.Map = make(map[pkgid.Manager]Mapping, len(it.Map))
		for k, v := range it.Map {
			out.Map[k] = v
		}
	}
	return out
}

func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append(make([]string, 0, len(s)), s...)
}

const maxQuoted = 64

// quote returns s quoted with Go escapes, shortened when long.
func quote(s string) string {
	if len(s) <= maxQuoted {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:maxQuoted]) + fmt.Sprintf("... (%d bytes)", len(s))
}
