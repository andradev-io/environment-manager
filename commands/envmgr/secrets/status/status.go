// Package status implements `envmgr secrets status`: is gopass usable, and
// how many secret references do the profiles hold. It never decrypts and
// never prompts.
package status

import (
	"errors"
	"fmt"
	"io"

	"github.com/andradev-io/environment-manager/commands/envmgr/secrets/internal/out"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	envcontext "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *envcontext.EnvContext
	parentCommand *cobra.Command
	// env is where gopass comes from (the zero value: the real gopass in the
	// clean environment).
	env secretcheck.Env
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	stderr := cmd.ErrOrStderr()
	s := secretcheck.Status(cmd.Context(), c.env)
	out.Status(stderr, s)
	storeErr := reportReferences(stderr)
	switch {
	case s.State != secretcheck.Ready:
		return fmt.Errorf("gopass is not ready (%s)", s.State)
	case storeErr != nil:
		return errors.New("the profiles could not be listed")
	}
	return nil
}

// reportReferences counts the references and the profiles that cannot be
// read. It runs no gopass.
func reportReferences(w io.Writer) error {
	store, err := profile.NewStore()
	if err != nil {
		out.Line(w, "references: unknown, the profile store cannot be opened: %s", out.Err(err))
		return err
	}
	refs, problems, err := secretcheck.References(store)
	if err != nil {
		out.Line(w, "references: unknown: %s", out.Err(err))
		return err
	}
	profiles := map[string]bool{}
	for _, r := range refs {
		profiles[r.Profile] = true
	}
	line := "references: " + out.Plural(len(refs), "reference")
	if len(refs) > 0 {
		line += " in " + out.Plural(len(profiles), "profile")
	}
	out.Line(w, "%s", line)
	if len(problems) > 0 {
		out.Line(w, "%s cannot be read; see \"envmgr secrets check\"", out.Plural(len(problems), "profile"))
	}
	return nil
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "status",
		Short: "Show whether gopass is ready and how many secret references the profiles hold",
		Long: `Show the gopass that would be used (path and version), the state of its store
and its number of secrets, and how many secret references the profiles hold
and how many profiles cannot be read. Nothing is decrypted and gopass never
prompts ("gopass --version" and "gopass ls --flat" only). gopass is looked up
in the environment without the active profile, so a profile cannot choose it.

Everything is written to stderr; stdout stays empty. Exit code 0 when gopass
is ready, 1 otherwise (not installed, too old, an unrelated program, no
store, or the check failed or timed out) or when the profiles cannot be
listed. Use "envmgr secrets check" to check each reference.

  envmgr secrets status`,
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

// CreateCommand builds `envmgr secrets status` and attaches it to
// parentCommand.
func CreateCommand(context *envcontext.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
