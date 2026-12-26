// Package shellcmd implements "envmgr shell": an interactive child shell with
// a profile. The work on the environment and the startup files is in
// internal/subshell.
package shellcmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/internal/subshell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// Tests replace these.
var (
	// exit terminates envmgr with the child's exit code.
	exit = os.Exit
	// stdinMode decides whether gopass may prompt.
	stdinMode = resolve.TerminalMode
	// choose picks the shell for a --shell value.
	choose = func(flag string) (subshell.Choice, error) { return subshell.Host().Choose(flag) }
	// start runs the child and waits for it.
	start = (*exec.Cmd).Run
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	shellName     string
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	// The shell first: without one, no secret is read.
	choice, err := choose(c.shellName)
	if err != nil {
		var unsupported *subshell.UnsupportedError
		if errors.As(err, &unsupported) {
			unsupported.Profile = name
		}
		return err
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	p, err := store.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("profile %q not found", name)
	}
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	resolver := resolve.ForStore(store, stderr).Prompting(stdinMode, cmd.InOrStdin(), stderr)
	if p, err = resolver.Resolve(cmd.Context(), p); err != nil {
		return resolve.WithTerminalHint(err, "envmgr shell "+name)
	}
	ops, err := shell.UseOps(shell.OSLookup, p)
	if err != nil {
		return fmt.Errorf("profile %q: %w", name, err)
	}
	child, err := subshell.Prepare(choice, os.Environ(), ops)
	if err != nil {
		return fmt.Errorf("profile %q: %w", name, err)
	}
	announce(stderr, p, choice)
	code, err := run(cmd, child)
	if err != nil {
		return fmt.Errorf("start %s: %w", choice.Path, err)
	}
	if code != 0 {
		exit(code)
	}
	return nil
}

func announce(w io.Writer, p profile.Profile, choice subshell.Choice) {
	if n := len(p.Hosts); n > 0 {
		fmt.Fprintf(w, "envmgr: the hosts of profile %q (%s) are not applied: they are machine-wide; apply them with: envmgr hosts apply %s\n", p.Name, count(n, "entry", "entries"), p.Name)
	}
	fmt.Fprintf(w, "envmgr: shell with profile %q (%s): starting %s; \"exit\" returns\n", p.Name, count(len(p.Vars), "variable", "variables"), program(choice.Path))
}

// program names the shell at path, without its folder or ".exe".
func program(path string) string {
	base := path[strings.LastIndexAny(path, `\/`)+1:]
	if ext := filepath.Ext(base); strings.EqualFold(ext, ".exe") {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// run starts the shell, waits and returns its exit code. The temporary startup
// folder is gone when it returns.
func run(cmd *cobra.Command, child subshell.Child) (int, error) {
	defer child.Cleanup()
	// The terminal sends Ctrl+C and Ctrl+\ to envmgr too; they are the
	// shell's to handle. Notify, not Ignore: the child would inherit ignored
	// signals.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGQUIT)
	defer signal.Stop(sig)

	proc := exec.Command(child.Path, child.Args...)
	proc.Env = child.Env
	proc.Stdin = cmd.InOrStdin()
	proc.Stdout = cmd.OutOrStdout()
	proc.Stderr = cmd.ErrOrStderr()
	err := start(proc)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			return code, nil
		}
		return 1, nil
	}
	return 0, err
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "shell <profile>",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Start a new shell with a profile",
		Long: `Start your shell inside this terminal, with your normal startup files plus one
profile. "exit" returns to the shell you came from, which is not changed;
neither is any other terminal. envmgr exits with the shell's exit code.

  envmgr shell dev
  envmgr shell dev --shell zsh

The profile is set again after the startup files, so it wins over a file that
exports the same variable; "envmgr deactivate" inside gives the variable the
value it had before the profile. The new shell is pinned to the profile: the prompt
hook leaves it alone, and "envmgr deactivate" works inside it as usual.

Without --shell: on Linux and macOS the shell in $SHELL (bash, zsh or fish);
on Windows the shell you run envmgr from, else pwsh, else Windows PowerShell.

Secret references ("envmgr secrets ref") are read from gopass first (it may
ask for a passphrase when stdin is a terminal). If any value cannot be read,
no shell is started. No value is written to disk, so cmd works too.

Hosts entries are machine-wide and never applied here; use
"envmgr hosts apply <profile>".`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().StringVar(&c.shellName, "shell", "", "shell to start: bash, zsh, fish, powershell, pwsh or cmd (default: your shell)")
	_ = c.cmd.RegisterFlagCompletionFunc("shell", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return shell.Names, cobra.ShellCompDirectiveNoFileComp
	})
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
