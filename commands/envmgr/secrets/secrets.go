// Package secrets implements `envmgr secrets`: commands about the secret
// references of profiles. envmgr only reads secrets; creating and editing
// them stays with the provider's own tool (gopass).
package secrets

import (
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/check"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/install"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/ref"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/setup"
	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/status"
	"github.com/andradev-io/environment-manager/helpers"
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
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr secrets"})
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "secrets",
		Short: "Point profile variables at gopass secrets and check them (envmgr only reads secrets)",
		Long: `Point profile variables at secrets kept in gopass instead of storing their
values in the profile file. The profile keeps only the reference (a gopass
path); "envmgr use" and "envmgr run" read the value at activation time and
never write it to disk.

envmgr only reads secrets: create and edit them with gopass itself (gopass
insert, gopass edit). Works with gopass 1.17.0 or newer.

  envmgr secrets ref dev API_KEY work/api/dev                  # the password (first line)
  envmgr secrets ref dev DB_USER work/db/dev --field username  # one field
  envmgr profile show dev                                      # lists references, reads nothing
  envmgr unset dev API_KEY                                     # forgets the reference
  envmgr secrets status                                        # is gopass ready (stderr only)
  envmgr secrets check [profile...] [--decrypt]                # are the references there
  envmgr secrets setup [--clone <url>]                         # runs gopass setup / clone
  envmgr secrets install [--plan] [--yes] [--no-gpg]           # installs gopass (asks first)`,
		Args: cobra.NoArgs,
		Run:  c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	ref.CreateCommand(c.context, c.cmd)
	status.CreateCommand(c.context, c.cmd)
	check.CreateCommand(c.context, c.cmd)
	setup.CreateCommand(c.context, c.cmd)
	install.CreateCommand(c.context, c.cmd)
}

func (c *commandDefinition) defineFlags() {
}

// CreateCommand builds `envmgr secrets` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
