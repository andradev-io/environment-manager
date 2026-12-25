// Package promptcmd implements `envmgr prompt`: print the shell code that shows
// the active profile and the current config server in the user's prompt.
package promptcmd

import (
	"fmt"
	"io"
	"path/filepath"
	"runtime"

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
	kind, err := shell.Parse(args[0])
	if err != nil {
		// `prompt` also holds subcommands, so this may be a mistyped one.
		return fmt.Errorf("unknown command %q for %q: it is no subcommand or shell (zsh, bash, fish, powershell); run '%s --help' for usage",
			args[0], cmd.CommandPath(), cmd.CommandPath())
	}
	home, err := Home()
	if err != nil {
		return err
	}
	script, err := snippet(kind, home, runtime.GOOS)
	if err != nil {
		return err
	}
	_, err = io.WriteString(cmd.OutOrStdout(), script)
	return err
}

// Home is the envmgr home a snippet embeds: absolute, because the snippet is
// used from every folder.
func Home() (string, error) {
	home, err := profile.DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(home)
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "prompt <zsh|bash|fish|powershell>",
		Short: "Print shell code that shows the active profile and config server in the prompt",
		Long: `Print shell code that adds the active profile and the current config server
to your prompt, like a kubectl context indicator:

  envmgr:homel4b cfg:home

A server with write access is shown in red with a "!": cfg:home-admin!
Nothing is shown when no profile is active and no config server is current.

Add it at the end of your shell's startup file, after any prompt theme:

  zsh:         eval "$(envmgr prompt zsh)"                                 (in ~/.zshrc)
  bash:        eval "$(envmgr prompt bash)"                                (in ~/.bashrc)
  fish:        envmgr prompt fish | source                                  (in ~/.config/fish/config.fish)
  PowerShell:  envmgr prompt powershell | Out-String | Invoke-Expression   (in $PROFILE)

This starts envmgr once, when the shell starts. The prompt itself never runs
envmgr: it reads ENVMGR_PROFILE, ENVMGR_CONFIG_SERVER and one small file in the
envmgr home. Your prompt is kept: zsh and fish show the text on the right,
bash and PowerShell after the existing prompt. It works with "envmgr hook", in
either order, and adding it twice is harmless.

A server chosen with ENVMGR_CONFIG_SERVER is shown by name only; its access is
not known to the prompt.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"zsh", "bash", "fish", "powershell"},
		RunE:      c.runCommand,
	}
	c.cmd = command
	command.AddCommand(createStatusCommand())
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

// CreateCommand builds `envmgr prompt` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
