package envmgr

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/andradev-io/environment-manager/commands/envmgr/agent"
	"github.com/andradev-io/environment-manager/commands/envmgr/config"
	"github.com/andradev-io/environment-manager/commands/envmgr/current"
	"github.com/andradev-io/environment-manager/commands/envmgr/deactivate"
	"github.com/andradev-io/environment-manager/commands/envmgr/dotfiles"
	"github.com/andradev-io/environment-manager/commands/envmgr/follow"
	"github.com/andradev-io/environment-manager/commands/envmgr/hook"
	"github.com/andradev-io/environment-manager/commands/envmgr/hosts"
	"github.com/andradev-io/environment-manager/commands/envmgr/integration"
	"github.com/andradev-io/environment-manager/commands/envmgr/join"
	"github.com/andradev-io/environment-manager/commands/envmgr/list"
	mcpcmd "github.com/andradev-io/environment-manager/commands/envmgr/mcp"
	packagescmd "github.com/andradev-io/environment-manager/commands/envmgr/packages"
	"github.com/andradev-io/environment-manager/commands/envmgr/parent"
	"github.com/andradev-io/environment-manager/commands/envmgr/profile"
	promptcmd "github.com/andradev-io/environment-manager/commands/envmgr/prompt"
	"github.com/andradev-io/environment-manager/commands/envmgr/refresh"
	"github.com/andradev-io/environment-manager/commands/envmgr/run"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets"
	selectcmd "github.com/andradev-io/environment-manager/commands/envmgr/selectcmd"
	"github.com/andradev-io/environment-manager/commands/envmgr/selected"
	"github.com/andradev-io/environment-manager/commands/envmgr/set"
	setupcmd "github.com/andradev-io/environment-manager/commands/envmgr/setup"
	"github.com/andradev-io/environment-manager/commands/envmgr/shellcmd"
	synccmd "github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/commands/envmgr/tray"
	"github.com/andradev-io/environment-manager/commands/envmgr/tui"
	"github.com/andradev-io/environment-manager/commands/envmgr/unset"
	"github.com/andradev-io/environment-manager/commands/envmgr/update"
	"github.com/andradev-io/environment-manager/commands/envmgr/use"
	"github.com/andradev-io/environment-manager/commands/envmgr/version"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd *cobra.Command
	//information *context.DotfilesInformationContext
	context *context.EnvContext
}

func (c *commandDefinition) createCompletitionCommand() *cobra.Command {
	var output string
	command := &cobra.Command{
		Use:                   "completion [bash|zsh|fish|powershell]",
		Short:                 "Generate completion script",
		Long:                  "Prints the completion script on stdout, or writes it to a file with --output (no redirection needed), for example:\n\n  envmgr completion zsh --output ~/.envmgr-completion\n\nand then source that file from your shell's startup file.",
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output != "" {
				return writeCompletionFile(cmd, args[0], output)
			}
			return writeCompletion(cmd, args[0], cmd.OutOrStdout())
		},
	}
	command.Flags().StringVarP(&output, "output", "o", "", "write the script to this file (replaced atomically, mode 0644) instead of stdout")
	return command
}

func writeCompletion(cmd *cobra.Command, shell string, out io.Writer) error {
	switch shell {
	case "bash":
		return cmd.Root().GenBashCompletion(out)
	case "zsh":
		return cmd.Root().GenZshCompletion(out)
	case "fish":
		return cmd.Root().GenFishCompletion(out, true)
	default: // powershell: Args allows nothing else
		return cmd.Root().GenPowerShellCompletionWithDesc(out)
	}
}

// writeCompletionFile writes the script to a temporary file next to path and
// renames it into place, so a shell that is sourcing the file never reads half
// of one. An existing file is replaced, a folder is refused.
func writeCompletionFile(cmd *cobra.Command, shell, path string) error {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a folder; give a file name", path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".envmgr-completion-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // after a successful rename it no longer exists
	if err := writeCompletion(cmd, shell, tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "wrote the %s completion to %s\n", shell, path)
	return nil
}

// unknownCommand refuses arguments to a command that only groups others
// (envmgr itself included): they are a mistyped command.
func unknownCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	// The list of every command would bury the message, and main prints the
	// error, so cobra must not print it too.
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	cmd.SuggestionsMinimumDistance = 2
	if found := cmd.SuggestionsFor(args[0]); args[0] != "" && len(found) > 0 {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(found, "\n\t") + "\n"
	}
	return fmt.Errorf("%s\nRun '%s --help' for usage.", msg, cmd.CommandPath())
}

