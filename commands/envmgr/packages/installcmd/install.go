// Package installcmd is `envmgr packages install` (phase 5 plan, section 2):
// the one packages subcommand that installs. It is a package of its own so
// that the reporting subcommands (plan, search, check, adopt, catalog) in
// commands/envmgr/packages stay unable to reach the install engine: only
// packages.go attaches this command, and a test checks that no other file
// there imports the engine.
//
// The command selects what to install, refuses what section 2 refuses
// before any manager is asked anything, lets the engine
// (internal/packages/install) ask the managers read-only questions, shows
// every command and asks, then lets the engine run exactly those commands.
// It owns Ctrl-C for the whole run (the engine installs no handler).
//
// Output: the preview, the questions, warnings and the installers' own
// output go to the terminal (stderr; installers also write to stdout
// without --json). stdout carries only the report: the summary, the --plan
// plan and id, the --print command lines, or with --json one JSON document.
// No command prints code for a shell to evaluate.
package installcmd

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/spf13/cobra"
)

const long = `Install packages with this machine's own package managers: from your
package file (.envmgr.packages.yaml in your dotfiles repository or in the
envmgr home) or catalog names. envmgr first asks the managers read-only
questions (is it installed, does that exact name exist), shows every
command it will run, elevated ones first, and asks. The answer is no unless
you type y. Then it runs those commands, one at a time, and nothing else.

  envmgr packages install --group base     # a group of your package file
  envmgr packages install jq ripgrep       # names (the file's own mappings apply)
  envmgr packages install --all            # every group
  envmgr packages install                  # the groups of your last --group run
  envmgr packages install --plan --group base   # show the plan and its id
  envmgr packages install --print jq       # print the commands; run nothing

Without names, --group or --all the remembered groups are used (written
after a run with --group, unless --no-save); with none, the groups are
listed and nothing runs. With --file or --catalog groups are neither
remembered nor taken from memory: name them. --via <manager> installs names with that manager
only. Whatever is already installed (by any manager, or found on PATH) is
left alone. Nothing is ever removed or upgraded.

Elevation: commands that need root (apt-get, dnf, pacman) run through sudo,
visibly, one at a time; sudo asks for your password itself (envmgr never
reads, stores or passes it) and envmgr runs sudo -k after the last of them.
envmgr refuses to run under sudo itself. On Windows envmgr never elevates;
an installer may show its own UAC prompt. In an elevated (administrator)
terminal everything envmgr starts runs as administrator: choco runs after
your confirmation, but winget, scoop and other programs found through PATH
or in a folder you can write are not even asked anything unless you agree
to an extra question or pass --allow-elevated.

What a package runs while it installs (maintainer scripts, installers)
runs with the manager's rights; the plan and your answer are the control.

Without --yes a terminal is needed, also with --expect-plan: it replaces
only envmgr's question, and sudo and the managers may still ask.

Someone else's package file (one with an origin line) and a --catalog index
always need you: no --yes, no --expect-plan, no remembered groups. A
package file in your dotfiles repository installs under --yes only entries
you approved by confirming a run of the same file.

Exit codes: 0 everything installed or present (also "no" at the question),
1 at least one failed (the others still ran), an invalid file or catalog,
an unknown group; 2 refused before anything ran (bad flags, no terminal,
sudo envmgr, another install running, nothing selected, a changed
--expect-plan, a flag refused for this file or catalog); 3 something needs
you (manual steps, agreements, elevation, not approved); 130 interrupted.`

type flags struct {
	groups                                     []string
	all                                        bool
	file, via, catalog, expect                 string
	plan, print, yes, ask                      bool
	agreements, repoKeys, allowElevated, fresh bool
	noSave, json                               bool
}

type command struct{ d deps }

// Attach builds `envmgr packages install` and attaches it to parent (the
// packages command, whose flag error function it inherits).
func Attach(parent *cobra.Command, s Seams) *cobra.Command {
	attachPending(parent, pendingDepsFor(defaultDeps(s)))
	return attach(parent, defaultDeps(s))
}

