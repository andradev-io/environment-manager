package remoteplan

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Follow-up fp of work package F-2: Options offers exactly the groups Check
// lets a request name.

// optionFiles are package files, each with the names of its groups in file
// order (as written; nil when the file does not parse).
var optionFiles = []struct {
	name   string
	file   string
	groups []string
}{
	{"plans as a whole", "version: 1\ngroups:\n  work: [git, jq, gh]\n  base: [jq]\n", []string{"work", "base"}},
	{"two groups define jq differently", "version: 1\ngroups:\n  base:\n    - jq\n  work:\n    - jq: {via: brew}\n  extra: [git]\n",
		[]string{"base", "work", "extra"}},
	{"three groups, two conflicts", "version: 1\ngroups:\n  a:\n    - jq\n  b:\n    - jq: {via: brew}\n  c:\n    - jq: {via: choco}\n",
		[]string{"a", "b", "c"}},
	{"one group defines jq twice", "version: 1\ngroups:\n  bad:\n    - jq\n    - jq: {via: brew}\n  good: [git]\n", []string{"bad", "good"}},
	{"its only group defines jq twice", "version: 1\ngroups:\n  bad:\n    - jq\n    - jq: {via: brew}\n", []string{"bad"}},
	{"someone else's, with a conflict", "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base:\n    - jq\n  work:\n    - jq: {via: brew}\n",
		[]string{"base", "work"}},
	{"does not parse", "version: 1\ngroups: [\n", nil},
	{"an unknown key", "version: 1\ngroupz:\n  base: [jq]\n", nil},
}

// For every file: each group Options offers is one Check lets a request
// name alone (no refusal, or needs_review for someone else's file, which
// Options flags), each group it leaves out is one Check refuses with
// file_invalid, and a file marked invalid is one whose every group Check
// refuses with file_invalid.
func TestOptionsAgreeWithCheck(t *testing.T) {
	for _, f := range optionFiles {
		t.Run(f.name, func(t *testing.T) {
			w := debianWorld(t)
			w.writeFile(f.file)
			opts, err := w.planner.Options(context.Background())
			if err != nil {
				t.Fatalf("Options: %s", describe(err))
			}
			if !opts.File.Found {
				t.Fatal("the file was not found")
			}
			if opts.File.Invalid && len(opts.File.Groups) != 0 {
				t.Fatalf("an invalid file offers groups %+v", opts.File.Groups)
			}
			offered := map[string]bool{}
			for _, g := range opts.File.Groups {
				offered[g.Name] = true
			}
			usable := 0
			for _, g := range f.groups {
				err := w.planner.Check(context.Background(), groups(g))
				switch code := refusalCode(err); {
				case offered[g] && err == nil:
					usable++
				case offered[g] && code == pkgrequest.CodeNeedsReview:
					usable++
					if !opts.File.NeedsReview {
						t.Errorf("%s: Check says needs_review, Options does not", g)
					}
				case offered[g]:
					t.Errorf("%s is offered, Check refuses it: %s", g, describe(err))
				case code != pkgrequest.CodeFileInvalid:
					t.Errorf("%s is not offered, Check answers %s, want file_invalid", g, describe(err))
				}
			}
			if len(offered) != usable {
				t.Errorf("offered %d groups, %d of the file's groups are usable", len(offered), usable)
			}
			if opts.File.Invalid != (usable == 0) {
				t.Errorf("invalid %v with %d usable groups", opts.File.Invalid, usable)
			}
			if n := w.m.queryCount() + w.m.attachCount(); n != 0 {
				t.Fatalf("Options or Check used the fake managers %d times", n)
			}
		})
	}
}

// The conflict case, pinned: both groups are offered with their item
// counts, each plans alone, and only a request of both is refused.
func TestOptionsOfConflictingGroups(t *testing.T) {
	w := debianWorld(t)
	w.writeFile(optionFiles[1].file)
	opts, err := w.planner.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %s", describe(err))
	}
	want := pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 1}, {Name: "work", Items: 1}, {Name: "extra", Items: 1}}}
	if !reflect.DeepEqual(opts.File, want) {
		t.Fatalf("file %+v, want %+v", opts.File, want)
	}
	for _, g := range [][]string{{"base"}, {"work"}, {"extra"}, {"base", "extra"}, {"work", "extra"}} {
		if err := w.planner.Check(context.Background(), groups(g...)); err != nil {
			t.Errorf("Check %v: %s", g, describe(err))
		}
		if _, err := w.planner.Plan(context.Background(), groups(g...)); err != nil {
			t.Errorf("Plan %v: %s", g, describe(err))
		}
	}
	for _, g := range [][]string{{"base", "work"}, {"work", "base", "extra"}} {
		if err := w.planner.Check(context.Background(), groups(g...)); refusalCode(err) != pkgrequest.CodeFileInvalid {
			t.Errorf("Check %v: %s, want file_invalid", g, describe(err))
		}
	}
	if err := w.planner.Check(context.Background(), groups("base", "nope")); refusalCode(err) != pkgrequest.CodeUnknownGroup {
		t.Errorf("Check with a missing group: %s, want unknown_group", describe(err))
	}

	// Someone else's file with the same conflict: offered, and flagged.
	w.writeFile(optionFiles[5].file)
	opts, err = w.planner.Options(context.Background())
	if err != nil {
		t.Fatalf("Options: %s", describe(err))
	}
	want = pkgrequest.OptionsFile{Found: true, NeedsReview: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 1}, {Name: "work", Items: 1}}}
	if !reflect.DeepEqual(opts.File, want) {
		t.Fatalf("someone else's file %+v, want %+v", opts.File, want)
	}
}

// A file that does not parse is found and invalid, offers no group, and
// every group request is file_invalid.
func TestOptionsOfAnUnparseableFile(t *testing.T) {
	for _, f := range optionFiles[6:] {
		w := debianWorld(t)
		w.writeFile(f.file)
		opts, err := w.planner.Options(context.Background())
		if err != nil {
			t.Fatalf("%s: Options: %s", f.name, describe(err))
		}
		if !reflect.DeepEqual(opts.File, pkgrequest.OptionsFile{Found: true, Invalid: true}) {
			t.Errorf("%s: file %+v, want found and invalid", f.name, opts.File)
		}
		if err := w.planner.Check(context.Background(), groups("base")); refusalCode(err) != pkgrequest.CodeFileInvalid {
			t.Errorf("%s: Check: %s, want file_invalid", f.name, describe(err))
		}
	}
}

// A context that ends while Options plans groups one by one ends Options
// with the context's error, never a partial list: here detection, which
// every plan runs, cancels it at its n-th call (the whole file fails before
// detection, so the three calls are the three groups' plans, the last one
// included).
func TestOptionsFallbackStopsWithTheContext(t *testing.T) {
	for n := 1; n <= 3; n++ {
		w := debianWorld(t)
		w.writeFile(optionFiles[1].file)
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		w.planner.Service.Detect = func(context.Context) platform.Machine {
			calls++
			if calls == n {
				cancel()
			}
			return w.machine
		}
		opts, err := w.planner.Options(ctx)
		cancel()
		if calls < n {
			t.Fatalf("control: detection ran %d times, fewer than %d", calls, n)
		}
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(opts, pkgrequest.Options{}) {
			t.Errorf("cancelled at detection %d: %s, %+v", n, describe(err), opts.File)
		}
	}
}
