package unset

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name, key := args[0], args[1]
	if !profile.ValidVar(key) {
		return fmt.Errorf("invalid variable name %q", key)
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	removed, err := unsetVar(store, name, key)
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("profile %q not found", name)
	}
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	switch {
	case removed == "":
		fmt.Fprintf(stderr, "envmgr: %s is not set in profile %q\n", key, name)
	case removed == "reference":
		fmt.Fprintf(stderr, "envmgr: removed the secret reference %s from profile %q (the secret itself is untouched)\n", key, name)
	default:
		fmt.Fprintf(stderr, "envmgr: removed %s from profile %q\n", key, name)
	}
	return nil
}

// unsetVar removes key, a literal or a secret reference, under one lock and
// says which it was: "literal", "reference", or "" when the profile has no
// such variable (nothing is written then).
func unsetVar(store *profile.Store, name, key string) (string, error) {
	removed := ""
	err := store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		if err != nil {
			return err
		}
		_, isLiteral := p.Vars[key]
		_, isReference := p.Secrets[key]
		switch {
		case isReference:
			removed = "reference"
		case isLiteral:
			removed = "literal"
		default:
			return nil
		}
		return l.UnsetVar(name, key)
	})
	return removed, err
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "unset <profile> <VAR>",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Remove a variable or a secret reference from a profile",
		Long: `Remove the variable VAR, a literal or a secret reference, from a profile
(a reference is only forgotten: the secret stays in gopass). The profile itself is kept (use
"envmgr profile delete" to remove it). Does not change the current shell; run
"envmgr use <profile>" again to apply the change to an active profile.`,
		Args:          cobra.ExactArgs(2),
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
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