func attach(parent *cobra.Command, d deps) *cobra.Command {
	c := &command{d: d}
	var v flags
	cmd := &cobra.Command{
		Use:           "install [name...]",
		Short:         "Install packages with this machine's package managers (shows every command and asks first)",
		Long:          long,
		Args:          cobra.ArbitraryArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, args []string) error { return c.run(cmd, args, v) },
	}
	f := cmd.Flags()
	f.StringArrayVar(&v.groups, "group", nil, "install this group of the package file (repeatable)")
	f.BoolVar(&v.all, "all", false, "install every group of the package file")
	f.StringVar(&v.file, "file", "", "package file (default: the dotfiles repository's, else the envmgr home's)")
	f.StringVar(&v.via, "via", "", "with names only: install them with this manager, no other")
	f.BoolVar(&v.plan, "plan", false, "show the plan (after the managers' read-only answers) and its id; run nothing")
	f.BoolVar(&v.print, "print", false, "print the commands to stdout to run yourself (no error handling); run nothing")
	f.BoolVar(&v.yes, "yes", false, "no question: managers get their non-interactive flags, stdin is closed, sudo -n; refused for someone else's file and --catalog")
	f.BoolVar(&v.ask, "ask", false, "leave the package managers' own questions to you")
	f.BoolVar(&v.agreements, "accept-agreements", false, "accept licence and source agreements for you (winget's agreement flags, choco -y); without it they ask, or under --yes are not run")
	f.BoolVar(&v.repoKeys, "accept-repo-keys", false, "pass dnf -y and pacman --noconfirm, which may also accept a new signing key of a repository you already configured")
	f.BoolVar(&v.allowElevated, "allow-elevated", false, "in an elevated Windows terminal, also run winget, scoop and other programs found through PATH or in a folder you can write, as administrator")
	f.BoolVar(&v.fresh, "refresh", false, "apt only: run sudo apt-get update first (listed in the plan)")
	f.StringVar(&v.expect, "expect-plan", "", "run only if the plan id (from --plan with the same flags) is still this id; replaces envmgr's question (a terminal is still needed without --yes)")
	f.BoolVar(&v.noSave, "no-save", false, "do not remember the --group selection (never remembered with --file or --catalog)")
	f.StringVar(&v.catalog, "catalog", "", "use this catalog index instead of the built-in one (untrusted: always needs you)")
	f.BoolVar(&v.json, "json", false, "print the report (or with --plan the plan) as JSON on stdout; installers' output then goes to stderr")
	helpers.CobraHelper.AddCommandToParent(cmd, parent)
	return cmd
}

// refusef is a refusal before anything ran: exit code 2.
func refusef(format string, a ...any) error {
	return exitcode.New(exitcode.Refused, fmt.Errorf(format, a...))
}

// failed is an ordinary failure (exit 1) with a text safe for a terminal.
func failed(err error) error {
	if err == nil {
		return nil
	}
	var xe *exitcode.Error
	if errors.As(err, &xe) {
		return err
	}
	return exitcode.New(exitcode.Failed, errors.New(printableMultiline(err.Error())))
}

// interrupted is exit code 130 before anything was installed.
func interrupted() error {
	return exitcode.New(exitcode.Interrupted, errors.New("interrupted; nothing was installed"))
}

func printable(s string) string { return prompt.Printable(s) }

func printableMultiline(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prompt.Printable(l)
	}
	return strings.Join(lines, "\n")
}

func warn(w io.Writer, list ...string) {
	for _, s := range list {
		fmt.Fprintln(w, "warning: "+printable(s))
	}
}

func ctxOf(cmd *cobra.Command) gocontext.Context {
	if x := cmd.Context(); x != nil {
		return x
	}
	return gocontext.Background()
}

