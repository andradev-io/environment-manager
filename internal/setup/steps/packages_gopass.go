package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// gopassQuestion is the confirmation of the gopass install. It is never
// marked Unattended: --yes never answers it (phase 5 plan, section 5, "The
// secrets step"; the secrets step does not even delegate under --yes).
var gopassQuestion = setup.Question{
	ID:   "secrets.install",
	Text: "Install gopass with these commands now?",
}

// NewGopassInstaller is the wizard's gopass install offer (phase 5 plan,
// section 5, "Wizard"): gopassinstall.Prepare on the package service and
// engine host of the Packages step p (nil: the real machine), so both share
// one service per run and one install lock file. The command sets it as
// Options.GopassInstaller.
//
// Prepare runs the engine's read-only queries and the phase 2 gopass check
// (through the run's secretcheck.Env). Nothing it may run: the parts that
// need a person (with gopass's setup text on the Debian family) as
// *setup.PersonNeeded, else nothing to do. Otherwise an operation like the
// Packages step's (one action per engine step, IO.Hold around every
// installer, the install lock held until the runner closes it) that asks
// secrets.install and records no approval (it reads no package file).
func NewGopassInstaller(p *Packages) GopassInstaller {
	if p == nil {
		p = &Packages{}
	}
	return &gopassInstaller{p: p}
}

type gopassInstaller struct{ p *Packages }

func (g *gopassInstaller) options(env *setup.Env) gopassinstall.Options {
	secrets := env.Secrets
	if secrets.Environ == nil {
		secrets.Environ = runEnviron(env)
	}
	return gopassinstall.Options{
		Host: g.p.host(),
		Status: func(ctx context.Context) secretcheck.StoreStatus {
			return secretcheck.Status(ctx, secrets)
		},
		Install: install.Options{
			Unattended:       env.Unattended,
			PlanOnly:         env.PlanOnly,
			AcceptAgreements: env.Inputs.AcceptAgreements,
			AcceptRepoKeys:   env.Inputs.AcceptRepoKeys,
			AllowElevated:    env.AllowElevated,
		},
	}
}

