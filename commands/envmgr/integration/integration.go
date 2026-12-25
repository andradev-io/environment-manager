// Package integration implements `envmgr integration print`: print the file
// that plugs envmgr into another tool. It only writes to stdout.
package integration

import (
	_ "embed"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"

	promptcmd "github.com/andradev-io/environment-manager/commands/envmgr/prompt"
	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

var (
	//go:embed files/starship.toml
	starshipFile string
	//go:embed files/envmgr.plugin.zsh
	zshPluginFile string
)

const (
	toolStarship = "starship"
	toolOhMyZsh  = "oh-my-zsh"
)

var tools = []string{toolOhMyZsh, toolStarship}

// render returns the file for tool, with LF line endings whatever the checkout
// it was built from used.
func render(tool string) (string, error) {
	switch tool {
	case toolStarship:
		return lf(starshipFile), nil
	case toolOhMyZsh:
		home, err := promptcmd.Home()
		if err != nil {
			return "", err
		}
		info, rprompt, err := promptcmd.ZshParts(home, runtime.GOOS)
		if err != nil {
			return "", err
		}
		// One pass, so nothing inside the home path is replaced again.
		return strings.NewReplacer("@INFO@\n", lf(info), "@RPROMPT@", lf(rprompt)).Replace(lf(zshPluginFile)), nil
	}
	return "", fmt.Errorf("unknown tool %q (supported: %s)", tool, strings.Join(tools, ", "))
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

func createPrintCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "print <oh-my-zsh|starship>",
		Short: "Print the integration file for a tool on stdout",
		Long: `Print the file that plugs envmgr into a tool. It comes from this binary, so it
matches the installed version; print it again after an update. envmgr writes
nothing itself: you redirect the output.

starship: add the blocks to the end of your starship.toml, once.

  bash/zsh:
    mkdir -p ~/.config
    envmgr integration print starship >> ~/.config/starship.toml

  PowerShell:
    New-Item -ItemType Directory -Force "$HOME\.config" | Out-Null
    envmgr integration print starship | Add-Content "$HOME\.config\starship.toml"

  With STARSHIP_CONFIG set, use that file instead.

oh-my-zsh: save the plugin, then enable it.

  zsh (or bash):
    mkdir -p "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr"
    envmgr integration print oh-my-zsh > "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr/envmgr.plugin.zsh"

  In ~/.zshrc add envmgr to plugins=(...). The options (right prompt, hook,
  aliases) are listed at the top of the file and are off by default.

  PowerShell has no oh-my-zsh. For zsh in WSL, run these in WSL with the Linux
  envmgr: the plugin holds the envmgr home of the binary that printed it.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: tools,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			tool := args[0]
			if !slices.Contains(tools, tool) {
				return fmt.Errorf("unknown tool %q (supported: %s)", tool, strings.Join(tools, ", "))
			}
			text, err := render(tool)
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "integration",
		Short: "Plug envmgr into other shell tools (starship, oh-my-zsh)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	c.cmd = command
	command.AddCommand(createPrintCommand())
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

// CreateCommand builds `envmgr integration` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
