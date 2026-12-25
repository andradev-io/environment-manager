package show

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
	reveal        bool
	section       string
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	if err := profile.CheckSection(c.section); err != nil {
		return err
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	p, err := store.Get(args[0])
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("profile %q not found", args[0])
	}
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	if p.Source != nil {
		fmt.Fprintf(stderr, "envmgr: profile %q pulls variables from %s (%s/%s); showing only its local overrides (the remote values are fetched by \"use\" / \"run\")\n", p.Name, p.Source.Server, p.Source.App, p.Source.Env)
	}
	if p.RemoteWritten {
		fmt.Fprintf(stderr, "envmgr: profile %q was written from another machine (by a parent, or pulled from a child); review its values before adding a secret reference (\"envmgr secrets ref\" needs --accept-parent-values)\n", p.Name)
	}
	hasVars := len(p.Vars)+len(p.Secrets) > 0
	switch c.section {
	case profile.SectionVars:
		if !hasVars {
			fmt.Fprintf(stderr, "envmgr: profile %q has no variables\n", p.Name)
		}
	case profile.SectionHosts:
		if len(p.Hosts) == 0 {
			fmt.Fprintf(stderr, "envmgr: profile %q has no hosts entries\n", p.Name)
		}
	default:
		if !hasVars && len(p.Hosts) == 0 {
			fmt.Fprintf(stderr, "envmgr: profile %q has no variables and no hosts entries\n", p.Name)
		} else if !hasVars {
			fmt.Fprintf(stderr, "envmgr: profile %q has no variables\n", p.Name)
		}
	}
	return profile.Write(cmd.OutOrStdout(), p, c.reveal, c.section)
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "show <name>",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Show a profile's variables (masked unless --reveal) and hosts entries",
		Long: `Show a profile: its variables as NAME=value lines, sorted by name, and its
hosts entries as "IP NAME... [# comment]" lines. Values are masked because
profiles often hold secrets; pass --reveal to print them. Hosts entries are not
secret and are always shown.

Secret references are listed among the variables as "NAME -> gopass <path>"
(plus "field <name>"). show never reads them, also with --reveal: to see a
secret, use "gopass show <path>".

A profile written from another machine (by a parent, or pulled from a child
with "envmgr parent pull") gets a note on stderr: its values were chosen
there, and "envmgr secrets ref" refuses it until --accept-parent-values.

When the profile has hosts entries, "# variables" and "# hosts" headers
separate the parts; --section vars|hosts prints only one part, without header.`,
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
	c.cmd.Flags().BoolVar(&c.reveal, "reveal", false, "print the literal values instead of masking them (secret references are never read)")
	c.cmd.Flags().StringVar(&c.section, "section", "", "print only one part: vars or hosts")
	_ = c.cmd.RegisterFlagCompletionFunc("section", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return []string{profile.SectionVars, profile.SectionHosts}, cobra.ShellCompDirectiveNoFileComp
	})
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