func (g *gopassInstaller) Prepare(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error) {
	r, err := gopassinstall.PrepareDetailed(ctx, g.p.service(env), g.options(env))
	if err != nil {
		if r != nil {
			_ = r.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	prep := r.Prepared
	for _, n := range r.Notes {
		note(ask, "%s", n)
	}
	noteDecided(ask, prep)
	if len(prep.Steps()) == 0 {
		_ = r.Close()
		return nil, gopassWithoutSteps(r)
	}
	// gopass may be installed already but not on this PATH while another
	// part (git, gnupg) still has a step: say so before the question, do not
	// promise to install gopass, and do not end as done.
	off := presentOffPath(r, r.FixReport(install.Report{Items: prep.Items()}).Items)
	if off != nil {
		note(ask, "%s", off.Text)
	}
	return &gopassOp{
		installOp: newInstallOperation(prep, installOpConfig{
			Question: gopassConfirmation(prep.Steps()),
			Command:  func(string) []string { return []string{"envmgr", "secrets", "install"} },
		}),
		res: r,
		off: off,
	}, nil
}

// gopassConfirmation is secrets.install: "Install gopass ..." only when a
// shown command installs gopass; otherwise it names what the commands do
// install and says that gopass is not among them.
func gopassConfirmation(steps []install.Step) setup.Question {
	var names []string
	for _, s := range steps {
		if s.Kind != install.StepInstall {
			continue
		}
		if s.Entry.Name == gopassinstall.Gopass {
			return gopassQuestion
		}
		names = append(names, s.Entry.Name)
	}
	q := gopassQuestion
	q.Text = "Install " + strings.Join(names, ", ") + " with these commands now? (None of them installs gopass.)"
	return q
}

// gopassWithoutSteps is preparedWithoutSteps over the entries with this
// command's retry ("envmgr secrets install", not the engine's "<command>
// <name>"), plus gopass's own setup text on the Debian family.
func gopassWithoutSteps(r *gopassinstall.Result) error {
	items := r.FixReport(install.Report{Items: r.Prepared.Items()}).Items
	var failed []string
	var left []setup.Leftover
	for _, it := range items {
		switch it.Outcome {
		case install.Failed, install.Interrupted:
			failed = append(failed, itemLeftover(it).Text)
		case install.NeedsPerson, install.NotRun:
			left = append(left, itemLeftover(it))
		}
	}
	if setupText := debianSetupText(r); setupText != "" {
		left = append(left, setup.Leftover{Text: setupText, Command: "envmgr secrets status"})
	}
	off := presentOffPath(r, items)
	if off != nil {
		left = append([]setup.Leftover{*off}, left...)
	}
	switch {
	case len(failed) > 0:
		return fmt.Errorf("%s: %s", plural(len(failed), "part of the gopass install failed its checks", "parts of the gopass install failed their checks"), strings.Join(failed, "; "))
	case off != nil:
		return &setup.PersonNeeded{Reason: off.Text, Leftovers: left}
	case len(left) > 0:
		return &setup.PersonNeeded{Reason: "gopass cannot be installed by envmgr here; envmgr has nothing it may run", Leftovers: left}
	}
	return setup.ErrAlreadyDone
}

// presentOffPath is the leftover for a gopass the package check finds
// installed (by a manager, or as a binary it knows) while the gopass check
// before planning did not find it on this PATH: nothing to install, but not
// done either. nil otherwise.
func presentOffPath(r *gopassinstall.Result, items []install.Item) *setup.Leftover {
	if r.Before.State != secretcheck.NotInstalled {
		return nil
	}
	for _, it := range items {
		if it.Name != gopassinstall.Gopass || it.Outcome != install.Already {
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
		return &setup.Leftover{Text: text, Command: "envmgr secrets status"}
	}
	return nil
}

// debianSetupText is the gopass setup text of Result.Manual (the lines from
// "gopass on Debian" on), joined; "" when there is none.
func debianSetupText(r *gopassinstall.Result) string {
	for i, l := range r.Manual {
		if strings.HasPrefix(l, "gopass on Debian") {
			var parts []string
			for _, x := range r.Manual[i:] {
				parts = append(parts, strings.TrimSpace(x))
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

// gopassOp is the Packages step's operation with the gopass install's
// report: the retry commands are this command's, and after the run gopass
// is checked again (open a new terminal, another gopass still first...).
type gopassOp struct {
	*installOp
	res *gopassinstall.Result
	// off: gopass is installed but not on this PATH (presentOffPath); the
	// run then needs a person whatever else it installed.
	off *setup.Leftover
}

func (o *gopassOp) Run(ctx context.Context, term setup.IO) setup.Result {
	defer o.prep.Close()
	if ctx.Err() != nil {
		return setup.Result{Outcome: setup.Interrupted, Err: errors.New("not started: interrupted")}
	}
	for _, w := range o.prep.Warnings() {
		fmt.Fprintf(term.Err, "  warning: %s\n", printable(w))
	}
	in := term.In
	if term.Unattended {
		in = nil
	}
	rep := o.res.Run(ctx, install.Terminal{In: in, Out: term.Out, Err: term.Err, Hold: term.Hold})
	var b strings.Builder
	_ = rep.WriteSummary(&b)
	for _, line := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
		fmt.Fprintf(term.Err, "  %s\n", line)
	}
	after := o.res.After(context.WithoutCancel(ctx), rep)
	for _, l := range after.Lines {
		fmt.Fprintf(term.Err, "  %s\n", printable(l))
	}
	res := reportResult(rep)
	if after.NewTerminal && !hasTerminalRestart(res.Restarts, "gopass") {
		res.Restarts = append(res.Restarts, setup.Restart{Kind: setup.RestartTerminal, Reason: "gopass was installed but this terminal does not find it yet", Tools: []string{"gopass"}})
	}
	return withOffPath(res, o.off, term)
}

// withOffPath turns a run that left gopass installed but off this PATH into
// "needs a person" with the off-PATH leftover first. A failed or interrupted
// run keeps its outcome (it wins) but gets the leftover too.
func withOffPath(res setup.Result, off *setup.Leftover, term setup.IO) setup.Result {
	if off == nil {
		return res
	}
	fmt.Fprintf(term.Err, "  %s\n", printable(off.Text))
	res.Leftovers = append([]setup.Leftover{*off}, res.Leftovers...)
	switch res.Outcome {
	case setup.Failed, setup.Interrupted, setup.NeedsPerson:
		return res
	}
	res.Outcome, res.Err = setup.NeedsPerson, errors.New(off.Text)
	return res
}

func hasTerminalRestart(rs []setup.Restart, tool string) bool {
	for _, r := range rs {
		if r.Kind != setup.RestartTerminal {
			continue
		}
		for _, t := range r.Tools {
			if t == tool {
				return true
			}
		}
	}
	return false
}