// checkFlags refuses (exit 2) what does not go together, before anything is
// read.
func checkFlags(cmd *cobra.Command, args []string, v flags) error {
	for _, n := range []string{"file", "via", "catalog", "expect-plan"} {
		f := cmd.Flags().Lookup(n)
		if f != nil && f.Changed && strings.TrimSpace(f.Value.String()) == "" {
			return refusef("--%s needs a value", n)
		}
	}
	for _, g := range v.groups {
		if strings.TrimSpace(g) == "" {
			return refusef("--group needs a value")
		}
	}
	switch {
	case v.yes && v.ask:
		return refusef("--yes runs without a person and --ask leaves the managers' questions to one: they cannot go together")
	case v.plan && v.print:
		return refusef("--plan and --print cannot go together: --plan shows the plan and its id, --print the bare commands")
	case v.print && v.json:
		return refusef("--print writes command lines to stdout; it cannot go with --json (use --plan --json)")
	case v.expect != "" && (v.plan || v.print):
		return refusef("--expect-plan runs the plan; it cannot go with --plan or --print")
	case v.all && (len(args) > 0 || len(v.groups) > 0):
		return refusef("--all selects every group; it cannot go with names or --group")
	case v.via != "" && (len(v.groups) > 0 || v.all):
		return refusef("--via goes with package names only, not with --group or --all (a package file item can name its own via)")
	case v.via != "" && len(args) == 0:
		return refusef("--via needs package names: envmgr packages install <name> --via %s", printable(v.via))
	case v.via != "" && !pkgid.Known(pkgid.Manager(v.via)):
		var all []string
		for _, m := range pkgid.All() {
			all = append(all, string(m))
		}
		return refusef("--via %s is not a package manager envmgr knows (%s)", strconv.Quote(v.via), strings.Join(all, ", "))
	}
	return nil
}

func (c *command) run(cmd *cobra.Command, args []string, v flags) error {
	if err := checkFlags(cmd, args, v); err != nil {
		return err
	}
	planOnly := v.plan || v.print
	attended := !v.yes && v.expect == "" && !planOnly
	// Without --yes a run is interactive, --expect-plan included: stdin goes
	// to sudo and the managers, which may ask. So no terminal is exit 2 at
	// once unless --yes, --plan or --print (section 2).
	if !v.yes && !planOnly && !c.d.terminal() {
		return refusef("envmgr packages install needs a terminal on stdin and stderr without --yes: it asks first, and sudo and the package managers may ask too (--expect-plan replaces only envmgr's question); nothing was run. " +
			"Use --plan or --print to see what it would do, or --yes to run without questions")
	}
	svc, err := c.d.service()
	if err != nil {
		return failed(err)
	}
	stdout, stderr := lockedWriter(cmd.OutOrStdout()), lockedWriter(cmd.ErrOrStderr())

	ctx, cancel := gocontext.WithCancel(ctxOf(cmd))
	defer cancel()
	sig := startSignals(c.d.signals, cancel, stderr, c.d.exit, c.d.handled)
	defer sig.stop()

	req := ipkg.Request{Groups: v.groups, Names: args, CatalogPath: v.catalog, Via: pkgid.Manager(v.via), Bootstrap: true}
	if v.file != "" {
		abs, err := filepath.Abs(v.file)
		if err != nil {
			return refusef("--file %s: %s", strconv.Quote(v.file), printable(err.Error()))
		}
		// A path the person typed: their own file (its origin line, if any,
		// still lowers it).
		req.File = v.file
		req.Policy = pkgfile.Private
		req.Origin = pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: abs}
	}
	remembered := false
	// Remembered groups name groups, not a file: they are neither used nor
	// saved with --file or --catalog, so another file's group of the same
	// name is never installed by a later bare run.
	unbound := v.file != "" || v.catalog != ""
	if len(args) == 0 && len(v.groups) == 0 && !v.all {
		groups, err := c.rememberedGroups(ctx, svc, req, stderr, unbound)
		if err != nil {
			return err
		}
		req.Groups, remembered = groups, true
	}

	// The review rules come first, from the plan alone: no manager has been
	// asked anything yet.
	mode := manager.Mode{Unattended: v.yes, Ask: v.ask, AcceptAgreements: v.agreements, AcceptRepoKeys: v.repoKeys}
	pl, _, err := svc.Plan(ctx, req, mode)
	if err != nil {
		return planErr(ctx, err)
	}
	if err := sudoRefusal(pl); err != nil {
		return err
	}
	if pl.NeedsReview() {
		switch {
		case v.expect != "":
			return refusef("--expect-plan cannot be used: %s. Run it in a terminal without --expect-plan and confirm it yourself; nothing was run", reviewWhy(pl))
		case v.yes && !catalogCIAllowed(svc, pl):
			return refusef("--yes cannot be used: %s. Run it in a terminal without --yes and confirm it yourself; nothing was run", reviewWhy(pl))
		}
	}

	o := install.Options{
		Unattended: v.yes, Ask: v.ask, AcceptAgreements: v.agreements, AcceptRepoKeys: v.repoKeys,
		AllowElevated: v.allowElevated, Refresh: v.fresh, ExpectPlan: v.expect, PlanOnly: planOnly,
		Save:             len(v.groups) > 0 && !v.noSave && !unbound,
		GroupsRemembered: remembered,
	}
	host := c.d.host()
	var p *install.Prepared
	defer func() {
		if p != nil {
			_ = p.Close()
		}
	}()
	if p, err = host.Prepare(ctx, svc, req, o); err != nil {
		return c.prepareErr(ctx, err, p, v, stdout, stderr)
	}
	if ctx.Err() != nil {
		return interrupted()
	}

	// An elevated Windows terminal: ask before anything found through PATH
	// or in a user-writable folder runs, queries included. Never for --yes
	// or --expect-plan (they need --allow-elevated), nor for --plan/--print.
	if refused := p.AdminRefused(); attended && !o.AllowElevated && len(refused) > 0 {
		yes, err := c.askElevated(ctx, stderr, refused)
		if err != nil {
			return err
		}
		if yes {
			_ = p.Close()
			p = nil
			o.AllowElevated = true
			if p, err = host.Prepare(ctx, svc, req, o); err != nil {
				return c.prepareErr(ctx, err, p, v, stdout, stderr)
			}
			if ctx.Err() != nil {
				return interrupted()
			}
		}
	}

	if planOnly {
		return c.showPlan(p, v, stdout, stderr)
	}

	term := install.Terminal{Out: stdout, Err: stderr, Hold: sig.hold}
	if v.json {
		// stdout carries only the JSON document: installers write to stderr.
		term.Out = stderr
	}
	if !v.yes {
		term.In = c.d.stdin()
	}
	if err := p.WritePreview(stderr); err != nil {
		return failed(err)
	}
	if len(p.Steps()) == 0 {
		// Nothing to run (all present, or only entries that need you): no
		// question; Run starts nothing and reports the entries.
		return c.finish(p.Run(ctx, term), p, v, stdout, stderr)
	}
	if attended {
		yes, err := c.ask(ctx, stderr, "Continue?")
		if err != nil {
			return err
		}
		if !yes {
			return c.declined(p, v, stdout)
		}
		if err := p.RecordApproval(); err != nil {
			warn(stderr, "your approval of this package file was not recorded: "+err.Error())
		}
	}
	return c.finish(p.Run(ctx, term), p, v, stdout, stderr)
}

