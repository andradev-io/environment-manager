package gopassinstall

import (
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// StatusCommand is how a person checks gopass again.
const StatusCommand = "envmgr secrets status"

// OffPathText is what to tell a person when the package check finds gopass
// installed (by a manager, or as a binary it knows) while the gopass check
// before planning (before) did not find it on this PATH: nothing to install,
// but gopass is not usable here either. "" otherwise. items are the plan's
// decided entries (Prepared.Items). Shared by `envmgr secrets install` and
// the setup wizard. Safe for a terminal.
func OffPathText(before secretcheck.StoreStatus, items []install.Item) string {
	if before.State != secretcheck.NotInstalled {
		return ""
	}
	for _, it := range items {
		if it.Name != Gopass || it.Outcome != install.Already {
			continue
		}
		by := "the package check"
		if it.Manager != "" {
			by = string(it.Manager)
		}
		text := "gopass is installed by " + by + ", but not found on this PATH"
		if it.Reason != "" {
			text += " (" + it.Reason + ")"
		}
		text += ": open a new terminal (on Windows, programs started before an install do not see the new PATH), or add its folder to PATH, then check it"
		return packages.Safe(text)
	}
	return ""
}

// OffPath is OffPathText for this plan: gopass installed but not on this
// PATH before the run. "" when that is not the case.
func (r *Result) OffPath() string {
	if r == nil || r.Prepared == nil {
		return ""
	}
	return OffPathText(r.Before, r.Prepared.Items())
}

// OffPathAfter reports whether gopass is still off this PATH after a run
// (After): it was off PATH before, and the check after the run did not find
// it (or was not made, as nothing could change PATH). The command then
// exits 3 unless something failed or was interrupted.
func (r *Result) OffPathAfter(a After) bool {
	if r.OffPath() == "" {
		return false
	}
	return !a.Checked || a.Status.State == secretcheck.NotInstalled
}
