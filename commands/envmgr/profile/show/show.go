package show

import (
	"errors"
	"fmt"
	"io"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	remote "github.com/andradev-io/environment-manager/internal/remote"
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
		writeSource(stderr, store.Dir, p)
	}
	switch {
	case p.RemoteWritten && p.Source != nil && p.SourceFromParent:
		fmt.Fprintf(stderr, "envmgr: not accepted: run `envmgr config accept %s`\n", p.Name)
	case p.RemoteWritten:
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

// parentLabel is the label of the parent this machine is bound to (false
// when there is none); tests replace it.
var parentLabel = func() (string, bool) {
	dir, err := remote.AgentDir()
	if err != nil {
		return "", false
	}
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return "", false
	}
	return b.Parent, true
}

// writeSource prints the source line, the key state and what the remote
// values are. The server appears only in the source line (through
// prompt.Printable), never inside a command.
func writeSource(w io.Writer, home string, p profile.Profile) {
	src := *p.Source
	by := ""
	if p.SourceFromParent {
		by = " (set by a parent)"
		if label, ok := parentLabel(); ok {
			by = fmt.Sprintf(" (set by your parent %q)", prompt.Printable(label))
		}
	}
	fmt.Fprintf(w, "envmgr: source: config-server %s/%s on %s%s\n", src.App, src.Env, prompt.Printable(src.Server), by)
	fmt.Fprintf(w, "envmgr: showing only the local overrides of profile %q (the remote values are fetched by \"use\" / \"run\")\n", p.Name)
	fmt.Fprintf(w, "envmgr: key: %s\n", keyState(home, p))
}

// keyState is what the status files say about the profile's key: for a
// parent-set source the login record of exactly its account, for the
// person's own the newer of its app/env and server-wide entries.
func keyState(home string, p profile.Profile) string {
	src := *p.Source
	login := fmt.Sprintf("missing; run `envmgr config login --profile %s`", p.Name)
	if p.SourceFromParent {
		if configsrc.LoginRecorded(home, src.Server, src.App, src.Env) {
			return "stored for exactly " + src.App + "/" + src.Env
		}
		return login + " (a source set by your parent uses only a key stored for exactly " + src.App + "/" + src.Env + ")"
	}
	// The inventory's rule (design 4.3): the newer of the app/env entry and
	// the server-wide one by KeyAt, the server-wide one winning a tie, so
	// the CLI and the panel say the same.
	state, scope := configsrc.PersonKeyState(home, src.Server, src.App, src.Env)
	switch {
	case state == configsrc.KeyEnv:
		return "from $" + configsrc.EnvAPIKey
	case state == configsrc.KeyStored && scope == configsrc.ScopeServer:
		return "stored (the server-wide key)"
	case state == configsrc.KeyStored:
		return "stored (for exactly this app/env)"
	case state == configsrc.KeyMissing:
		return login
	}
	return fmt.Sprintf("unknown (run `envmgr config status %s`)", p.Name)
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

A profile with a config-server source gets its source, who set it and the
state of its API key on stderr; a source your parent set fetches only after
"envmgr config accept <name>" and with a key stored for exactly its app/env
("envmgr config login --profile <name>").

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