// ask asks a yes/no question (default no) after throwing away what was typed
// ahead. "q" and end of input are no; an interrupt is exit 130.
func (c *command) ask(ctx gocontext.Context, w io.Writer, question string) (bool, error) {
	if err := c.d.discard(w); err != nil {
		return false, refusef("%s; the question was not asked and nothing was run", printable(err.Error()))
	}
	yes, err := c.d.confirm(ctx, w, question)
	switch {
	case ctx.Err() != nil || errors.Is(err, gocontext.Canceled):
		return false, interrupted()
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		return false, nil
	case err != nil:
		return false, failed(err)
	}
	return yes, nil
}

func (c *command) askElevated(ctx gocontext.Context, w io.Writer, names []string) (bool, error) {
	fmt.Fprintf(w, "\nThis terminal is elevated: everything envmgr starts from it runs as administrator.\n"+
		"These packages need programs found through PATH or in a folder you can write (winget, scoop),\n"+
		"which any of your programs could have changed; envmgr has not asked them anything yet:\n  %s\n"+
		"Answer yes to check and install them as administrator (you still confirm the plan), or no to leave them\n"+
		"to a normal terminal.\n", strings.Join(names, ", "))
	return c.ask(ctx, w, "Run them as administrator?")
}

// rememberedGroups is the selection when the person gave none: the
// remembered groups that still exist in the package file. None (or a plan
// that needs review): the groups are listed and the command exits 2.
func (c *command) rememberedGroups(ctx gocontext.Context, svc *ipkg.Service, req ipkg.Request, stderr io.Writer, unbound bool) ([]string, error) {
	res, basis, err := svc.PlanBasis(ctx, req, manager.Mode{})
	switch {
	case ctx.Err() != nil:
		return nil, interrupted()
	case errors.Is(err, pkgfile.ErrNoFile):
		return nil, refusef("nothing selected, and %s.\nName packages to install them from the catalog, for example: envmgr packages install git\n"+
			"or create %s in your dotfiles repository or in the envmgr home, for example:\n\n%s", printable(err.Error()), pkgfile.FileName, pkgfile.StarterExample)
	case err != nil:
		return nil, failed(err)
	}
	if err := sudoRefusal(res.Plan); err != nil {
		return nil, err
	}
	f := basis.Input.File
	path := ipkg.Safe(res.Plan.FilePath)
	if res.Plan.NeedsReview() {
		return nil, listGroups(f, path, "nothing selected; remembered groups are not used: "+reviewWhy(res.Plan))
	}
	if unbound {
		return nil, listGroups(f, path, "nothing selected; remembered groups are not used with --file or --catalog")
	}
	saved, note, rerr := install.RememberedGroups(svc)
	if note != "" {
		warn(stderr, note)
	}
	if rerr != nil {
		warn(stderr, rerr.Error()+"; treated as no remembered groups")
	}
	exists := map[string]bool{}
	if f != nil {
		for _, g := range f.Groups {
			exists[g.Name] = true
		}
	}
	var keep []string
	for _, g := range saved {
		if exists[g] {
			keep = append(keep, g)
		} else {
			warn(stderr, "the remembered group "+strconv.Quote(g)+" is no longer in "+path+"; ignored")
		}
	}
	if len(keep) == 0 {
		why := "nothing selected and no groups remembered"
		if len(saved) > 0 {
			why = "nothing selected, and none of the remembered groups exists any more"
		}
		return nil, listGroups(f, path, why)
	}
	fmt.Fprintf(stderr, "Using the remembered groups: %s (choose others with --group, or --all).\n", strings.Join(keep, ", "))
	return keep, nil
}