// refuseUnknownSubcommands gives unknownCommand to every group that has no
// argument check of its own. Without one a typo runs the group, which does
// nothing (envmgr itself, because of TraverseChildren) or prints its help, and
// exits 0.
func refuseUnknownSubcommands(cmd *cobra.Command) {
	if !cmd.HasSubCommands() {
		return
	}
	if cmd.Args == nil {
		cmd.Args = unknownCommand
	}
	for _, sub := range cmd.Commands() {
		refuseUnknownSubcommands(sub)
	}
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {

	command := &cobra.Command{
		Use:              "envmgr",
		Short:            "envmgr manages environment variable profiles per shell session.",
		Long:             `Activate named profiles of environment variables for the current shell session.`,
		TraverseChildren: true,
		// main prints every returned error once, through exitcode.Report, so
		// cobra must not print it too ("Error: ..."). Set on the root, this
		// covers every subcommand; the usage cobra prints on an error is left
		// to each command's SilenceUsage, as before.
		SilenceErrors: true,
		RunE:          c.runCommand,
	}

	c.context = createContext()
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	refuseUnknownSubcommands(command)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	c.cmd.AddCommand(c.createCompletitionCommand())
	use.CreateCommand(c.context, c.cmd)
	deactivate.CreateCommand(c.context, c.cmd)
	list.CreateCommand(c.context, c.cmd)
	current.CreateCommand(c.context, c.cmd)
	set.CreateCommand(c.context, c.cmd)
	unset.CreateCommand(c.context, c.cmd)
	run.CreateCommand(c.context, c.cmd)
	shellcmd.CreateCommand(c.context, c.cmd)
	secrets.CreateCommand(c.context, c.cmd)
	profile.CreateCommand(c.context, c.cmd)
	parent.CreateCommand(c.context, c.cmd)
	join.CreateCommand(c.context, c.cmd)
	agent.CreateCommand(c.context, c.cmd)
	tui.CreateCommand(c.context, c.cmd)
	dotfiles.CreateCommand(c.context, c.cmd)
	config.CreateCommand(c.context, c.cmd)
	update.CreateCommand(c.context, c.cmd)
	version.CreateCommand(c.context, c.cmd)
	hosts.CreateCommand(c.context, c.cmd)
	selectcmd.CreateCommand(c.context, c.cmd)
	selected.CreateCommand(c.context, c.cmd)
	synccmd.CreateCommand(c.context, c.cmd)
	refresh.CreateCommand(c.context, c.cmd)
	follow.CreateCommand(c.context, c.cmd)
	hook.CreateCommand(c.context, c.cmd)
	promptcmd.CreateCommand(c.context, c.cmd)
	integration.CreateCommand(c.context, c.cmd)
	tray.CreateCommand(c.context, c.cmd)
	setupcmd.CreateCommand(c.context, c.cmd)
	packagescmd.CreateCommand(c.context, c.cmd)
	mcpcmd.CreateCommand(c.context, c.cmd)
}

// What a bare "envmgr" runs: the terminal check, the setup offer and the TUI.
// Tests replace them.
var (
	shouldLaunchTUI = tui.ShouldLaunch
	offerSetup      = setupcmd.OfferOnBareRun
	runTUI          = tui.Run
)

// runCommand is a bare "envmgr" (unknownCommand refuses arguments first). An
// error of the wizard or the TUI is returned, never printed here: main prints
// it once and exits with its code (exitcode.Report), as for every command.
func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	if len(args) != 0 {
		return nil
	}
	// In a terminal, a bare "envmgr" opens the TUI (stdout may be captured by
	// eval to activate a profile); otherwise print help.
	if !shouldLaunchTUI() {
		helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr"})
		return nil
	}
	// On a fresh machine, with stdout a terminal too, the setup wizard is
	// offered once (never forced); otherwise nothing changes.
	if ran, err := offerSetup(cmd); ran {
		return quietUsage(cmd, err)
	}
	return quietUsage(cmd, runTUI(cmd, ""))
}

// quietUsage returns err, and when there is one keeps cobra from printing the
// usage after it: a failed wizard or TUI is no usage mistake.
func quietUsage(cmd *cobra.Command, err error) error {
	if err != nil {
		cmd.SilenceUsage = true
	}
	return err
}

func (c *commandDefinition) defineFlags() {
}

func CreateCommand() *cobra.Command {
	c := commandDefinition{}
	return c.createCommandDefinition()
}
