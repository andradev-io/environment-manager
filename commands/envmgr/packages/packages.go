// Package packages implements `envmgr packages`: plan, search, check and
// adopt, and the hidden catalog build and validate (phase 4 plan, sections
// 2 and 7), and attaches `install` (phase 5), which lives in installcmd.
//
// The commands of this package run no package manager and install nothing:
// they read files and report. The one write is `adopt`, after a person
// confirmed, and `catalog build -o`. Only installcmd reaches the install
// engine; no file here but packages.go (which attaches it) refers to it, and
// a test checks that.
//
// Reports go to stdout; warnings, the adopt review and its question to
// stderr. No command prints code for a shell to evaluate. Exit codes: 0
// done, 1 an invalid file or catalog, an unknown group or package name, 2
// refused before doing anything (bad flags or arguments, adopt without a
// terminal); install adds 3 and 130 (installcmd). Ctrl-C ends these
// commands the usual way; adopt writes only in its final rename, so an
// interrupted adopt changes nothing.
package packages

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/andradev-io/environment-manager/commands/envmgr/packages/installcmd"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// deps is what the commands take from the machine; tests replace it.
type deps struct {
	// service returns the package service (cleaned environment, envmgr
	// home).
	service func() (*ipkg.Service, error)
	// terminal reports whether stdin and stderr are both terminals (adopt).
	terminal func() bool
	// discard throws away input typed ahead of the question (what the
	// terminal queued and the reader kept), saying so on w; called right
	// before confirm. An error matches prompt.ErrStaleInput.
	discard func(w io.Writer) error
	// confirm asks a yes/no question on w (default no).
	confirm func(ctx gocontext.Context, w io.Writer, question string) (bool, error)
	// install is what `packages install` takes from the machine (zero: the
	// real one); tests give it a fake service and engine host.
	install installcmd.Seams
}

// discardedNote is printed when typed-ahead input was thrown away.
const discardedNote = "  (what was typed before this question was discarded; answer now)"

func defaultDeps() deps {
	// One reader of stdin for discard and confirm, made only when adopt
	// asks (no other command reads stdin).
	var once sync.Once
	var in *prompt.Reader
	reader := func() *prompt.Reader {
		once.Do(func() { in = prompt.NewReader(os.Stdin) })
		return in
	}
	return deps{
		service: func() (*ipkg.Service, error) {
			return &ipkg.Service{Environ: os.Environ()}, nil
		},
		terminal: func() bool { return prompt.IsTerminal(os.Stdin) && prompt.IsTerminal(os.Stderr) },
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
	}
}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	deps          deps
}

// CreateCommand builds `envmgr packages` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	return newCommand(context, parentCommand, defaultDeps())
}

func newCommand(context *context.EnvContext, parentCommand *cobra.Command, d deps) *cobra.Command {
	c := &commandDefinition{context: context, parentCommand: parentCommand, deps: d}
	return c.createCommandDefinition()
}

const long = `Plan and install packages with this machine's own package managers,
from your package file (.envmgr.packages.yaml in your dotfiles repository
or in the envmgr home) and envmgr's catalog. Only install runs package
managers (it shows every command and asks first, unless --yes); plan, search,
check and adopt only read files and report.

  envmgr packages install --group base     # install (shows the plan, asks)
  envmgr packages plan                     # every group of your package file
  envmgr packages plan --group base        # one group
  envmgr packages plan git ripgrep         # catalog names, no file needed
  envmgr packages plan --target linux/amd64:ubuntu:26.04   # simulate a machine
  envmgr packages search <text>            # look a package up in the catalog
  envmgr packages check [--public]         # validate the package file
  envmgr packages adopt                    # make a copied setup your own (asks)

In plan, "present" means only that one of the package's programs was found
on PATH; plan does not ask the package managers (install does).

Exit codes: 0 done, 1 invalid file or catalog, unknown group or package
name, 2 bad flags or arguments (or adopt without a terminal); install also
uses 3 (something needs you) and 130 (interrupted): see its help.`

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:           "packages",
		Short:         "Plan and install packages from your package file and envmgr's catalog",
		Long:          long,
		Args:          refusedArgs(cobra.NoArgs),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr packages"})
			return nil
		},
	}
	// Children inherit this: every flag error of a packages command is a
	// refusal (exit 2).
	command.SetFlagErrorFunc(flagError)
	c.cmd = command
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	c.planCommand()
	c.searchCommand()
	c.checkCommand()
	c.adoptCommand()
	c.catalogCommand()
	// The one subcommand that installs; it lives in its own package.
	installcmd.Attach(c.cmd, c.deps.install)
}

// leaf builds a subcommand with the package conventions: errors are
// returned to main (which prints them), usage is not printed on error, and
// argument errors are refusals.
func leaf(parent *cobra.Command, use, short, long string, args cobra.PositionalArgs, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
	command := &cobra.Command{
		Use: use, Short: short, Long: long,
		Args:          refusedArgs(args),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          run,
	}
	helpers.CobraHelper.AddCommandToParent(command, parent)
	return command
}

// flagError turns a cobra flag error into exit code 2.
func flagError(cmd *cobra.Command, err error) error {
	hint := ""
	if cmd.Name() == "adopt" {
		hint = "; adopt has no --yes or any other way around its question: a person reads the file and answers"
	}
	return exitcode.New(exitcode.Refused, fmt.Errorf("%s%s (see %s --help)", printable(err.Error()), hint, cmd.CommandPath()))
}

// refusedArgs turns an argument error into exit code 2.
func refusedArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return exitcode.New(exitcode.Refused, fmt.Errorf("%s (see %s --help)", printable(err.Error()), cmd.CommandPath()))
		}
		return nil
	}
}

// refusef is a refusal before doing anything: exit code 2.
func refusef(format string, a ...any) error {
	return exitcode.New(exitcode.Refused, fmt.Errorf(format, a...))
}

// failed is an ordinary failure (exit 1). Every error that reaches main
// from these commands passes through here or refusef, so its text is safe
// for a terminal: library errors are already safe, and printable escapes
// anything that is not.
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

// printable escapes control, format and bidi characters (prompt.Printable).
func printable(s string) string { return prompt.Printable(s) }

// printableMultiline is printable per line: the line breaks of a multi-line
// message (catalog validation lists one problem per line) are kept.
func printableMultiline(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prompt.Printable(l)
	}
	return strings.Join(lines, "\n")
}

// noFile is the error for "no package file": what was looked at, and a
// starter example.
func noFile(err error) error {
	var b strings.Builder
	b.WriteString(printable(err.Error()))
	b.WriteString("\n\nCreate " + pkgfile.FileName + " in your dotfiles repository or in the envmgr home, for example:\n\n")
	b.WriteString(pkgfile.StarterExample)
	b.WriteString("\nor plan catalog packages by name: envmgr packages plan git ripgrep")
	return exitcode.New(exitcode.Failed, errors.New(b.String()))
}

func ctxOf(cmd *cobra.Command) gocontext.Context {
	if x := cmd.Context(); x != nil {
		return x
	}
	return gocontext.Background()
}

// checkValueFlags refuses a value flag given with an empty value: a mistake,
// not "use the default".
func checkValueFlags(cmd *cobra.Command, names ...string) error {
	for _, n := range names {
		f := cmd.Flags().Lookup(n)
		if f != nil && f.Changed && strings.TrimSpace(f.Value.String()) == "" {
			return refusef("--%s needs a value", n)
		}
	}
	return nil
}

// warn writes warnings to stderr.
func warn(w io.Writer, list []string) {
	for _, s := range list {
		fmt.Fprintln(w, "warning: "+printable(s))
	}
}
