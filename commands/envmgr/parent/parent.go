// Package parent implements `envmgr parent`: the hub that issues join codes
// and controls the profiles of enrolled child machines.
package parent

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/helpers"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr parent"})
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "parent",
		Short: "Control the profiles of child machines that joined this machine",
		Long: `This machine acts as the parent (hub). Children dial in; they expose no port.

  envmgr parent serve                      run the hub (keep it running)
  envmgr parent invite --name laptop       print a single-use, expiring join command for a child
  envmgr parent agents                     list enrolled children (online or not)
  envmgr parent show laptop dev            operate on a child's profiles
  envmgr parent hosts laptop list          edit a child's hosts file (needs invite --allow-hosts)
  envmgr parent revoke laptop              cut a child off immediately

Only profile operations exist, plus edits of the child's hosts-file managed block
when the child was invited with --allow-hosts; nothing can be executed on a child.`,
		Run: c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	for _, sub := range []func(*context.EnvContext, *cobra.Command) *cobra.Command{
		createServeCommand,
		createInviteCommand,
		createInvitesCommand,
		createCancelCommand,
		createAgentsCommand,
		createRevokeCommand,
		createProfilesCommand,
		createShowCommand,
		createPushCommand,
		createPullCommand,
		createSetCommand,
		createUnsetCommand,
		createDeleteCommand,
		createHostsCommand,
		createInventoryCommand,
		createServiceCommand,
		createAdminCommand,
		createTokenCommand,
		createWebhookCommand,
	} {
		command := sub(c.context, c.cmd)
		if command == nil {
			continue
		}
		// Leaves made by newLeaf and groups made by newGroup attach themselves.
		// A command built by hand and only returned would be unreachable, so
		// attach whatever still has no parent (a safety net for a future one).
		if !command.HasParent() {
			helpers.CobraHelper.AddCommandToParent(command, c.cmd)
		}
		// Cobra never checks the arguments of a command that cannot run, so a
		// hand-built group would answer a typo with its help and exit 0.
		if command.HasSubCommands() && !command.Runnable() {
			command.SilenceUsage = true
			command.RunE = runGroup
		}
	}
	addCompletions(c.cmd)
}

func (c *commandDefinition) defineFlags() {
}

// CreateCommand builds `envmgr parent` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}

// newLeaf builds a subcommand with shared settings (exact args, no usage on errors).
func newLeaf(parent *cobra.Command, use, short string, nargs int, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
	command := &cobra.Command{
		Use:          use,
		Short:        short,
		Args:         cobra.ExactArgs(nargs),
		SilenceUsage: true,
		RunE:         run,
	}
	// Without this a shell offers file names; a command that takes a name
	// sets its own (complete.go).
	command.ValidArgsFunction = cobra.NoFileCompletions
	helpers.CobraHelper.AddCommandToParent(command, parent)
	return command
}

// newGroup builds a command that only holds subcommands and attaches it to parent.
func newGroup(parent *cobra.Command, use, short string) *cobra.Command {
	command := &cobra.Command{
		Use:          use,
		Short:        short,
		SilenceUsage: true,
		RunE:         runGroup,
	}
	helpers.CobraHelper.AddCommandToParent(command, parent)
	return command
}

// runGroup is what a command that only holds subcommands runs: its help, or an
// error for a misspelled subcommand, so a script cannot take
// `parent token revok ci` for a revocation. A group must be runnable at all for
// the root command's own check of unknown subcommands to reach it (cobra skips
// the argument check of a command that cannot run); this one also covers the
// group when it is built without the root, as in this package's tests.
func runGroup(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown command %q for %q; run '%s --help' for usage", args[0], cmd.CommandPath(), cmd.CommandPath())
	}
	return cmd.Help()
}

func hubState() (*agent.HubState, error) {
	dir, err := agent.ParentDir()
	if err != nil {
		return nil, err
	}
	return agent.NewHubState(dir), nil
}

func adminClient() (*agent.AdminClient, error) {
	dir, err := agent.ParentDir()
	if err != nil {
		return nil, err
	}
	return agent.NewAdminClient(dir)
}

// relay runs one job on a child through the running hub.
func relay(child string, job agent.Job) (agent.Result, error) {
	a, err := adminClient()
	if err != nil {
		return agent.Result{}, err
	}
	res, err := a.Relay(child, job)
	if err != nil {
		return res, fmt.Errorf("%s: %w", child, err)
	}
	if !res.OK {
		// The child is untrusted: its error text must not drive the terminal.
		return res, fmt.Errorf("%s: %s", child, safeLine(res.Error))
	}
	return res, nil
}

var errNoProfile = errors.New("child returned no profile")
