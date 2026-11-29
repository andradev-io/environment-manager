package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// installOpConfig is what differs between the operations that run an install
// engine plan: the Packages step (question packages.run, approvals recorded)
// and the gopass install of the secrets step (question secrets.install, never
// unattended, nothing to approve: it reads no package file).
type installOpConfig struct {
	// Question is the runner's confirmation after the preview.
	Question setup.Question
	// RecordApproval: in an attended run (the runner calls Run only after a
	// person's yes) record the approval before running (the engine does
	// nothing unless the plan is a repository file that needs no review).
	RecordApproval bool
	// Command is the equivalent envmgr command of an install step, by
	// package name; nil: none is shown.
	Command func(name string) []string
}

// installOp runs an install engine plan inside the wizard. It holds the
// engine's install lock from Prepare until the runner closes it, so what the
// queries saw for the preview is what runs.
type installOp struct {
	prep  *install.Prepared
	steps []install.Step // what the preview shows; the engine runs its own copy
	cfg   installOpConfig
}

// newInstallOperation wraps an engine plan made in Prepare (install.Prepare
// or gopassinstall.Prepare) as a setup.Operation. The plan must have steps.
func newInstallOperation(prep *install.Prepared, cfg installOpConfig) *installOp {
	return &installOp{prep: prep, steps: prep.Steps(), cfg: cfg}
}

// Preview: one action per engine step, in the engine's order (sudo -v,
// apt-get update, the elevated installs, sudo -k, the rest), each with the
// exact command line it runs. Read-only queries and verification are not
// actions.
func (o *installOp) Preview() []setup.Action { return previewActions(o.steps, o.cfg.Command) }

func (o *installOp) Confirmation() setup.Question { return o.cfg.Question }

// Close releases the install lock (the runner calls it once it is done with
// the operation, whether Run ran or not).
func (o *installOp) Close() error { return o.prep.Close() }

// Run records the approval of an attended run, then runs the engine's steps
// on the terminal: stdin is the terminal when attended (the null device
// otherwise), the installers' output goes to IO.Out and IO.Err unwrapped,
// and IO.Hold is held around every installer and sudo. A cancelled context
// starts nothing more and never stops a running installer.
func (o *installOp) Run(ctx context.Context, term setup.IO) setup.Result {
	defer o.prep.Close()
	if ctx.Err() != nil {
		return setup.Result{Outcome: setup.Interrupted, Err: errors.New("not started: interrupted")}
	}
	for _, w := range o.prep.Warnings() {
		fmt.Fprintf(term.Err, "  warning: %s\n", printable(w))
	}
	if o.cfg.RecordApproval && !term.Unattended {
		if err := o.prep.RecordApproval(); err != nil {
			fmt.Fprintf(term.Err, "  warning: this review was not recorded as an approval (%s); an unattended run will need a person for these packages again\n", printable(err.Error()))
		}
	}
	in := term.In
	if term.Unattended {
		in = nil
	}
	rep := o.prep.Run(ctx, install.Terminal{In: in, Out: term.Out, Err: term.Err, Hold: term.Hold})
	var b strings.Builder
	_ = rep.WriteSummary(&b)
	for _, line := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
		fmt.Fprintf(term.Err, "  %s\n", line)
	}
	return reportResult(rep)
}

// previewActions turns engine steps into preview actions.
func previewActions(steps []install.Step, command func(string) []string) []setup.Action {
	acts := make([]setup.Action, 0, len(steps))
	for _, s := range steps {
		a := setup.Action{
			Runs:     append([]string(nil), s.Argv...),
			Elevated: s.Elevated,
			NeedsElevation: s.Sudo || s.Kind == install.StepRefresh ||
				(s.Kind == install.StepInstall && needsRootManager(s.Entry.Manager)),
		}
		withNotes := false
		switch s.Kind {
		case install.StepSudoValidate:
			a.Summary = "sudo asks for your password once, before the commands that need root (sudo reads it itself; envmgr never does)"
		case install.StepSudoDrop:
			a.Summary = "drop sudo's cached password before anything runs without root"
		case install.StepRefresh:
			a.Summary = "refresh apt's package lists (it upgrades nothing)"
			a.Network = true
		case install.StepInstall:
			a.Summary = "install " + s.Entry.Name + " with " + string(s.Entry.Manager)
			if s.Entry.ID != "" && s.Entry.ID != s.Entry.Name {
				a.Summary += " (" + s.Entry.ID + ")"
			}
			a.Network = true
			if command != nil {
				a.Command = command(s.Entry.Name)
			}
			withNotes = true
		default:
			a.Summary = "a step this envmgr does not run (" + s.Kind.String() + ")"
		}
		if len(s.Env) > 0 {
			a.Summary += "; with " + strings.Join(s.Env, " ")
		}
		if withNotes {
			for _, n := range s.Notes {
				a.Summary += "; " + n
			}
		}
		acts = append(acts, a)
	}
	return acts
}

// reportResult maps an engine report (plan section 4, "Result mapping"):
// interrupted, else any failed: failed; else anything that needs a person
// (manual, blocked, agreements, not approved, not run for a reason other than
// an interrupt): needs a person; else done (something installed) or already
// done. Entries that did not finish become leftovers with their retry
// command; a reboot and tools not yet on PATH become restarts.
func reportResult(rep install.Report) setup.Result {
	var res setup.Result
	interrupted := rep.Interrupted
	failed, person, installed := 0, 0, 0
	for _, it := range rep.Items {
		switch it.Outcome {
		case install.Installed:
			installed++
			res.Changed = append(res.Changed, "installed "+it.Name+" ("+string(it.Manager)+")")
		case install.Interrupted:
			interrupted = true
			res.Leftovers = append(res.Leftovers, itemLeftover(it))
		case install.Failed:
			failed++
			res.Leftovers = append(res.Leftovers, itemLeftover(it))
		case install.NeedsPerson:
			person++
			res.Leftovers = append(res.Leftovers, itemLeftover(it))
		case install.NotRun:
			if !rep.Interrupted {
				person++
			}
			res.Leftovers = append(res.Leftovers, itemLeftover(it))
		}
	}
	switch {
	case interrupted:
		res.Outcome, res.Err = setup.Interrupted, errors.New("interrupted: nothing more was started (listed below)")
	case failed > 0:
		res.Outcome, res.Err = setup.Failed, fmt.Errorf("%s failed (output above)", plural(failed, "package", "packages"))
	case person > 0:
		res.Outcome, res.Err = setup.NeedsPerson, fmt.Errorf("%s a person", plural(person, "package needs", "packages need"))
	case installed > 0:
		res.Outcome = setup.Done
	default:
		res.Outcome = setup.AlreadyDone
	}
	if rep.Reboot {
		res.Restarts = append(res.Restarts, setup.Restart{Kind: setup.RestartReboot, Reason: "an installer said a restart of the computer finishes its work"})
	}
	if len(rep.NewShell) > 0 {
		res.Restarts = append(res.Restarts, setup.Restart{Kind: setup.RestartTerminal, Reason: "newly installed tools are not on this terminal's PATH yet",
			Tools: append([]string(nil), rep.NewShell...)})
	}
	return res
}
