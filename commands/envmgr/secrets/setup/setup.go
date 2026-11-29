// Package setup implements `envmgr secrets setup`: hand the terminal to
// gopass's own `gopass setup` or `gopass clone <url>` when gopass has no
// store yet. envmgr passes no secret, never touches keys and never copies or
// uploads a private key.
package setup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"

	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/internal/out"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
	envcontext "github.com/andradev-io/environment-manager/types/context"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *envcontext.EnvContext
	parentCommand *cobra.Command
	cloneURL      string
	// env is where gopass comes from (the zero value: the real gopass in the
	// clean environment).
	env secretcheck.Env
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	clone := cmd.Flags().Changed("clone")
	if clone && c.cloneURL == "" {
		return fmt.Errorf("--clone was given an empty URL: %w", secrets.ErrCloneURL)
	}
	// Builds the command (checks the URL, finds gopass) but starts nothing.
	gopass, err := secrets.SetupCommand(cmd.Context(), c.cloneURL, secrets.Options{Env: shell.CleanEnviron(c.environ())})
	if errors.Is(err, secrets.ErrNotInstalled) {
		out.Line(cmd.ErrOrStderr(), "%s", out.Clean(secretcheck.Hint(secretcheck.StoreStatus{State: secretcheck.NotInstalled})))
		return errors.New("gopass is not installed; nothing was run")
	}
	if err != nil {
		// Never repeats the URL: it may carry credentials.
		return errors.New(out.Err(err))
	}
	stdin, _ := cmd.InOrStdin().(*os.File)
	stderr, _ := cmd.ErrOrStderr().(*os.File)
	if !c.terminal(stdin) || !c.terminal(stderr) {
		return errors.New("envmgr secrets setup needs a terminal on stdin and stderr (gopass asks its questions there); run it in an interactive terminal")
	}
	s := secretcheck.Status(cmd.Context(), c.env)
	switch s.State {
	case secretcheck.NoStore:
	case secretcheck.Ready:
		return errors.New("gopass already has a store; manage it with gopass")
	default:
		out.Status(stderr, s)
		return fmt.Errorf("gopass is not ready (%s); nothing was run", s.State)
	}
	return run(gopass, stdin, stderr, clone)
}

func (c *commandDefinition) terminal(f *os.File) bool {
	if f == nil {
		return false
	}
	return isTerminal(f)
}

// isTerminal tells whether f is a terminal (tests replace it).
var isTerminal = func(f *os.File) bool {
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

func (c *commandDefinition) environ() []string {
	if c.env.Environ != nil {
		return c.env.Environ
	}
	return os.Environ()
}

// run attaches gopass to the terminal: stdin, and stderr for both of its
// outputs, so nothing reaches envmgr's stdout (which a shell may evaluate).
// Ctrl-C goes to gopass, which is in the same terminal; envmgr waits for it
// to end instead of exiting under it.
func run(gopass *exec.Cmd, stdin, stderr *os.File, clone bool) error {
	name := "gopass setup"
	if clone {
		name = "gopass clone" // the URL is never echoed
	}
	gopass.Stdin, gopass.Stdout, gopass.Stderr = stdin, stderr, stderr
	out.Line(stderr, "running %s; envmgr does not copy or upload your private key: bring it yourself as described by gopass", name)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	err := gopass.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return fmt.Errorf("%s ended with exit code %d", name, exit.ExitCode())
	case err != nil:
		return fmt.Errorf("%s could not be run: %s", name, out.Err(err))
	}
	out.Line(stderr, "%s finished; check the result with \"envmgr secrets status\"", name)
	return nil
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "setup [--clone <url>]",
		Short: "Run gopass's own setup (or clone) when gopass has no store yet",
		Long: `Hand the terminal to gopass to create a password store: "gopass setup", or
"gopass clone <url>" with --clone to use an existing store. gopass asks its
own questions; envmgr passes no secret and never copies or uploads your
private key (bring it yourself as described by gopass). The clone URL is
never printed or stored by envmgr; it is visible in gopass's process
arguments, as with plain gopass.

Refused when stdin or stderr is not a terminal, when gopass already has a
store ("manage it with gopass"), when gopass is missing, too old or not
answering, and for a clone URL that is empty or only white space, starts or
ends with white space, starts with "-", holds control or invisible
characters, uses a git remote helper ("<name>::", such as ext::), or holds
white space inside (plain spaces only in a local path: absolute, or starting
with ./ or ../, or .\ or ..\ on Windows; encode spaces in a URL as %20).
gopass is looked up in the environment without the active profile.
gopass's output goes to stderr; stdout stays empty. Exit code 0 when gopass
finished successfully, 1 otherwise.

  envmgr secrets setup
  envmgr secrets setup --clone git@example.com:me/pass.git`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().StringVar(&c.cloneURL, "clone", "", "clone an existing store from this URL (\"gopass clone <url>\") instead of creating one")
}

// CreateCommand builds `envmgr secrets setup` and attaches it to
// parentCommand.
func CreateCommand(context *envcontext.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
