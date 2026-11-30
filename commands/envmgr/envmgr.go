package envmgr

import (
	"fmt"
	"os"

	"github.com/andradev-io/environment-manager/commands/envmgr/agent"
	"github.com/andradev-io/environment-manager/commands/envmgr/config"
	"github.com/andradev-io/environment-manager/commands/envmgr/current"
	"github.com/andradev-io/environment-manager/commands/envmgr/deactivate"
	"github.com/andradev-io/environment-manager/commands/envmgr/dotfiles"
	"github.com/andradev-io/environment-manager/commands/envmgr/follow"
	"github.com/andradev-io/environment-manager/commands/envmgr/hook"
	"github.com/andradev-io/environment-manager/commands/envmgr/hosts"
	"github.com/andradev-io/environment-manager/commands/envmgr/join"
	"github.com/andradev-io/environment-manager/commands/envmgr/list"
	packagescmd "github.com/andradev-io/environment-manager/commands/envmgr/packages"
	"github.com/andradev-io/environment-manager/commands/envmgr/parent"
	"github.com/andradev-io/environment-manager/commands/envmgr/profile"
	"github.com/andradev-io/environment-manager/commands/envmgr/run"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets"
	selectcmd "github.com/andradev-io/environment-manager/commands/envmgr/selectcmd"
	"github.com/andradev-io/environment-manager/commands/envmgr/selected"
	"github.com/andradev-io/environment-manager/commands/envmgr/set"
	setupcmd "github.com/andradev-io/environment-manager/commands/envmgr/setup"
	synccmd "github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/commands/envmgr/tray"
	"github.com/andradev-io/environment-manager/commands/envmgr/tui"
	"github.com/andradev-io/environment-manager/commands/envmgr/unset"
	"github.com/andradev-io/environment-manager/commands/envmgr/update"
	"github.com/andradev-io/environment-manager/commands/envmgr/use"
	"github.com/andradev-io/environment-manager/commands/envmgr/version"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/exitcode"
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
	command := &cobra.Command{
		Use:                   "completion [bash|zsh|fish|powershell]",
		Short:                 "Generate completion script",
		Long:                  "To load completions",
		DisableFlagsInUseLine: true,
		ValidArgs:             []string{"bash", "zsh", "fish", "powershell"},
		Args:                  cobra.MatchAll(c.cmd.Args),
		Run: func(cmd *cobra.Command, args []string) {
			switch args[0] {
			case "bash":
				cmd.Root().GenBashCompletion(os.Stdout)
			case "zsh":
				cmd.Root().GenZshCompletion(os.Stdout)
			case "fish":
				cmd.Root().GenFishCompletion(os.Stdout, true)
			case "powershell":
				cmd.Root().GenPowerShellCompletionWithDesc(os.Stdout)
			}
		},
	}
	return command
}
func (c *commandDefinition) createCommandDefinition() *cobra.Command {

	command := &cobra.Command{
		Use:              "envmgr",
		Short:            "envmgr manages environment variable profiles per shell session.",
		Long:             `Activate named profiles of environment variables for the current shell session.`,
		TraverseChildren: true,
		Run:              c.runCommand,
	}

	c.context = createContext()
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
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
	follow.CreateCommand(c.context, c.cmd)
	hook.CreateCommand(c.context, c.cmd)
	tray.CreateCommand(c.context, c.cmd)
	setupcmd.CreateCommand(c.context, c.cmd)
	packagescmd.CreateCommand(c.context, c.cmd)
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) {
	if len(args) == 0 {
		// In a terminal, a bare "envmgr" opens the TUI (stdout may be captured
		// by eval to activate a profile); otherwise print help.
		if tui.ShouldLaunch() {
			// On a fresh machine, with stdout a terminal too, the setup wizard
			// is offered once (never forced); otherwise nothing changes.
			if ran, err := setupcmd.OfferOnBareRun(cmd); ran {
				if err != nil {
					os.Exit(exitcode.Report(cmd.ErrOrStderr(), err))
				}
				return
			}
			if err := tui.Run(cmd, ""); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
				os.Exit(1)
			}
			return
		}
		helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr"})
		return
	}
}

func (c *commandDefinition) defineFlags() {
}

func CreateCommand() *cobra.Command {
	c := commandDefinition{}
	return c.createCommandDefinition()
}
