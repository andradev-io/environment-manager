// Package refresh implements `envmgr refresh`: fetch a config-server
// profile again and print the code that gives the current shell the new
// values, keeping its pin as it was.
package refresh

import (
	"errors"
	"fmt"
	"io"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// stdinMode decides whether gopass may prompt (tests replace it).
var stdinMode = resolve.TerminalMode

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	shellName     string
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	// A shell that can run no code may still refresh a profile it does not
	// have (kind stays empty); an invalid --shell is refused at once.
	kind, kindErr := shell.Resolve(c.shellName)
	var unsupported *shell.UnsupportedError
	if kindErr != nil && !errors.As(kindErr, &unsupported) {
		return kindErr
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	active := shell.ReadState(shell.OSLookup).Profile
	name := active
	if len(args) == 1 {
		name = args[0]
	}
	if name == "" {
		return errors.New("no envmgr profile is active in this shell; name the profile to refresh: envmgr refresh <profile>")
	}
	p, err := store.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return fmt.Errorf("profile %q not found", name)
	}
	if err != nil {
		return err
	}
	if p.Source == nil {
		return fmt.Errorf("profile %q has no config-server source, so there is nothing to refresh (a change made with envmgr set reaches shells with the hook by itself; otherwise run envmgr use %s again)", name, name)
	}
	stderr := cmd.ErrOrStderr()
	resolver := resolve.ForStore(store, stderr).Prompting(stdinMode, cmd.InOrStdin(), stderr)
	if name != active {
		activate := "envmgr run " + name + " -- <shell>"
		if kindErr == nil {
			activate = shell.EvalCommand(kind, "envmgr use "+name+" --shell "+string(kind))
		}
		return refreshInactive(cmd, activate, resolver, p)
	}
	if kindErr != nil {
		return shell.ForProfile(kindErr, name)
	}
	if err := shell.RefuseCmdSecrets(kind, p); err != nil {
		return err
	}
	// A fresh fetch updates the offline cache; only an unreachable server or
	// a 5xx falls back to it (with a warning), never a 4xx.
	resolved, err := resolver.Resolve(cmd.Context(), p)
	if err != nil {
		return resolve.WithTerminalHint(err, shell.EvalCommand(kind, "envmgr refresh "+name+" --shell "+string(kind)))
	}
	code, err := Code(kind, shell.OSLookup, resolved)
	if err != nil {
		return fmt.Errorf("profile %q: %w", name, err)
	}
	if _, err := io.WriteString(cmd.OutOrStdout(), code); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "envmgr: refreshed profile %q from %s/%s (%d variables, %d changed in this shell)\n",
		name, p.Source.App, p.Source.Env, len(resolved.Vars), changed(shell.OSLookup, resolved))
	return nil
}

// Code renders the activation of resolved, the profile already active in the
// shell read through lookup, keeping that shell's pin: a pinned shell stays
// pinned (as after envmgr use), a following shell keeps following (as after
// envmgr sync). ENVMGR_REV is the stored revision, so the prompt hook does
// not apply the profile again until its file changes.
func Code(k shell.Kind, lookup shell.LookupFunc, resolved profile.Profile) (string, error) {
	if shell.Pinned(lookup) {
		return shell.Use(k, lookup, resolved)
	}
	return shell.FollowUse(k, lookup, resolved)
}

// refreshInactive fetches a profile this shell does not have: the offline
// cache is updated and nothing is printed on stdout (activating a profile is
// envmgr use's job, and it pins the shell).
func refreshInactive(cmd *cobra.Command, activate string, resolver *resolve.Resolver, p profile.Profile) error {
	vars, err := resolver.Remote(cmd.Context(), p)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: fetched profile %q from %s/%s (%d variables); it is not active in this shell, so nothing was applied. Activate it with: %s\n",
		p.Name, p.Source.App, p.Source.Env, len(vars), activate)
	return nil
}

// changed counts the variables whose value in the shell read through lookup
// differs from resolved (new, changed or removed ones). Names and values are
// never printed.
func changed(lookup shell.LookupFunc, resolved profile.Profile) int {
	n := 0
	for name, v := range resolved.Vars {
		if cur, ok := lookup(name); !ok || cur != v {
			n++
		}
	}
	for _, name := range shell.ReadState(lookup).Vars {
		if _, ok := resolved.Vars[name]; !ok {
			n++
		}
	}
	return n
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "refresh [profile]",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Fetch a config-server profile again and print code that applies the new values in this shell",
		Long: `Fetch the config-server variables of the profile active in this shell (or of
the named one) again and print shell code that gives this shell the new values.
Open shells never see a change made only on the config server until they run
refresh (or activate the profile again); the prompt hook notices only changes
to the profile file.

The shell keeps its pin as it was: a shell that ran "envmgr use" stays pinned,
a shell that follows the machine-wide selection keeps following it. Like
"envmgr use", the values from before the first activation stay the backup that
"envmgr deactivate" restores.

The fetch follows the usual rules: when the server is unreachable or answers
5xx the offline cache is used with a warning; a rejected key (401/403) or a
missing app/env (404) fails, and nothing is printed on stdout. Secret
references of the profile are read again too (gopass may ask when stdin is a
terminal).

Naming a profile that is not active in this shell only fetches it (the
offline cache is updated) and prints no code.

  bash/zsh:    eval "$(envmgr refresh)"
  fish:        envmgr refresh --shell fish | source
  PowerShell:  envmgr refresh --shell powershell | Invoke-Expression`,
		Args:          cobra.MaximumNArgs(1),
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
	c.cmd.Flags().StringVar(&c.shellName, "shell", "", shell.FlagUsage)
	_ = c.cmd.RegisterFlagCompletionFunc("shell", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return shell.Names, cobra.ShellCompDirectiveNoFileComp
	})
}

// CreateCommand builds `envmgr refresh` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
