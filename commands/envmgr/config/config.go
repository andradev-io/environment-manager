// Package config holds "envmgr config": the API keys used to pull profiles
// from the config server.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	server        string
	allEnvs       bool
}

func (c *commandDefinition) showHelp(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr config"})
}

// target resolves the <app>/<env> argument (empty with --server-wide).
func (c *commandDefinition) target(args []string) (server, app, env string, err error) {
	server, err = configsrc.ServerFromFlag(c.server)
	if err != nil {
		return "", "", "", err
	}
	if c.allEnvs {
		if len(args) != 0 {
			return "", "", "", errors.New("--server-wide takes no <app>/<env>")
		}
		return server, "", "", nil
	}
	if len(args) != 1 {
		return "", "", "", errors.New("expected <app>/<env> (or --server-wide)")
	}
	app, env, err = configsrc.ParseTarget(args[0])
	return server, app, env, err
}

// readKey reads the API key: hidden input on a terminal (prompt.SecretReader:
// echo restored on every way out, Ctrl-C included; refused where echo cannot
// be turned off, such as mintty and Git Bash), one line from stdin otherwise.
func readKey(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && prompt.IsTerminal(f) {
		sr := prompt.NewSecretReader(prompt.NewReader(f), cmd.ErrOrStderr())
		key, err := sr.ReadSecret(cmd.Context(), "API key")
		switch {
		case errors.Is(err, prompt.ErrCannotHide):
			return "", fmt.Errorf("cannot read the API key here: %w; or set $%s instead", err, configsrc.EnvAPIKey)
		case errors.Is(err, prompt.ErrInterrupted):
			return "", exitcode.New(exitcode.Interrupted, errors.New("interrupted; nothing was saved"))
		case err != nil:
			return "", err
		}
		return strings.TrimSpace(key), nil
	}
	line, err := bufio.NewReader(io.LimitReader(in, 4096)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (c *commandDefinition) login(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	server, app, env, err := c.target(args)
	if err != nil {
		return err
	}
	key, err := readKey(cmd)
	if err != nil {
		return err
	}
	if err := profileops.SaveAPIKey(server, app, env, key); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: API key for %s saved in the OS credential store\n", describe(server, app, env))
	return nil
}

func (c *commandDefinition) logout(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	server, app, env, err := c.target(args)
	if err != nil {
		return err
	}
	if err := configsrc.DeleteKey(server, app, env); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: API key for %s removed from the OS credential store\n", describe(server, app, env))
	return nil
}

func describe(server, app, env string) string {
	if app == "" {
		return server + " (all apps)"
	}
	return server + " " + app + "/" + env
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "config",
		Short: "Manage the API keys used to pull profiles from the config server",
		Long: `Manage the API keys used by profiles created with
"envmgr profile add <name> --from-config <app>/<env>". Keys live in the OS
credential store (Windows Credential Manager, macOS Keychain, Linux Secret
Service), never in a profile or in the dotfiles repo; $ENVMGR_CONFIG_API_KEY
overrides the store (CI, containers).`,
		Args: cobra.NoArgs,
		Run:  c.showHelp,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	login := &cobra.Command{
		Use:   "login <app>/<env>",
		Short: "Store the API key for an app/env (read from a hidden prompt or stdin)",
		Long: `Store the API key for <app>/<env> in the OS credential store. The key is read
from a hidden prompt, or from one line of stdin when piped (never from a flag,
which would end up in the shell history). A read-only key is enough.`,
		Example:       "  envmgr config login billing-service/dev --server https://config.demo.andradev.io",
		SilenceErrors: true,
		RunE:          c.login,
	}
	logout := &cobra.Command{
		Use:           "logout <app>/<env>",
		Short:         "Remove the stored API key for an app/env",
		SilenceErrors: true,
		RunE:          c.logout,
	}
	for _, sub := range []*cobra.Command{login, logout} {
		sub.Flags().StringVar(&c.server, "server", "", "config server base URL (default: $"+configsrc.EnvServer+")")
		sub.Flags().BoolVar(&c.allEnvs, "server-wide", false, "one key for every app/env on the server (instead of <app>/<env>)")
		helpers.CobraHelper.AddCommandToParent(sub, c.cmd)
	}
}

func (c *commandDefinition) defineFlags() {}

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
