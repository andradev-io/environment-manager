// Package install implements `envmgr secrets install`: install gopass (and
// git, and gnupg when no gpg is found) with this machine's own package
// managers, through the packages service and install engine (phase 5 plan,
// section 5). Store setup stays `envmgr secrets setup`; keys are never
// copied.
//
// Everything, the managers' output included, goes to stderr; stdout stays
// empty. Exit codes: 0 installed or present (also "no" at the question); 1
// something failed; 2 refused before anything ran (bad flags, no terminal,
// sudo envmgr, the lock, --expect-plan mismatch); 3 something needs a
// person (manual parts such as gnupg, or gopass on Debian and Ubuntu); 130
// interrupted.
package install

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	envcontext "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// deps is what the command takes from the machine; tests replace it.
type deps struct {
	// service is the package service (process environment, envmgr home).
	service func() *packages.Service
	// host is the engine's test seam (nil: the real machine).
	host *install.Host
	// status checks gopass (nil: the real check).
	status func(gocontext.Context) secretcheck.StoreStatus
	// terminal reports whether stdin and stderr are both terminals.
	terminal func() bool
	// stdin is the terminal given to installers in an attended run.
	stdin func() *os.File
	// discard throws away input typed ahead of a question.
	discard func(w io.Writer) error
	// confirm asks a yes/no question on w (default no).
	confirm func(ctx gocontext.Context, w io.Writer, question string) (bool, error)
	// signals is where signals come from (nil: the process's own).
	signals <-chan os.Signal
	// exit ends the process at a second Ctrl-C.
	exit func(int)
}

const discardedNote = "  (what was typed before this question was discarded; answer now)"

func defaultDeps() deps {
	var once sync.Once
	var in *prompt.Reader
	reader := func() *prompt.Reader {
		once.Do(func() { in = prompt.NewReader(os.Stdin) })
		return in
	}
	return deps{
		service:  func() *packages.Service { return &packages.Service{Environ: os.Environ()} },
		terminal: func() bool { return prompt.IsTerminal(os.Stdin) && prompt.IsTerminal(os.Stderr) },
		stdin:    func() *os.File { return os.Stdin },
		discard: func(w io.Writer) error {
			n, err := reader().DiscardTypedAhead()
			if err != nil {
				return err
			}
			if n > 0 {
				fmt.Fprintln(w, discardedNote)
			}
			return nil
		},
		confirm: func(ctx gocontext.Context, w io.Writer, question string) (bool, error) {
			p := &prompt.Prompter{In: reader(), Out: w}
			return p.Confirm(ctx, question)
		},
		exit: os.Exit,
	}
}

type flags struct {
	plan, yes, noGPG                 bool
	via                              string
	acceptAgreements, acceptRepoKeys bool
	allowElevated                    bool
	expectPlan                       string
}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *envcontext.EnvContext
	parentCommand *cobra.Command
	deps          deps
	f             flags
}

// CreateCommand builds `envmgr secrets install` and attaches it to
// parentCommand.
func CreateCommand(context *envcontext.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	return newCommand(context, parentCommand, defaultDeps())
}

func newCommand(context *envcontext.EnvContext, parentCommand *cobra.Command, d deps) *cobra.Command {
	c := &commandDefinition{context: context, parentCommand: parentCommand, deps: d}
	return c.createCommandDefinition()
}

