package remote

import (
	"context"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The per-group item limit of an options answer is the most a valid package
// file holds (a file of MaxItems items may put them all in one group).
func TestOptionItemsLimitIsTheFileLimit(t *testing.T) {
	if pkgrequest.MaxOptionItems != pkgfile.MaxItems {
		t.Fatalf("pkgrequest.MaxOptionItems is %d, pkgfile.MaxItems %d", pkgrequest.MaxOptionItems, pkgfile.MaxItems)
	}
}

// A valid package file with one group over the plan limit (600 items) and
// one at the file limit: the child answers its options, and the hub keeps
// the answer as it is, groups and catalog names included. One item more is
// plan_too_large on the child, which the hub passes on as a refusal.
func TestOptionsLargeGroupAcceptedEndToEnd(t *testing.T) {
	e := newF3Env(t)
	want := f3Options()
	want.File.Groups = []pkgrequest.OptionGroup{
		{Name: "base", Items: 2},
		{Name: "all", Items: pkgrequest.MaxPlanItems + 100},
		{Name: "full", Items: pkgrequest.MaxOptionItems},
	}
	e.planner.options = func(context.Context) (pkgrequest.Options, error) { return want, nil }
	res := e.run(Job{Op: OpPackagesOptions})
	if !res.OK || res.Packages == nil || res.Packages.Options == nil {
		t.Fatalf("child: ok %v code %q", res.OK, res.Code)
	}
	out, err := checkHubPackagesAnswer(f4Job(OpPackagesOptions), res)
	if err != nil {
		t.Fatalf("hub refused the child's answer: %v", err)
	}
	got := out.Packages.Options
	if len(got.File.Groups) != 3 || got.File.Groups[1].Items != pkgrequest.MaxPlanItems+100 || got.File.Groups[2].Items != pkgrequest.MaxOptionItems || len(got.Catalog.Names) != len(want.Catalog.Names) {
		t.Fatalf("hub kept %+v", got)
	}

	over := f3Options()
	over.File.Groups[0].Items = pkgrequest.MaxOptionItems + 1
	e.planner.options = func(context.Context) (pkgrequest.Options, error) { return over, nil }
	res = e.run(Job{Op: OpPackagesOptions})
	wantCode(t, "a group over the file limit", res, CodePlanTooLarge)
	out, err = checkHubPackagesAnswer(f4Job(OpPackagesOptions), res)
	if err != nil || out.OK || out.Code != CodePlanTooLarge {
		t.Fatalf("hub: %+v %v", out, err)
	}
}
