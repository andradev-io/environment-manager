package dotfiles

// E7 fix round, finding 6: the plan id covers the manifest bytes the plan
// was made from, read once.

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A manifest rewritten after the plan read it (here during the dry run,
// before the id is computed) does not get into that plan's id: the id is
// the one of the manifest planned, and only a new plan sees the new bytes.
func TestPlanIDCoversTheManifestPlanned(t *testing.T) {
	w, s := planWorld(t)
	id := planIDOf(t, s, true)
	calls := 0
	s.Now = func() time.Time { // called in the dry run, after the plan and before the id
		calls++
		if calls == 1 {
			write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+twoLinks+`]} `)
		}
		return time.Now()
	}
	res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
	if calls == 0 {
		t.Fatal("the dry run never asked for the time: the manifest was not rewritten in it")
	}
	if err != nil || res.PlanID != id {
		t.Fatalf("plan id %s (%v), want %s: the id of the manifest that was planned", res.PlanID, err, id)
	}
	s.Now = nil
	if again := planIDOf(t, s, true); again == id {
		t.Fatal("a new plan of the rewritten manifest gave the same id")
	}
}
