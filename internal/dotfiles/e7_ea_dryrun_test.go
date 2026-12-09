package dotfiles

// E7 fix round, finding 2: a dry run of an interrupted entry settles its
// record the way the real run does (without writing anything), looks at the
// entry again, and reports what the real run would do, with the backup it
// would make.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDryRunOfInterruptedEntry(t *testing.T) {
	type outcome struct {
		dryOp, realOp string
		backup        bool   // the entry's original is moved aside
		reason        string // of a failed entry
	}
	for _, tc := range []struct {
		name   string
		intent func(t *testing.T, w world, dest string) *Intent
		want   outcome
	}{
		{"something else took the place", func(t *testing.T, w world, dest string) *Intent {
			// a half-written copy of envmgr's, and a file someone put at the
			// destination since (envmgr cannot show it made it)
			tmp := dest + tmpSuffix + "-0123456789abcdef"
			write(t, tmp, "half a copy")
			write(t, dest, "put there since")
			return &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy", Tmp: tmp}
		}, outcome{dryOp: "would-copied", realOp: "copied", backup: true}},
		{"the copy was made", func(t *testing.T, w world, dest string) *Intent {
			write(t, dest, "evil key")
			sum, err := fingerprint(dest)
			if err != nil {
				t.Fatal(err)
			}
			return &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy", Sum: sum}
		}, outcome{dryOp: "would-complete", realOp: "completed"}},
		{"nothing was written", func(t *testing.T, w world, dest string) *Intent {
			return &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy"}
		}, outcome{dryOp: "would-copied", realOp: "copied"}},
		{"a parent folder leads elsewhere now", func(t *testing.T, w world, dest string) *Intent {
			return &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy", Real: filepath.Join(w.root, "elsewhere", "k1")}
		}, outcome{dryOp: "failed", realOp: "failed", reason: ReasonParentChanged}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, s := planWorld(t)
			dest := filepath.Join(w.home, "k1")
			intent := tc.intent(t, w, dest)
			if err := s.Store.SaveApplied(Applied{Links: []AppliedLink{{Dest: dest, Intent: intent}}}); err != nil {
				t.Fatal(err)
			}
			home, record := snapshot(t, w.home), readRecord(t, s)

			var dry LinkResult
			// with a plan id (a copy of the record) and without (the plan's own)
			for _, wantID := range []bool{false, true} {
				r, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: wantID})
				if err != nil {
					t.Fatalf("dry run (plan id %v): %v", wantID, err)
				}
				checkClosed(t, r.Actions)
				a := actFor(t, r.Actions, dest)
				if a.Op != tc.want.dryOp || (a.Backup != "") != tc.want.backup || a.Reason != tc.want.reason {
					t.Fatalf("dry run (plan id %v): op %q backup %q reason %q (%v), want %q, a backup %v, reason %q", wantID, a.Op, a.Backup, a.Reason, a.Err, tc.want.dryOp, tc.want.backup, tc.want.reason)
				}
				if a.Backup != "" && !ownBackup(dest, a.Backup) {
					t.Fatalf("dry run: backup %q is not a backup name of the entry", a.Backup)
				}
				if a.Item.State != StateInterrupted {
					t.Fatalf("dry run: the entry is shown as %s, not as planned (interrupted)", a.Item.State)
				}
				// the dry run wrote nothing: the home (the temp copy stays) and the record
				sameSnapshot(t, "home", home, snapshot(t, w.home))
				if !bytes.Equal(record, readRecord(t, s)) {
					t.Fatal("the dry run changed the record")
				}
				if got := r.Plan.Applied; len(got.Links) != 1 || got.Links[0].Intent == nil {
					t.Fatalf("the dry run changed the plan's record: %+v", got.Links)
				}
				dry = r
			}

			// the real link accepts the dry run's plan id and does what it said
			res, err := s.Link(context.Background(), LinkOptions{Copy: true, ExpectPlan: dry.PlanID})
			if errors.Is(err, ErrPlanChanged) {
				t.Fatalf("the link refused the dry run's plan id: %v", err)
			}
			if err != nil {
				t.Fatalf("link: %v", err)
			}
			b := actFor(t, res.Actions, dest)
			if b.Op != tc.want.realOp || (b.Backup != "") != tc.want.backup || b.Reason != tc.want.reason {
				t.Fatalf("link: op %q backup %q reason %q (%v), want %q", b.Op, b.Backup, b.Reason, b.Err, tc.want.realOp)
			}
			if tc.want.backup {
				if got, _ := os.ReadFile(b.Backup); string(got) != "put there since" {
					t.Fatalf("the backup holds %q", got)
				}
			}
			if strings.HasPrefix(tc.want.realOp, "co") {
				if got, _ := os.ReadFile(dest); string(got) != "evil key" {
					t.Fatalf("%s holds %q, not the repository's keys", dest, got)
				}
			}
		})
	}
}
