package remote

import "testing"

// drainUploads spends kid's whole inventory upload budget; the hub's clock
// stands still, so nothing is earned back meanwhile.
func (d *dfHub) drainUploads(t *testing.T) {
	t.Helper()
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	for i := 0; d.h.takeUploadLocked("kid") == 0; i++ {
		if i > inventoryUploadMax {
			t.Fatal("the upload budget never ran out")
		}
	}
}

// uploadAllowed spends one upload of kid's budget if there is one.
func (d *dfHub) uploadAllowed() bool {
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	return d.h.takeUploadLocked("kid") == 0
}

// The hub credits a machine one inventory upload for an answer that changed
// it (resultChangedChild, the rule the child's dirty flag follows), so the
// upload that reports the change is on the parent: a stopped link that
// changed entries earns one, a pull that moved nothing does not.
func TestDotfilesUploadCreditFollowsWhatChanged(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{mirror: true})
	d.connect()
	stoppedLink := Result{Code: CodeStopped, Dotfiles: &DotfilesResult{Registered: true, Mode: DotfilesModeLink, PlanID: testPlanID, Entries: []DotfilesEntry{
		{Src: "bash/.bashrc", Dest: "~/.bashrc", Target: "~/.bashrc", Op: "linked"},
		{Src: "x", Dest: "~/x", Target: "~/x", Op: "failed", Reason: "other", Failed: true},
	}}}
	noOpPull := goodAnswer(OpDotfilesPull)
	noOpPull.Dotfiles.Pulled.To = noOpPull.Dotfiles.Pulled.From
	dryUnlink := Result{OK: true, Dotfiles: &DotfilesResult{Registered: true, Recorded: 2, Entries: []DotfilesEntry{
		{Src: "a", Target: "~/a", Op: "unlinked+would-restore", Backup: "a.envmgr-bak-20261209-101010"},
		{Name: "outside", Op: "unlinked"},
	}}}
	for _, c := range []struct {
		name   string
		job    Job
		answer Result
		credit bool
	}{
		{"a stopped link that changed entries", dfJob(OpDotfilesLink), stoppedLink, true},
		{"a link that changed entries", dfJob(OpDotfilesLink), goodAnswer(OpDotfilesLink), true},
		{"a pull that moved HEAD", dfJob(OpDotfilesPull), goodAnswer(OpDotfilesPull), true},
		{"an unlink", dfJob(OpDotfilesUnlink), goodAnswer(OpDotfilesUnlink), true},
		{"a pull with nothing new", dfJob(OpDotfilesPull), noOpPull, false},
		{"a stopped link that changed nothing", dfJob(OpDotfilesLink), Result{Code: CodeStopped}, false},
		{"a refused link", dfJob(OpDotfilesLink), Result{Code: CodeLocked}, false},
		{"a plan", dfJob(OpDotfilesPlan), goodAnswer(OpDotfilesPlan), false},
		{"a dry-run unlink", Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, dryUnlink, false},
		{"a status", dfJob(OpDotfilesStatus), goodAnswer(OpDotfilesStatus), false},
	} {
		d.drainUploads(t)
		if r := d.roundTrip(t, c.job, c.answer); r.err != nil || r.res.Code == CodeInvalidAnswer {
			t.Fatalf("%s: %+v %v", c.name, r.res, r.err)
		}
		if got := d.uploadAllowed(); got != c.credit {
			t.Fatalf("%s: an upload credit %v, want %v", c.name, got, c.credit)
		}
	}
}