// listGroups is the exit-2 error that lists the package file's groups.
func listGroups(f *pkgfile.File, path, why string) error {
	var b strings.Builder
	b.WriteString(why + "; nothing was run.\n")
	b.WriteString("Name packages, --group <group> (repeatable) or --all.\n")
	if f == nil || len(f.Groups) == 0 {
		b.WriteString(path + " has no groups.")
		return refusef("%s", b.String())
	}
	b.WriteString("Groups in " + path + ":")
	for _, g := range f.Groups {
		word := "items"
		if len(g.Items) == 1 {
			word = "item"
		}
		fmt.Fprintf(&b, "\n  %s (%d %s)", ipkg.Safe(g.Name), len(g.Items), word)
	}
	return refusef("%s", b.String())
}

// planErr maps a planning error: an interrupt is 130, no package file names
// what was looked at, the rest (an invalid file or catalog, an unknown
// group) is 1.
func planErr(ctx gocontext.Context, err error) error {
	switch {
	case ctx.Err() != nil || errors.Is(err, gocontext.Canceled):
		return interrupted()
	case errors.Is(err, pkgfile.ErrNoFile):
		return exitcode.New(exitcode.Failed, fmt.Errorf("%s\n\nCreate %s in your dotfiles repository or in the envmgr home, for example:\n\n%s\nor install catalog packages by name: envmgr packages install git",
			printable(err.Error()), pkgfile.FileName, pkgfile.StarterExample))
	}
	return failed(err)
}

// prepareErr maps an error of the engine's Prepare. A changed --expect-plan
// comes with the new plan, which is shown (it runs nothing).
func (c *command) prepareErr(ctx gocontext.Context, err error, p *install.Prepared, v flags, stdout, stderr io.Writer) error {
	if errors.Is(err, install.ErrPlanChanged) && p != nil {
		if v.json {
			_ = writeJSON(stdout, planDoc(p, v.expect, exitcode.Refused))
		} else {
			fmt.Fprintln(stderr, "The new plan:")
			_ = p.WritePreview(stderr)
			fmt.Fprintln(stderr, "Plan id: "+p.ID())
		}
	}
	switch install.ErrorCode(err) {
	case exitcode.Refused:
		return refusef("%s", printable(err.Error()))
	case exitcode.Interrupted:
		return interrupted()
	}
	return planErr(ctx, err)
}