const long = `Install gopass with this machine's own package managers: gopass, git and,
when no gpg is found, GnuPG (--no-gpg skips it, for age users). Parts that
are already installed are skipped. Only envmgr's built-in catalog is used and
no package file is read. Store setup stays "envmgr secrets setup"; envmgr
never copies keys.

envmgr shows every command first (those that run with sudo first) and asks;
the answer is no unless you type y. Managers and sudo ask their own
questions on the terminal; envmgr never reads a password.

  Windows   winget, else scoop, else choco (choco needs an elevated terminal)
  macOS     Homebrew (its gopass brings GnuPG)
  Fedora    dnf; Arch: pacman
  Debian, Ubuntu and derivatives: never apt (the distro package named gopass
            is an unrelated tool): nix or Homebrew when one is installed, else
            instructions that envmgr shows and never runs
  RHEL family: no dnf package: nix or Homebrew, else instructions

GnuPG has no confirmed package id yet, so it is shown as something to install
yourself. All output, the managers' included, goes to stderr; stdout stays
empty.

  envmgr secrets install --plan        # show the plan and its id; runs nothing
  envmgr secrets install               # show, ask, install
  envmgr secrets install --yes         # unattended: sudo -n, no questions

--expect-plan <id> runs only if the plan's id (from --plan with the same
flags) is unchanged; it replaces envmgr's question only, so without --yes
it still needs a terminal (sudo and the managers may ask). In an elevated Windows
terminal everything would run as administrator: winget and scoop then run
only after an extra question, or with --allow-elevated.

Exit codes: 0 installed or present (also "no" at the question); 1 something
failed (the rest still ran); 2 refused before anything ran (bad flags, no
terminal without --yes or --plan, envmgr started with sudo, another install
running, --expect-plan not matching); 3 something needs you (manual parts,
an elevated or normal terminal needed, agreements or repository keys not
accepted); 130 interrupted.`

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:           "install [--plan] [--yes] [--no-gpg] [--via manager]",
		Short:         "Install gopass (and git, and GnuPG when missing) with this machine's package managers",
		Long:          long,
		Args:          refusedArgs(cobra.NoArgs),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runCommand,
	}
	command.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return exitcode.New(exitcode.Refused, fmt.Errorf("%s (see %s --help)", prompt.Printable(err.Error()), cmd.CommandPath()))
	})
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	fl := c.cmd.Flags()
	fl.BoolVar(&c.f.plan, "plan", false, "show the plan and its id (to stderr) and run nothing")
	fl.BoolVar(&c.f.yes, "yes", false, "do not ask: managers get their non-interactive flags, stdin is closed, sudo -n")
	fl.BoolVar(&c.f.noGPG, "no-gpg", false, "do not select GnuPG (for age users)")
	fl.StringVar(&c.f.via, "via", "", "use only this package manager ("+managerList()+"), no fallback; gopass is never installed with apt")
	fl.BoolVar(&c.f.acceptAgreements, "accept-agreements", false, "accept the package and source agreements (winget) and licences (choco -y)")
	fl.BoolVar(&c.f.acceptRepoKeys, "accept-repo-keys", false, "let dnf -y and pacman --noconfirm run, which may accept a signing key of an already configured repository")
	fl.BoolVar(&c.f.allowElevated, "allow-elevated", false, "in an elevated Windows terminal, also run winget and scoop (as administrator)")
	fl.StringVar(&c.f.expectPlan, "expect-plan", "", "run only if the plan's id is this one (from --plan with the same flags); replaces the question")
}

// managerList is every manager key --via accepts.
func managerList() string {
	var all []string
	for _, m := range pkgid.All() {
		all = append(all, string(m))
	}
	return strings.Join(all, ", ")
}

func refusedArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return refusef("%s (see %s --help)", prompt.Printable(err.Error()), cmd.CommandPath())
		}
		return nil
	}
}

func refusef(format string, a ...any) error {
	return exitcode.New(exitcode.Refused, fmt.Errorf(format, a...))
}

// done ends a run whose report was printed: only the code.
func done(code int) error {
	if code == exitcode.OK {
		return nil
	}
	return exitcode.New(code, nil)
}

// prepareErr is the error for main: the engine's code, the text made safe.
func prepareErr(err error) error {
	return exitcode.New(install.ErrorCode(err), errors.New(printableLines(err.Error())))
}

func printableLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prompt.Printable(l)
	}
	return strings.Join(lines, "\n")
}

func (c *commandDefinition) options(allowElevated bool) gopassinstall.Options {
	f := c.f
	return gopassinstall.Options{
		NoGPG: f.noGPG,
		Via:   pkgid.Manager(f.via),
		Install: install.Options{
			Unattended:       f.yes,
			AcceptAgreements: f.acceptAgreements,
			AcceptRepoKeys:   f.acceptRepoKeys,
			AllowElevated:    allowElevated,
			ExpectPlan:       f.expectPlan,
			PlanOnly:         f.plan,
		},
		Host:   c.deps.host,
		Status: c.deps.status,
	}
}

