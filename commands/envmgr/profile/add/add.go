package add

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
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
	dir, err := profile.DefaultDir()
	if err != nil {
		return err
	}
	server, _, _, err := configsrc.ResolveServer(dir, c.server)
	if err != nil {
		return err
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	src := profile.Source{Type: profile.SourceConfigServer, Server: server, App: app, Env: env}
	p, err := profileops.SetSource(store, name, src, profileops.SourceOptions{Force: c.force})
	var exists *profileops.SourceExistsError
	if errors.As(err, &exists) {
		if exists.FromParent {
			// No hint toward adopting or replacing a source the parent set
			// (G3-20): the text says who set it (and `config accept` while
			// the parent's values are not accepted).
			return exists
		}
		return fmt.Errorf("%v; pass --force to change its source", exists)
	}
	// A parent-set source in a profile the person has not accepted yet
	// (profileops.ParentValuesError, decision G3-20) is printed as is: its
	// text names `profile show --reveal` and `config accept`.
	if err != nil {
		return err
	}
	stderr := cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "envmgr: profile %q now pulls its variables from %s (%s/%s); the API key is not stored in the profile\n", name, prompt.Printable(server), app, env)
	if local := len(p.Vars) + len(p.Secrets); local > 0 {
		fmt.Fprintf(stderr, "envmgr: %d local variable(s) in the profile override the remote ones\n", local)
	}
	if _, _, kerr := configsrc.FindKey(server, app, env); errors.Is(kerr, configsrc.ErrNoKey) {
		fmt.Fprintf(stderr, "envmgr: no API key yet: run \"envmgr config login --profile %s\" (a read-only key is enough)\n", name)
		return nil
	}
	if c.noVerify {
		return nil
	}
	// Only the remote part is checked: secret references are not read here.
	n, err := profileops.VerifySource(cmd.Context(), store, p, stderr)
	if err != nil {
		return fmt.Errorf("profile saved, but fetching it failed: %w", err)
	}
	fmt.Fprintf(stderr, "envmgr: fetched %d variable(s) (cached for offline use)\n", n)
	return nil
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:               "add <name> --from-config <app>/<env>",
		ValidArgsFunction: complete.Profile(0, complete.NoFiles),
		Short:             "Create a profile whose variables are pulled from the config server",
		Long: `Create (or extend) a profile whose variables come from the config server
(read-only): GET <server>/config/<app>/<env>?format=env. "envmgr use <name>"
fetches the values every time and exports them; "envmgr deactivate" restores
the shell like for any profile. Variables set in the profile itself
("envmgr set") override the remote ones.

The server comes from --server (a name from "envmgr config server list" or a
URL), $ENVMGR_CONFIG_SERVER, $ENVMGR_CONFIG_URL or the current server, in that
order (https only, except localhost). The profile stores its URL. The API key
never goes into the profile: store it with "envmgr config login --profile
<name>" (OS credential store) or set $ENVMGR_CONFIG_API_KEY.

A profile whose source your parent set and whose values you have not
accepted yet ("envmgr config accept <name>") is refused: adopting or
replacing that source waits for your review. The last successful response is cached so the profile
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
	c.cmd.Flags().StringVar(&c.server, "server", "", "config server name or URL (default: $"+configsrc.EnvServerName+", $"+configsrc.EnvServer+", then the current server)")
	complete.ServerFlag(c.cmd)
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