// sudoRefusal: envmgr itself was started with sudo (the engine refuses it
// too; refused here before the remembered groups or a plan are shown).
func sudoRefusal(pl plan.Plan) error {
	m := pl.Machine
	if m.OS != "windows" && m.Privilege.Root && m.Privilege.SudoUser != "" {
		return refusef("envmgr was started with sudo (as root for %s): it would use root's home and package file. Run it as yourself; it runs sudo itself, visibly, for what needs root. Nothing was run", printable(m.Privilege.SudoUser))
	}
	return nil
}

// reviewWhy says why a plan needs a person.
func reviewWhy(pl plan.Plan) string {
	if pl.ThirdParty {
		what := "this is someone else's package file"
		if pl.FileOrigin.Ref != "" {
			what = "this is someone else's setup " + ipkg.Safe(pl.FileOrigin.Ref)
		}
		return what + " and needs a person to review it (envmgr packages adopt makes a copy your own)"
	}
	return "a catalog given with --catalog decides what every name installs and needs a person to review it"
}

// catalogCIAllowed: the catalog CI build with CI=true lets --yes go with a
// --catalog index (not with someone else's file). The engine applies the
// same rule; this only keeps the command from refusing what it allows.
func catalogCIAllowed(svc *ipkg.Service, pl plan.Plan) bool {
	if !install.CatalogCIBuild() || !pl.LocalCatalog || pl.ThirdParty {
		return false
	}
	v, ok := execpath.System{}.LookupEnv(shell.CleanEnviron(svc.Environ), "CI")
	return ok && v == "true"
}

// showPlan is --plan and --print: nothing runs.
func (c *command) showPlan(p *install.Prepared, v flags, stdout, stderr io.Writer) error {
	code := planExitCode(p)
	switch {
	case v.print:
		if err := p.WritePreview(stderr); err != nil {
			return failed(err)
		}
		lines := p.PrintLines()
		fmt.Fprintln(stderr, "These command lines have no error handling: if you run them, a failed one does not stop the next, and nothing checks the result. envmgr ran none of them.")
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
		if _, err := io.WriteString(stdout, b.String()); err != nil {
			return failed(err)
		}
	case v.json:
		warn(stderr, p.Warnings()...)
		if err := writeJSON(stdout, planDoc(p, "", code)); err != nil {
			return failed(err)
		}
	default:
		var b strings.Builder
		if err := p.WritePreview(&b); err != nil {
			return failed(err)
		}
		b.WriteString("Nothing was run.\nPlan id: " + p.ID() + "\n")
		if _, err := io.WriteString(stdout, b.String()); err != nil {
			return failed(err)
		}
	}
	if code != exitcode.OK {
		return exitcode.New(code, nil)
	}
	return nil
}

// planExitCode is 1 when a name is in neither the catalog nor the package
// file (as packages plan), else 0: a shown plan is a success, entries that
// need you included.
func planExitCode(p *install.Prepared) int {
	for _, e := range p.Plan().Entries {
		if e.Status == plan.Unknown {
			return exitcode.Failed
		}
	}
	return exitcode.OK
}

// declined is "no" at the question: nothing ran, exit 0.
func (c *command) declined(p *install.Prepared, v flags, stdout io.Writer) error {
	if v.json {
		return failed(writeJSON(stdout, declinedDoc(p)))
	}
	_, err := fmt.Fprintln(stdout, "Nothing was run.")
	return failed(err)
}

// finish prints the report of a run and returns its exit code.
func (c *command) finish(rep install.Report, p *install.Prepared, v flags, stdout, stderr io.Writer) error {
	code := rep.ExitCode()
	if v.json {
		_ = rep.WriteSummary(stderr)
		if err := writeJSON(stdout, reportDoc(p, rep, code)); err != nil {
			return failed(err)
		}
	} else if err := rep.WriteSummary(stdout); err != nil {
		return failed(err)
	}
	if code != exitcode.OK {
		return exitcode.New(code, nil)
	}
	return nil
}
