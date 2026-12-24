// Package install is envmgr's package install engine (phase 5 plan, sections
// 2 and 3): it turns a plan into the exact commands that will run, asks the
// package managers read-only questions first (presence, exact-name
// preflights, sudo), and then runs only those commands, one at a time.
//
// It decides what runs on a person's machine, some of it as root or
// administrator, so it enforces its rules itself rather than trusting its
// callers:
//
//   - Prepare runs queries only. Run starts nothing but the steps Prepare
//     returned (plus read-only re-checks), never reads the package file or
//     the catalog again, and gives every program an absolute path, a cleaned
//     environment and a working directory of its own.
//   - Someone else's file and a --catalog index need a person (section 2):
//     no --yes, no --expect-plan, no remembered groups, no approval.
//   - Repository files run unattended only for approved entries of the same
//     file (packages-approved.json).
//   - Elevated steps come first, then sudo -k, then the rest; sudo is only
//     ever given the fixed paths of apt-get, dnf and pacman; envmgr never
//     reads or passes a password. On Windows envmgr never elevates, and an
//     elevated terminal runs nothing but choco without --allow-elevated.
//   - Installers are never killed: a cancelled context means "start nothing
//     more". Run installs no signal handler; it holds Terminal.Hold around
//     every installer.
//
// Callers: call Prepare (or Host.Prepare in tests), show the preview
// (Prepared.WritePreview), ask the person, call RecordApproval after a yes,
// then Run; always Close the Prepared. Report.ExitCode gives the exit code of
// a finished run and ErrorCode the code of an error from Prepare.
package install

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// Terminal is where installers run. In is the terminal itself, nil when
// unattended (a nil In is the null device). Out and Err receive the
// installers' output: pass an *os.File unwrapped so that children get the
// terminal itself. Hold marks an installer that must not be interrupted (a
// second Ctrl-C then only says envmgr is waiting); it may be nil.
type Terminal struct {
	In       *os.File
	Out, Err io.Writer
	Hold     func(reason string) (release func())
}

// Options are the person's choices for one run. Only flags may set them,
// never a file. See Options.check for what is refused together.
type Options struct {
	// Unattended (--yes): no envmgr confirmation, managers get their
	// non-interactive flags, stdin is closed, sudo -n.
	Unattended bool
	// Ask (--ask): managers keep their own questions.
	Ask bool
	// AcceptAgreements (--accept-agreements) adds the licence and agreement
	// flags (winget, choco -y).
	AcceptAgreements bool
	// AcceptRepoKeys (--accept-repo-keys) adds dnf -y and pacman
	// --noconfirm, which may accept a repository signing key.
	AcceptRepoKeys bool
	// AllowElevated (--allow-elevated, or a yes to the extra question): in an
	// elevated Windows terminal, also run what is found through PATH or in a
	// user-writable folder (winget, scoop), as administrator.
	AllowElevated bool
	// Refresh (--refresh, apt only): a listed, elevated apt-get update runs
	// first.
	Refresh bool
	// Save: write the request's groups as the remembered groups after the
	// run (the command sets it for --group without --no-save). Never for a
	// run that needs review.
	Save bool
	// ExpectPlan (--expect-plan): run only when the new Prepared.ID equals
	// it; it replaces the confirmation, so the run is unreviewed.
	ExpectPlan string

	// PlanOnly (--plan, --print, and the agent's plan of a package request):
	// Prepare takes no lock, the Prepared is not runnable, its Run runs
	// nothing and its RecordApproval records nothing. Prepare also wraps the
	// runner it resolved in one that passes the read-only queries on and
	// refuses every Attach (queryOnlyRunner), so no code after Prepare can
	// start an installer through it. The id does not depend on it.
	PlanOnly bool
	// GroupsRemembered: the request's groups were read from the remembered
	// groups file, not given by the person. Refused (ErrNeedsReview) for a
	// plan that needs review.
	GroupsRemembered bool
	// NewSource: this run registered or cloned the dotfiles repository (the
	// wizard's Env.NewDotfilesSource). An unattended run then installs
	// nothing from a repository file, whatever approvals exist.
	NewSource bool
	// RetryCommand is what a person runs again for one entry; the entry name
	// is appended. Empty: "envmgr packages install" (with --file when the
	// request names a file). Content input always uses "envmgr setup --from
	// <ref>". It must be plain text (it is shown).
	RetryCommand string
}

