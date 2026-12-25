// Package integration implements `envmgr integration print`: print the file
// that plugs envmgr into another tool. It only writes to stdout.
package integration

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strconv"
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
	//go:embed files/envmgr.fish
	fishPluginFile string
	//go:embed files/envmgr.p10k.zsh
	p10kFile string
	//go:embed files/envmgr.tmux.conf
	tmuxConfFile string
	//go:embed files/tmux.zsh
	tmuxZshFile string
	//go:embed files/tmux.bash
	tmuxBashFile string
	//go:embed files/tmux.fish
	tmuxFishFile string
)

const (
	toolFish     = "fish"
	toolOhMyPosh = "oh-my-posh"
	toolOhMyZsh  = "oh-my-zsh"
	toolP10k     = "powerlevel10k"
	toolStarship = "starship"
	toolTmux     = "tmux"
)

var tools = []string{toolFish, toolOhMyPosh, toolOhMyZsh, toolP10k, toolStarship, toolTmux}

func unknownTool(tool string) error {
	return fmt.Errorf("unknown tool %q (supported: %s)", tool, strings.Join(tools, ", "))
}

// options are the flags of `integration print`.
type options struct {
	// shell selects the shell part of the tmux integration.
	shell string
	// portable finds the envmgr home when the file is loaded instead of
	// embedding this machine's: the form committed in the repository.
	portable bool
}

// render returns the file for tool, with LF line endings whatever the checkout
// it was built from used.
func render(tool string, o options) (string, error) {
	if !slices.Contains(tools, tool) {
		return "", unknownTool(tool)
	}
	if o.shell != "" && tool != toolTmux {
		return "", fmt.Errorf("--shell is only for %s", toolTmux)
	}
	if o.portable && tool != toolOhMyZsh && tool != toolFish {
		return "", fmt.Errorf("--portable is only for %s and %s", toolOhMyZsh, toolFish)
	}
	switch tool {
	case toolStarship:
		return lf(starshipFile), nil
	case toolTmux:
		if o.shell == "" {
			return lf(tmuxConfFile), nil
		}
	}
	var home string
	if !o.portable {
		var err error
		if home, err = promptcmd.Home(); err != nil {
			return "", err
		}
	}
	switch tool {
	case toolOhMyZsh:
		info, rprompt, err := promptcmd.ZshParts(home, runtime.GOOS)
		if err != nil {
			return "", err
		}
		// One pass, so nothing inside the home path is replaced again.
		return strings.NewReplacer("@INFO@\n", lf(info), "@RPROMPT@", lf(rprompt)).Replace(lf(zshPluginFile)), nil
	case toolFish:
		return fill(promptcmd.FishFill, fishPluginFile, home)
	case toolP10k:
		return fill(promptcmd.ZshFill, p10kFile, home)
	case toolOhMyPosh:
		return ohMyPosh(home, runtime.GOOS)
	}
	switch o.shell {
	case "zsh":
		return fill(promptcmd.ZshFill, tmuxZshFile, home)
	case "bash":
		return fill(promptcmd.ZshFill, tmuxBashFile, home)
	case "fish":
		return fill(promptcmd.FishFill, tmuxFishFile, home)
	}
	return "", fmt.Errorf("unknown shell %q for %s (supported: zsh, bash, fish)", o.shell, toolTmux)
}

func fill(f func(text, home, goos string) (string, error), text, home string) (string, error) {
	out, err := f(text, home, runtime.GOOS)
	return lf(out), err
}

// ohMyPoshTemplate shows what `envmgr prompt status` shows, from the environment
// and readFile, so oh-my-posh starts no program. @HOME@ is a quoted string.
const ohMyPoshTemplate = `{{- $strip := "[^A-Za-z0-9._-]" -}}
{{- $p := regexReplaceAll $strip (print .Env.ENVMGR_PROFILE) "" -}}
{{- $s := print .Env.ENVMGR_CONFIG_SERVER -}}
{{- $a := "" -}}
{{- if not $s -}}
{{- if .Env.ENVMGR_CONFIG_URL -}}
{{- $s = "env-url" -}}
{{- else -}}
{{- $home := print .Env.ENVMGR_HOME | default @HOME@ -}}
{{- $line := splitList "\n" (readFile (print $home "/config-server.current")) | first | toString | trim -}}
{{- $w := regexSplit "[ \t\r]+" $line -1 -}}
{{- $s = index $w 0 -}}
{{- if gt (len $w) 1 -}}{{- $a = index $w 1 -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- $s = regexReplaceAll $strip $s "" -}}
{{- if $p }}envmgr:{{ $p }} {{ end -}}
{{- if $s }}{{ if eq $a "write" }}<red>cfg:{{ $s }}!</>{{ else }}cfg:{{ $s }}{{ end }} {{ end -}}`

