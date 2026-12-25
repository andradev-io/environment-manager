package config

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"

	"github.com/andradev-io/environment-manager/commands/envmgr/internal/complete"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/spf13/cobra"
)

type getOptions struct {
	app, env, format, server string
}

// getCommand is "envmgr config get": it prints values, so it must never be
// offered by the MCP server.
func (c *commandDefinition) getCommand() *cobra.Command {
	var o getOptions
	command := &cobra.Command{
		Use:   "get --app APP --env ENV [KEY]",
		Short: "Print a configuration, or one value of it, from the config server (no profile needed)",
		Long: `Read a configuration from the config server and print it on stdout, without
creating a profile. --env is the server's environment name.

With KEY only that value is printed: text, numbers, true/false and null as they
are, an object or a list as JSON (--format does not apply). Join nested keys
with dots, and use a number for a list item: database.connectionString, list.0.

Without KEY the whole configuration is printed as the server sends it, in
--format env (nested keys as database__connectionString), json or yaml.

It always asks the server: the offline cache is neither read nor updated. The
API key is found as for profiles: $` + configsrc.EnvAPIKey + ` for a trusted server,
else the one saved by "envmgr config login". The output holds real values: mind
where you send it. On any error nothing is printed on stdout and the exit code
is 1.`,
		Example: `  envmgr config get --app billing-service --env dev database.connectionString
  envmgr config get --app billing-service --env dev --format json
  envmgr config get --app billing-service --env dev --server https://config.demo.andradev.io`,
		Args:          cobra.MaximumNArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			out, err := o.read(cmd.Context(), args)
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), out)
			return err
		},
	}
	command.Flags().StringVar(&o.app, "app", "", "app name on the config server (required)")
	command.Flags().StringVar(&o.env, "env", "", "environment name on the config server (required)")
	command.Flags().StringVar(&o.format, "format", configsrc.FormatEnv, "output of a whole configuration: env, json or yaml")
	command.Flags().StringVar(&o.server, "server", "", "config server: a name or a URL (default: $"+configsrc.EnvServerName+", $"+configsrc.EnvServer+", then the current server)")
	complete.ServerFlag(command)
	return command
}

// read returns the complete text to print, so an error leaves stdout empty.
func (o getOptions) read(ctx stdcontext.Context, args []string) (string, error) {
	if o.app == "" || o.env == "" {
		return "", errors.New("--app and --env are required")
	}
	if !configsrc.ValidSegment(o.app) || !configsrc.ValidSegment(o.env) {
		return "", fmt.Errorf("invalid app or environment name %q, %q", o.app, o.env)
	}
	if !configsrc.ValidFormat(o.format) {
		return "", fmt.Errorf("unknown format %q: use env, json or yaml", o.format)
	}
	if len(args) == 1 && args[0] == "" {
		return "", errors.New("KEY is empty; leave it out to print the whole configuration")
	}
	dir, err := profile.DefaultDir()
	if err != nil {
		return "", err
	}
	server, _, _, err := configsrc.ResolveServer(dir, o.server)
	if err != nil {
		return "", err
	}
	kctx, cancel := stdcontext.WithTimeout(ctx, keyLookupTimeout)
	defer cancel()
	key, _, _, err := findScopedKey(kctx, server, o.app, o.env)
	if errors.Is(err, configsrc.ErrNoKey) {
		return "", fmt.Errorf("no API key for %s/%s on %s; run \"envmgr config login %s/%s --server %s\" (or set $%s and $%s)",
			o.app, o.env, server, o.app, o.env, server, configsrc.EnvAPIKey, configsrc.EnvServer)
	}
	if err != nil {
		return "", err
	}
	format := o.format
	if len(args) == 1 {
		format = configsrc.FormatJSON
	}
	body, err := (&configsrc.Client{}).FetchRaw(ctx, server, o.app, o.env, key, format)
	if errors.Is(err, configsrc.ErrAuth) {
		// The client gives no command (it may work for a profile's source);
		// here the server is the one the person chose for this command.
		return "", fmt.Errorf("%w; run \"envmgr config login %s/%s --server %s\"", err, o.app, o.env, server)
	}
	if err != nil {
		return "", err
	}
	if len(args) == 1 {
		value, err := configsrc.LookupJSON(body, args[0])
		if err != nil {
			return "", fmt.Errorf("%s/%s: %w", o.app, o.env, err)
		}
		return value + "\n", nil
	}
	if n := len(body); n > 0 && body[n-1] != '\n' {
		body = append(body, '\n')
	}
	return string(body), nil
}