// Errors of Prepare. Every refusal matches ErrRefused (exit 2) and one of the
// others; the text says why and is safe for a terminal.
var (
	// ErrRefused: refused before anything ran (exit 2).
	ErrRefused = errors.New("refused")
	// ErrOptions: options that do not go together, or a request install
	// cannot run (a simulated target).
	ErrOptions = errors.New("these options cannot be used together")
	// ErrNeedsReview: the plan needs a person (someone else's file, a
	// --catalog index or fetched content) and the options would skip them.
	ErrNeedsReview = errors.New("this plan needs a person to review it")
	// ErrPlanChanged: --expect-plan did not match; Prepare also returns the
	// new Prepared (which runs nothing) so the caller can show it.
	ErrPlanChanged = errors.New("the plan changed")
	// ErrLocked: another envmgr install holds packages.lock.
	ErrLocked = errors.New("another envmgr package install is running")
	// ErrSudoInvoked: envmgr itself was started with sudo (root with
	// SUDO_USER).
	ErrSudoInvoked = errors.New("envmgr was started with sudo")
)

// ErrorCode is the exit code for an error from Prepare: 0 for nil, 2 for a
// refusal (the lock in every form included, and an envmgr home that is
// missing or relative), 130 for an interrupt (a cancelled context), else 1
// (an invalid package file or catalog, an unknown group, other errors).
//
// A caller's deadline (context.DeadlineExceeded) is 1, not 130: 130 means a
// person or a signal stopped the run (phase 3's codes); a deadline is the
// caller's own limit, and its queries did not finish, which is a failure.
func ErrorCode(err error) int {
	switch {
	case err == nil:
		return exitcode.OK
	case errors.Is(err, ErrRefused):
		return exitcode.Refused
	case errors.Is(err, context.Canceled):
		return exitcode.Interrupted
	}
	return exitcode.Failed
}

// Outcome is what happened to one entry. The zero value is Failed, so an
// Item nobody filled in never reads as a success.
type Outcome int

// Outcomes.
const (
	Failed      Outcome = iota // it failed, or could not be checked
	Installed                  // an install command ran and the package is installed
	Already                    // present before anything ran (by any manager or a binary)
	NeedsPerson                // envmgr runs nothing more for it; a person must act
	Skipped                    // the item's own filters do not match this machine
	NotRun                     // not started (an interrupt, a stopped manager, sudo -k failed)
	Interrupted                // its installer was running when the run was interrupted
)

func (o Outcome) String() string {
	switch o {
	case Installed:
		return "installed"
	case Already:
		return "present"
	case NeedsPerson:
		return "needs you"
	case Skipped:
		return "skipped"
	case NotRun:
		return "not run"
	case Interrupted:
		return "interrupted"
	}
	return "failed"
}

// MarshalText is the outcome's name (the --json report).
func (o Outcome) MarshalText() ([]byte, error) { return []byte(o.String()), nil }

// Item is one entry of a report. Every text field is safe for a terminal.
type Item struct {
	Name    string        `json:"name"`
	Outcome Outcome       `json:"outcome"`
	Manager pkgid.Manager `json:"manager,omitempty"`
	// Reason says why (present: how it was found).
	Reason string `json:"reason,omitempty"`
	// Retry is the command a person runs again for this entry.
	Retry string `json:"retry,omitempty"`
	// Command is the command line that ran or would run (for an entry that
	// needs a person: what to run yourself), as shown in the preview.
	Command string `json:"command,omitempty"`
	// Elevated: the command runs (or would run) as root or administrator.
	Elevated bool `json:"elevated,omitempty"`
}

// Report is the result of Run. Items follow the plan's entries.
type Report struct {
	Items []Item `json:"items"`
	// Reboot: an installer said a restart finishes its work.
	Reboot bool `json:"reboot,omitempty"`
	// Interrupted: the run was interrupted (the context was cancelled).
	Interrupted bool `json:"interrupted,omitempty"`
	// NewShell names installed packages that need a new terminal: a listed
	// binary is still not found, and on Windows every install.
	NewShell []string `json:"newShell,omitempty"`
	// Warnings are for stderr; safe for a terminal.
	Warnings []string `json:"warnings,omitempty"`
}

// ExitCode picks, in this order: 130 if the run or any item was
// interrupted; 1 if any item failed; 3 if any item needs a person or was not
// run; else 0. A Report never gives 2.
func (r Report) ExitCode() int {
	interrupted, failed, person := r.Interrupted, false, false
	for _, it := range r.Items {
		switch it.Outcome {
		case Interrupted:
			interrupted = true
		case Failed:
			failed = true
		case NeedsPerson, NotRun:
			person = true
		}
	}
	switch {
	case interrupted:
		return exitcode.Interrupted
	case failed:
		return exitcode.Failed
	case person:
		return exitcode.NeedsPerson
	}
	return exitcode.OK
}