// ohMyPosh returns one segment, as JSON.
func ohMyPosh(home, goos string) (string, error) {
	if strings.ContainsAny(home, "\x00\r\n") {
		return "", fmt.Errorf("envmgr home %q contains a control character", home)
	}
	if goos == "windows" {
		home = strings.ReplaceAll(home, `\`, "/")
	}
	segment := struct {
		Type       string `json:"type"`
		Style      string `json:"style"`
		Foreground string `json:"foreground"`
		Template   string `json:"template"`
	}{"text", "plain", "yellow", strings.Replace(lf(ohMyPoshTemplate), "@HOME@", strconv.Quote(home), 1)}
	// The template is one JSON string; its line breaks are trimmed by "{{-".
	segment.Template = strings.ReplaceAll(segment.Template, "\n{{", "{{")
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(segment); err != nil {
		return "", err
	}
	return b.String(), nil
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

func createPrintCommand() *cobra.Command {
	var o options
	command := &cobra.Command{
		Use:   "print <" + strings.Join(tools, "|") + ">",
		Short: "Print the integration file for a tool on stdout",
		Long: `Print the file that plugs envmgr into a tool. It comes from this binary, so it
matches the installed version; print it again after an update. envmgr writes
nothing itself: you redirect the output. A printed file holds the envmgr home of
the binary that printed it: print it on the system that uses it (for WSL, in WSL).

starship: add the blocks to the end of your starship.toml, once.

  bash/zsh:
    mkdir -p ~/.config
    envmgr integration print starship >> ~/.config/starship.toml

  PowerShell:
    New-Item -ItemType Directory -Force "$HOME\.config" | Out-Null
    envmgr integration print starship | Add-Content "$HOME\.config\starship.toml"

  With STARSHIP_CONFIG set, use that file instead.

oh-my-zsh: save the plugin, then enable it with plugins=(... envmgr).

    mkdir -p "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr"
    envmgr integration print oh-my-zsh > "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr/envmgr.plugin.zsh"

  antidote and zinit install the same plugin from the repository instead:
    andradev-io/environment-manager path:integrations/zsh       (.zsh_plugins.txt)
    zinit ice pick"integrations/zsh/envmgr.plugin.zsh"; zinit light andradev-io/environment-manager

fish: a conf.d plugin, with fisher or by hand.

    fisher install andradev-io/environment-manager//integrations/fish
  or
    envmgr integration print fish > ~/.config/fish/conf.d/envmgr.fish
    envmgr completion fish > ~/.config/fish/completions/envmgr.fish

  The options (right prompt, hook, aliases) of both plugins are listed at the top
  of the file and are off by default.

powerlevel10k: a segment named envmgr; the file says where to add it.

    envmgr integration print powerlevel10k > ~/.envmgr.p10k.zsh

oh-my-posh: one JSON segment. Paste it into a "segments" list of your JSON
configuration (oh-my-posh has no include). It needs an oh-my-posh with the
readFile template function and starts no program.

    envmgr integration print oh-my-posh

tmux (3.0 or later): lines for ~/.tmux.conf, and a part for the shell used
inside tmux, which reports each pane's profile.

    envmgr integration print tmux >> ~/.tmux.conf
    envmgr integration print tmux --shell zsh >> ~/.zshrc      (or bash, fish)`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: tools,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			text, err := render(args[0], o)
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
	command.Flags().StringVar(&o.shell, "shell", "", "tmux only: print the part for this shell (zsh, bash or fish)")
	command.Flags().BoolVar(&o.portable, "portable", false, "oh-my-zsh and fish: find the default envmgr home when loaded, instead of embedding this one")
	_ = command.RegisterFlagCompletionFunc("shell", cobra.FixedCompletions([]string{"zsh", "bash", "fish"}, cobra.ShellCompDirectiveNoFileComp))
	return command
}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "integration",
		Short: "Plug envmgr into other shell tools (prompts, plugin managers, tmux)",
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
