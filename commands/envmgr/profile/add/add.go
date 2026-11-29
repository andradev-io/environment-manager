package add

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	fromConfig    string
	server        string
	force         bool
	noVerify      bool
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	name := args[0]
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	if c.fromConfig == "" {
		return errors.New("nothing to add: pass --from-config <app>/<env> (use \"envmgr set\" for plain variables)")
	}
	app, env, err := configsrc.ParseTarget(c.fromConfig)
	if err != nil {
		return err
	}
	server, err := configsrc.ServerFromFlag(c.server)
	if err != nil {
		return err
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
	p, err := c.setSource(store, name, src)
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: profile %q now pulls its variables from %s (%s/%s); the API key is not stored in the profile\n", name, server, app, env)
	if local := len(p.Vars) + len(p.Secrets); local > 0 {
		fmt.Fprintf(stderr, "envmgr: %d local variable(s) in the profile override the remote ones\n", local)
	}
	if _, _, kerr := configsrc.FindKey(server, app, env); errors.Is(kerr, configsrc.ErrNoKey) {
		fmt.Fprintf(stderr, "envmgr: no API key yet: run \"envmgr config login %s/%s --server %s\" (a read-only key is enough)\n", app, env, server)
		return nil
	}
	if c.noVerify {
		return nil
	}
	// Only the remote part is checked: secret references are not read here.
	remote, err := resolve.ForStore(store, stderr).Remote(cmd.Context(), p)
	if err != nil {
		return fmt.Errorf("profile saved, but fetching it failed: %w", err)
	}
	fmt.Fprintf(stderr, "envmgr: fetched %d variable(s) (cached for offline use)\n", mergedCount(remote, p.Vars))
	return nil
}

// setSource points the profile (created when missing) at src as one
// read-modify-write under the store lock, so literals and secret references
// written meanwhile are kept. It returns the saved profile.
func (c *commandDefinition) setSource(store *profile.Store, name string, src profile.Source) (profile.Profile, error) {
	var saved profile.Profile
	err := store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		switch {
		case errors.Is(err, profile.ErrNotFound):
			p = profile.Profile{Name: name, Vars: map[string]string{}}
		case err != nil:
			return err
		case p.Source != nil && !c.force:
			return fmt.Errorf("profile %q already pulls from %s %s/%s; pass --force to change its source", name, p.Source.Server, p.Source.App, p.Source.Env)
		}
		p.Source = &src
		saved = p
		return l.Save(p)
	})
	return saved, err
}

// mergedCount is how many variables the remote ones and the local literals
// make together (the count the fetch reported before secrets existed).
func mergedCount(remote, local map[string]string) int {
	n := len(local)
	for k := range remote {
		if _, overridden := local[k]; !overridden {
			n++
		}
	}
	return n
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "add <name> --from-config <app>/<env>",
		Short: "Create a profile whose variables are pulled from the config server",
		Long: `Create (or extend) a profile whose variables come from the config server
(read-only): GET <server>/config/<app>/<env>?format=env. "envmgr use <name>"
fetches the values every time and exports them; "envmgr deactivate" restores
the shell like for any profile. Variables set in the profile itself
("envmgr set") override the remote ones.

The server comes from --server or $ENVMGR_CONFIG_URL (https only, except
localhost). The API key never goes into the profile: store it with
"envmgr config login <app>/<env>" (OS credential store) or set
$ENVMGR_CONFIG_API_KEY. The last successful response is cached so the profile
still activates when the server is unreachable.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		RunE:          c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	c.cmd.Flags().StringVar(&c.fromConfig, "from-config", "", "config server target <app>/<env>, e.g. billing-service/dev")
	c.cmd.Flags().StringVar(&c.server, "server", "", "config server base URL (default: $"+configsrc.EnvServer+")")
	c.cmd.Flags().BoolVar(&c.force, "force", false, "replace the source of a profile that already has one")
	c.cmd.Flags().BoolVar(&c.noVerify, "no-verify", false, "do not fetch once to check the key and prime the cache")
}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
