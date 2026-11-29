package set

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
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
	name, key, value := args[0], args[1], args[2]
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q (letters, digits, '_', '.', '-'; must start with a letter or digit)", name)
	}
	if !profile.ValidVar(key) {
		return fmt.Errorf("invalid variable name %q (letters, digits and '_'; must not start with a digit)", key)
	}
	if shell.Reserved(key) {
		return fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", key)
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	replaced, err := setLiteral(store, name, key, value)
	if err != nil {
		return err
	}
	for _, r := range replaced {
		reportReplaced(cmd.ErrOrStderr(), name, key, r)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: set %s in profile %q\n", key, name)
	if os.Getenv(shell.EnvProfile) == name {
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: profile %q is active; run \"envmgr use %s\" again to apply\n", name, name)
	}
	return nil
}

// replacedRef is a secret reference removed by set.
type replacedRef struct {
	name string
	ref  profile.SecretRef
}

func reportReplaced(w io.Writer, profileName, key string, r replacedRef) {
	if r.name == key {
		fmt.Fprintf(w, "envmgr: %s in profile %q was a reference to %s; replaced it with the literal value\n", key, profileName, r.ref.Describe())
		return
	}
	fmt.Fprintf(w, "envmgr: removed the reference %s (to %s) from profile %q; the literal %s replaces it (names differing only by case are one variable)\n", r.name, r.ref.Describe(), profileName, key)
}

// setLiteral sets key and returns the secret references it replaced (the
// same name in any case), read under the same lock as the write.
func setLiteral(store *profile.Store, name, key, value string) ([]replacedRef, error) {
	var replaced []replacedRef
	err := store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		if err != nil && !errors.Is(err, profile.ErrNotFound) {
			return err
		}
		_, refs := p.SameVariable(key)
		for _, k := range refs {
			replaced = append(replaced, replacedRef{name: k, ref: p.Secrets[k]})
		}
		return l.SetVar(name, key, value)
	})
	return replaced, err
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "set <profile> <VAR> <value>",
		Short: "Set a variable in a profile (creates the profile if missing)",
		Long: `Set the variable VAR to value in a profile, creating the profile when it does
not exist. Profiles are stored as JSON files (mode 0600) under $ENVMGR_HOME
(default: <user config dir>/envmgr).

Variable names must match [A-Za-z_][A-Za-z0-9_]* and must not start with the
reserved ENVMGR_ prefix. A value starting with "-" is accepted as is.

To take a value from gopass instead of storing it in the profile, use
"envmgr secrets ref <profile> <VAR> <path>". Setting a literal over a secret
reference replaces the reference (and says so), also when the names differ
only by case.`,
		Args:          cobra.ExactArgs(3),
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
	// Everything after the profile name is positional, so values like "-x" work.
	c.cmd.Flags().SetInterspersed(false)
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