func (c *commandDefinition) checkFlags(cmd *cobra.Command) error {
	for _, n := range []string{"via", "expect-plan"} {
		fl := cmd.Flags().Lookup(n)
		if fl != nil && fl.Changed && strings.TrimSpace(fl.Value.String()) == "" {
			return refusef("--%s needs a value", n)
		}
	}
	if c.f.via != "" && !pkgid.Known(pkgid.Manager(c.f.via)) {
		return refusef("--via %s is not a package manager envmgr knows (%s)", prompt.Printable(c.f.via), managerList())
	}
	if c.f.plan && c.f.expectPlan != "" {
		return refusef("--expect-plan runs the plan; it cannot go with --plan")
	}
	return nil
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, _ []string) error {
	if err := c.checkFlags(cmd); err != nil {
		return err
	}
	// Everything goes to stderr: stdout may be evaluated by a shell. The real
	// stderr is passed unwrapped (installers get the terminal itself); any
	// other writer is shared with the signal handler under a lock.
	stderr := cmd.ErrOrStderr()
	if _, ok := stderr.(*os.File); !ok {
		stderr = &lockedWriter{w: stderr}
	}
	attended := !c.f.yes && !c.f.plan
	if attended && !c.deps.terminal() {
		return refusef("envmgr secrets install needs a terminal on stdin and stderr (it asks first, and sudo and the package managers may ask too); use --plan to see the plan, or --yes to run unattended. Nothing was run")
	}

	base := cmd.Context()
	if base == nil {
		base = gocontext.Background()
	}
	ctx, cancel := gocontext.WithCancel(base)
	defer cancel()
	exit := c.deps.exit
	if exit == nil {
		exit = os.Exit
	}
	sig := startSignals(c.deps.signals, cancel, stderr, exit)
	defer sig.stop()

	svc := c.deps.service()
	res, err := gopassinstall.PrepareDetailed(ctx, svc, c.options(c.f.allowElevated))
	if res != nil {
		defer res.Close()
	}
	if errors.Is(err, install.ErrPlanChanged) && res != nil {
		_ = writePlan(stderr, res)
		return prepareErr(err)
	}
	if err != nil {
		return prepareErr(err)
	}
	if err := writePlan(stderr, res); err != nil {
		return exitcode.New(exitcode.Failed, err)
	}
	p := res.Prepared
	if c.f.plan {
		fmt.Fprintf(stderr, "Plan id: %s\n(run it unchanged with: %s --expect-plan %s)\n", p.ID(), retryText(c.f), p.ID())
		return nil
	}

	// An elevated Windows terminal: winget and scoop run only after their own
	// question (never asked under --yes or --expect-plan: they need the flag).
	if refused := p.AdminRefused(); len(refused) > 0 && attended && c.f.expectPlan == "" && !c.f.allowElevated {
		yes, err := c.ask(ctx, stderr, fmt.Sprintf("This terminal is elevated: %s would run as administrator, found through PATH or in a folder you can write. Check and install them as administrator?", strings.Join(refused, ", ")))
		if err != nil {
			return err
		}
		if yes {
			_ = res.Close()
			res, err = gopassinstall.PrepareDetailed(ctx, svc, c.options(true))
			if res != nil {
				defer res.Close()
			}
			if err != nil {
				return prepareErr(err)
			}
			if err := writePlan(stderr, res); err != nil {
				return exitcode.New(exitcode.Failed, err)
			}
			p = res.Prepared
		}
	}

	if !p.Runnable() {
		rep := res.FixReport(install.Report{Items: p.Items()})
		_ = rep.WriteSummary(stderr)
		return done(offPathCode(stderr, res.OffPath(), rep.ExitCode()))
	}
	if attended && c.f.expectPlan == "" {
		yes, err := c.ask(ctx, stderr, "Run these commands?")
		if err != nil {
			return err
		}
		if !yes {
			fmt.Fprintln(stderr, "Nothing was installed.")
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintln(stderr, "Interrupted; nothing was installed.")
		return done(exitcode.Interrupted)
	}

	t := install.Terminal{Out: stderr, Err: stderr, Hold: sig.hold}
	if !c.f.yes {
		t.In = c.deps.stdin()
	}
	rep := res.Run(ctx, t)
	_ = rep.WriteSummary(stderr)
	after := res.After(base, rep)
	for _, l := range after.Lines {
		fmt.Fprintln(stderr, l)
	}
	off := ""
	if res.OffPathAfter(after) {
		off = res.OffPath()
	}
	return done(offPathCode(stderr, off, rep.ExitCode()))
}

// offPathCode prints the off-PATH text (gopass installed by a manager but
// not found on this PATH) and turns a finished run's 0 into 3: gopass is
// not usable here yet. Other codes (1 failed, 3, 130) are kept. off "" changes
// nothing.
func offPathCode(w io.Writer, off string, code int) int {
	if off == "" {
		return code
	}
	fmt.Fprintf(w, "%s: %s\n", off, gopassinstall.StatusCommand)
	if code == exitcode.OK {
		return exitcode.NeedsPerson
	}
	return code
}

// ask discards typed-ahead input and asks (default no). A cancel is 130,
// input that could not be discarded is a refusal (2).
func (c *commandDefinition) ask(ctx gocontext.Context, w io.Writer, question string) (bool, error) {
	if err := c.deps.discard(w); err != nil {
		return false, refusef("%s; the question was not asked and nothing was installed", prompt.Printable(err.Error()))
	}
	yes, err := c.deps.confirm(ctx, w, question)
	switch {
	case ctx.Err() != nil:
		fmt.Fprintln(w, "Interrupted; nothing was installed.")
		return false, done(exitcode.Interrupted)
	case errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		return false, nil
	case err != nil:
		return false, exitcode.New(exitcode.Failed, errors.New(prompt.Printable(err.Error())))
	}
	return yes, nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// writePlan writes the whole plan to stderr.
func writePlan(w io.Writer, r *gopassinstall.Result) error {
	_, err := io.WriteString(w, strings.Join(r.Lines(), "\n")+"\n")
	return err
}

// retryText is the command with the flags that change the plan id.
func retryText(f flags) string {
	cmd := "envmgr secrets install"
	if f.yes {
		cmd += " --yes"
	}
	if f.noGPG {
		cmd += " --no-gpg"
	}
	if f.via != "" {
		cmd += " --via " + prompt.Printable(f.via)
	}
	if f.acceptAgreements {
		cmd += " --accept-agreements"
	}
	if f.acceptRepoKeys {
		cmd += " --accept-repo-keys"
	}
	if f.allowElevated {
		cmd += " --allow-elevated"
	}
	return cmd
}
