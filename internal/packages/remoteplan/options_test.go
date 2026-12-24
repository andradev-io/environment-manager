package remoteplan

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// builtinNames are the built-in catalog's package names, sorted.
func builtinNames(t *testing.T) (id string, revision int64, names []string) {
	t.Helper()
	cat, _, _, err := packages.Catalog("")
	if err != nil {
		t.Fatal("control: the built-in catalog could not be read")
	}
	for n := range cat.Packages {
		names = append(names, n)
	}
	slices.Sort(names)
	return cat.ID, cat.Revision, names
}

// Options lists the package file's groups, in file order with their item
// counts, and the built-in catalog, without asking any manager.
func TestOptions(t *testing.T) {
	id, revision, catalogNames := builtinNames(t)
	if len(catalogNames) == 0 || id == "" {
		t.Fatal("control: the built-in catalog is empty")
	}
	cases := []struct {
		name string
		file string
		want pkgrequest.OptionsFile
	}{
		{name: "no package file", want: pkgrequest.OptionsFile{}},
		{name: "groups in file order", file: "version: 1\ngroups:\n  work: [git, jq, gh]\n  base: [jq]\n",
			want: pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "work", Items: 3}, {Name: "base", Items: 1}}}},
		{name: "file does not parse", file: "version: 1\ngroups: [\n", want: pkgrequest.OptionsFile{Found: true, Invalid: true}},
		// A file whose groups define one package differently cannot be
		// planned as a whole (as `envmgr packages plan` without a group),
		// but each group plans on its own: both are offered, and only a
		// request that names both is refused (file_invalid).
		{name: "a package defined twice differently", file: "version: 1\ngroups:\n  base:\n    - jq\n  work:\n    - jq: {via: brew}\n",
			want: pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 1}, {Name: "work", Items: 1}}}},
		{name: "someone else's file", file: "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base: [jq, git]\n",
			want: pkgrequest.OptionsFile{Found: true, NeedsReview: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 2}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := debianWorld(t)
			if c.file != "" {
				w.writeFile(c.file)
			}
			opts, err := w.planner.Options(context.Background())
			if err != nil {
				t.Fatalf("Options: %s", describe(err))
			}
			if !reflect.DeepEqual(opts.File, c.want) {
				t.Errorf("file %+v, want %+v", opts.File, c.want)
			}
			wantCatalog := pkgrequest.OptionsCatalog{ID: id, Revision: revision, Names: catalogNames}
			if !reflect.DeepEqual(opts.Catalog, wantCatalog) {
				t.Errorf("catalog %s %d with %d names, want the built-in catalog %s %d with %d names",
					opts.Catalog.ID, opts.Catalog.Revision, len(opts.Catalog.Names), id, revision, len(catalogNames))
			}
			if n := w.m.queryCount() + w.m.attachCount(); n != 0 {
				t.Fatalf("Options used the fake managers %d times", n)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		w := debianWorld(t)
		w.writeFile("version: 1\ngroups:\n  base: [jq]\n")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if opts, err := w.planner.Options(ctx); !errors.Is(err, context.Canceled) || !reflect.DeepEqual(opts, pkgrequest.Options{}) {
			t.Fatalf("%s, want the context's error and no options", describe(err))
		}
	})
}

// Every valid package file fits an options answer: the group limit is the
// package file's own (a file over it does not parse).
func TestOptionsFitEveryValidFile(t *testing.T) {
	if pkgrequest.MaxOptionGroups != pkgfile.MaxGroups {
		t.Fatalf("pkgrequest.MaxOptionGroups is %d, pkgfile.MaxGroups %d", pkgrequest.MaxOptionGroups, pkgfile.MaxGroups)
	}
	file := func(n int) string {
		var b strings.Builder
		b.WriteString("version: 1\ngroups:\n")
		for i := range n {
			fmt.Fprintf(&b, "  g%03d: [jq]\n", i)
		}
		return b.String()
	}
	w := debianWorld(t)
	w.writeFile(file(pkgfile.MaxGroups))
	opts, err := w.planner.Options(context.Background())
	if err != nil || opts.File.Invalid || len(opts.File.Groups) != pkgfile.MaxGroups {
		t.Fatalf("%d groups listed as %d (invalid %v, %s)", pkgfile.MaxGroups, len(opts.File.Groups), opts.File.Invalid, describe(err))
	}
	w.writeFile(file(pkgfile.MaxGroups + 1))
	if opts, err := w.planner.Options(context.Background()); err != nil || !opts.File.Invalid || len(opts.File.Groups) != 0 {
		t.Fatalf("a file over the group limit: invalid %v with %d groups (%s)", opts.File.Invalid, len(opts.File.Groups), describe(err))
	}
	_, _, catalogNames := builtinNames(t)
	if len(catalogNames) > pkgrequest.MaxCatalogNames {
		t.Fatalf("the built-in catalog has %d names, over the answer's %d", len(catalogNames), pkgrequest.MaxCatalogNames)
	}
}

// The managers a summary may name are the managers internal/platform
// detects, in pkgid's order: pkgrequest keeps its own copy of the list.
func TestManagersMatchDetection(t *testing.T) {
	var all []string
	for _, m := range pkgid.All() {
		all = append(all, string(m))
	}
	if !slices.Equal(pkgrequest.Managers, all) {
		t.Fatalf("pkgrequest.Managers %q, pkgid.All %q", pkgrequest.Managers, all)
	}
	// On a system envmgr does not manage, detection lists every manager it
	// knows, in order.
	var unsupported []string
	for _, i := range platform.DetectManagers(platform.Machine{OS: "freebsd"}, nil, fakeFiles{}) {
		unsupported = append(unsupported, string(i.Manager))
	}
	if !slices.Equal(unsupported, pkgrequest.Managers) {
		t.Fatalf("detection knows %q, pkgrequest.Managers %q", unsupported, pkgrequest.Managers)
	}
	// On the systems envmgr manages it reports only those, and all of them.
	seen := map[string]bool{}
	for _, m := range []platform.Machine{
		debian,
		{OS: "linux", Distro: platform.Distro{ID: "fedora"}},
		{OS: "linux", Distro: platform.Distro{ID: "arch"}},
		{OS: "darwin", Arch: "arm64"},
		winMachine,
	} {
		for _, i := range platform.DetectManagers(m, nil, fakeFiles{}) {
			if !slices.Contains(pkgrequest.Managers, string(i.Manager)) {
				t.Errorf("detection on %s reports %s, which pkgrequest.Managers lacks", m.OS, i.Manager)
			}
			seen[string(i.Manager)] = true
		}
	}
	if len(seen) != len(pkgrequest.Managers) {
		t.Errorf("detection on Linux, macOS and Windows reports %d managers, pkgrequest.Managers has %d", len(seen), len(pkgrequest.Managers))
	}
}
