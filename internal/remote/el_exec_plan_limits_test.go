package remote

import (
	"context"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// A plan and the link that applies it check the same limits: a dry run whose
// answer fits but whose worst case (every entry failed, with the longest op,
// reason and a backup name) does not is refused by both with plan_too_large,
// and the plan issues no id that the link would then refuse.
func TestDotfilesPlanAndLinkLimitsAgree(t *testing.T) {
	w := newDotWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	rb := recordBackend(t)
	tg := w.target(RoleReadWrite)
	const copies = 470
	long := "~/" + strings.Repeat("x", 800)
	rb.linkHook = func(opt dotfiles.LinkOptions, res *dotfiles.LinkResult, err *error) {
		if !opt.DryRun || *err != nil || len(res.Actions) != 1 {
			return
		}
		a := res.Actions[0]
		a.Item.Link.Dest = long
		res.Actions = nil
		for range copies {
			res.Actions = append(res.Actions, a)
		}
	}
	// The premise: the dry run's own answer fits, its worst case does not.
	dry, err := serviceBackend{w.svc}.Link(context.Background(), dotfiles.LinkOptions{DryRun: true})
	if err != nil || len(dry.Actions) != 1 {
		t.Fatalf("dry run: %v %+v", err, dry.Actions)
	}
	dry.Actions[0].Item.Link.Dest = long
	sh := shaper{home: dry.Plan.Home, repo: w.repo}
	var entries []DotfilesEntry
	for range copies {
		entries = append(entries, sh.action(dry.Actions[0]))
	}
	fits := &DotfilesResult{Registered: true, Mode: DotfilesModeLink, PlanID: testPlanID, Entries: entries}
	if fits.CheckLimits() != nil || worstCase(entries).CheckLimits() == nil {
		t.Fatal("the premise does not hold: change the sizes")
	}

	for _, j := range []Job{{Op: OpDotfilesPlan}, {Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}}} {
		res := ExecuteJobContext(context.Background(), tg, j)
		if res.OK || res.Code != CodePlanTooLarge || res.Dotfiles != nil {
			t.Fatalf("%s: %+v (an id: %v)", j.Op, res, res.Dotfiles != nil && res.Dotfiles.PlanID != "")
		}
		accepted(t, j, res)
	}
	if rb.has("link:expect") {
		t.Fatalf("link went on: %v", rb.took())
	}

	// Within the worst case both go on: the plan gives an id.
	rb.linkHook = nil
	res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesPlan})
	if !res.OK || res.Dotfiles == nil || !dotfiles.ValidPlanID(res.Dotfiles.PlanID) {
		t.Fatalf("plan within the limits: %+v", res)
	}
}
