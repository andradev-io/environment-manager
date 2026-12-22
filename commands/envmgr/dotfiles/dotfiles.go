// Package dotfiles implements `envmgr dotfiles`: clone a dotfiles repository
// and link its files into place from the manifest in its .dotfiles.config.json.
package dotfiles

import (
	gocontext "context"
	"errors"
	"fmt"
	"os"

	"github.com/andradev-io/environment-manager/helpers"
	idot "github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	dir           string // --dir: the repository (default: the registered one)
	home          string // --home: what ~ means (default: the user's home)
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr dotfiles"})
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "dotfiles",
		Short: "Clone a dotfiles repository and link its files into place",
		Long: `Your dotfiles repository stays the source of truth; envmgr clones it and links
its files to where each tool expects them. What goes where is the "links"
section of the repository's .dotfiles.config.json (other keys are ignored):

  "links": [
    { "src": "nvim",        "dest": "~/.config/nvim" },
    { "src": ".zshrc",      "dest": "~/.zshrc" },
    { "src": "hyprland",    "dest": "$HOME/.config/hypr", "os": ["linux"] }
  ]

  envmgr dotfiles clone <source> [dest]   git clone (default dest ~/dotfiles) and register it
  envmgr dotfiles register <dir>          use a repository you already have
  envmgr dotfiles status [--check]        what is linked, missing or in the way
  envmgr dotfiles link [--dry-run|--copy] link everything (backs up what is in the way)
  envmgr dotfiles unlink [--dry-run]      remove only what envmgr created
  envmgr dotfiles pull                    git pull --ff-only, then link

pull and clone --link link only links you approved: when the manifest's links
changed since you last approved them (or none were approved yet), they print
what was added, changed or removed (destinations and sources, never file
contents) and ask, or need --yes without a terminal. A destination that can
run code or hold credentials (shell start files, ~/.ssh, ~/.gitconfig,
PowerShell profiles, ~/.npmrc, ~/.aws, ...) is marked [sensitive] and also
needs --allow-sensitive. Refused, nothing is linked (exit 2). link approves
what it links. git runs without hooks, fsmonitor, submodule recursion or the
ext transport, with a fixed environment (no GIT_* variables).

A file already at a destination is never deleted: it is moved to
<dest>.envmgr-bak-<timestamp>, and unlink puts it back. A destination that is
a filesystem root, your home or a folder above it, or at, above or inside the
repository, ENVMGR_HOME, the envmgr tools folder, gopass's configuration, the
password store or GnuPG's home is refused, and so is a
source that leads outside the repository, a network (UNC) or device path,
and a destination using a variable other than $HOME, $USERPROFILE,
$XDG_CONFIG_HOME, $XDG_DATA_HOME, $XDG_STATE_HOME, $XDG_CACHE_HOME, $APPDATA
and $LOCALAPPDATA. clone and register refuse a folder that is, is inside or
contains ENVMGR_HOME or the tools folder, a filesystem root, or your home or
a folder above it, and clone refuses git remote helpers ("<name>::"). What
git prints is shown with the source's credentials hidden. On Windows, symlinks
need Developer Mode or an elevated shell (envmgr never elevates itself);
without them use --copy.`,
		Run: c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineFlags() {
	c.cmd.PersistentFlags().StringVar(&c.dir, "dir", "", "dotfiles repository (default: the one registered with clone/register)")
	c.cmd.PersistentFlags().StringVar(&c.home, "home", "", "what ~ means in destinations (default: your home directory)")
}

func leaf(parent *cobra.Command, use, short string, args cobra.PositionalArgs, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
	command := &cobra.Command{Use: use, Short: short, Args: args, SilenceUsage: true, SilenceErrors: true, RunE: run}
	helpers.CobraHelper.AddCommandToParent(command, parent)
	return command
}

// service is the dotfiles service for ENVMGR_HOME and --home.
func (c *commandDefinition) service() (idot.Service, error) {
	d, err := profile.DefaultDir()
	return idot.Service{Store: idot.Store{Dir: d}, Home: c.home}, err
}

// ctx is the command's context (Background when it has none).
func ctx(cmd *cobra.Command) gocontext.Context {
	if x := cmd.Context(); x != nil {
		return x
	}
	return gocontext.Background()
}

func (c *commandDefinition) defineSubCommands() {
	var cloneLink, cloneYes, cloneSensitive bool
	clone := leaf(c.cmd, "clone <source> [dest]", "git clone a dotfiles repository and register it", cobra.RangeArgs(1, 2), func(cmd *cobra.Command, args []string) error {
		svc, err := c.service()
		if err != nil {
			return err
		}
		dest := ""
		if len(args) == 2 {
			dest = args[1]
		}
		cfg, err := svc.Clone(ctx(cmd), args[0], dest, cmd.ErrOrStderr(), idot.GitOptions{})
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: cloned into %s and registered\n", cfg.Dir)
		if cloneLink {
			c.dir = ""
			return c.reviewedLink(cmd, cloneYes, cloneSensitive)
		}
		fmt.Fprintln(cmd.ErrOrStderr(), "envmgr: next: `envmgr dotfiles status`, then `envmgr dotfiles link`")
		return nil
	})
	clone.Flags().BoolVar(&cloneLink, "link", false, "link right after cloning (asks first; see --yes)")
	clone.Flags().BoolVar(&cloneYes, "yes", false, "with --link: approve the manifest's links without asking")
	clone.Flags().BoolVar(&cloneSensitive, "allow-sensitive", false, "with --link: allow sensitive destinations (shell start files, ~/.ssh, ~/.gitconfig...)")

	leaf(c.cmd, "register <dir>", "use an existing dotfiles repository", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		svc, err := c.service()
		if err != nil {
			return err
		}
		cfg, err := svc.Register(args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "envmgr: using %s\n", cfg.Dir)
		return nil
	})

	var check bool
	status := leaf(c.cmd, "status", "show what is linked, missing or in the way", cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
		svc, err := c.service()
		if err != nil {
			return err
		}
		p, err := svc.Plan(c.dir)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "repository: %s\n", idot.Printable(p.Repo))
		bad := idot.WriteItems(out, p.Items)
		if check && bad > 0 {
			cmd.SilenceErrors = true
			return fmt.Errorf("%d entries are not in place", bad)
		}
		return nil
	})
	status.Flags().BoolVar(&check, "check", false, "exit 1 when any entry is not in place")

	var dryRun, copyMode bool
	link := leaf(c.cmd, "link", "link every entry of the manifest", cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
		return c.link(cmd, dryRun, copyMode)
	})
	link.Flags().BoolVar(&dryRun, "dry-run", false, "print what would happen, change nothing")
	link.Flags().BoolVar(&copyMode, "copy", false, "copy instead of symlink (for Windows without symlink rights)")

	var uDry, noRestore, force bool
	unlink := leaf(c.cmd, "unlink", "remove what envmgr linked and restore the backups", cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
		svc, err := c.service()
		if err != nil {
			return err
		}
		res, err := svc.Unlink(ctx(cmd), idot.UnlinkOptions{Dir: c.dir, DryRun: uDry, NoRestore: noRestore, Force: force})
		if err == nil && res.Recorded == 0 {
			fmt.Fprintln(cmd.ErrOrStderr(), "envmgr: nothing to unlink")
			return nil
		}
		return report(cmd, res.Actions, err)
	})
	unlink.Flags().BoolVar(&uDry, "dry-run", false, "print what would happen, change nothing")
	unlink.Flags().BoolVar(&noRestore, "no-restore", false, "do not put the backups back")
	unlink.Flags().BoolVar(&force, "force", false, "also remove copies made with --copy")

	var pullYes, pullSensitive bool
	pull := leaf(c.cmd, "pull", "git pull --ff-only the repository, then link (asks when the links changed)", cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
		svc, err := c.service()
		if err != nil {
			return err
		}
		if _, err := svc.Pull(ctx(cmd), c.dir, cmd.ErrOrStderr(), idot.GitOptions{}); err != nil {
			return err
		}
		return c.reviewedLink(cmd, pullYes, pullSensitive)
	})
	pull.Flags().BoolVar(&pullYes, "yes", false, "approve changed links without asking")
	pull.Flags().BoolVar(&pullSensitive, "allow-sensitive", false, "allow sensitive destinations (shell start files, ~/.ssh, ~/.gitconfig...)")
}

// Test hooks: whether a person can be asked, and how.
var (
	interactive = func() bool { return prompt.IsTerminal(os.Stdin) && prompt.IsTerminal(os.Stderr) }
	confirm     = terminalConfirm
)

// terminalConfirm asks on the terminal whether to link the reviewed links;
// what was typed before the question is thrown away first.
func terminalConfirm(cmd *cobra.Command, _ idot.Review) (bool, error) {
	r := prompt.NewReader(os.Stdin)
	if _, err := r.DiscardTypedAhead(); err != nil {
		return false, err
	}
	p := prompt.Prompter{In: r, Out: cmd.ErrOrStderr()}
	return p.Confirm(ctx(cmd), "Approve these links and link them?")
}

// reviewedLink links the repository behind the manifest gate
// (Service.LinkReviewed). A refusal links nothing: exit 2 when approval is
// missing (no terminal and no --yes, a sensitive destination without
// --allow-sensitive, the manifest changed meanwhile), exit 0 when the person
// said no, 130 when interrupted.
func (c *commandDefinition) reviewedLink(cmd *cobra.Command, yes, allowSensitive bool) error {
	svc, err := c.service()
	if err != nil {
		return err
	}
	consent := idot.Consent{Yes: yes, AllowSensitive: allowSensitive}
	if !yes && interactive() {
		consent.Confirm = func(r idot.Review) (bool, error) { return confirm(cmd, r) }
	}
	res, _, err := svc.LinkReviewed(ctx(cmd), idot.LinkOptions{Dir: c.dir}, consent, cmd.ErrOrStderr())
	switch {
	case errors.Is(err, idot.ErrDeclined), errors.Is(err, prompt.ErrQuit), errors.Is(err, prompt.ErrEndOfInput):
		fmt.Fprintln(cmd.ErrOrStderr(), "envmgr: not approved; nothing was linked")
		return nil
	case errors.Is(err, gocontext.Canceled):
		return exitcode.New(exitcode.Interrupted, errors.New("interrupted; nothing more was linked"))
	case errors.Is(err, idot.ErrApprovalNeeded), errors.Is(err, idot.ErrSensitiveNotAllowed),
		errors.Is(err, idot.ErrManifestChanged), errors.Is(err, prompt.ErrStaleInput):
		return exitcode.New(exitcode.Refused, err)
	}
	return report(cmd, res.Actions, err)
}

// link links the repository; the service saves the record before and after
// each entry, so an interrupted run can be completed by the next link or
// undone by unlink, and holds the dotfiles lock while it writes. An explicit
// link approves what it links (pull then does not ask about it).
func (c *commandDefinition) link(cmd *cobra.Command, dryRun, copyMode bool) error {
	svc, err := c.service()
	if err != nil {
		return err
	}
	res, err := svc.Link(ctx(cmd), idot.LinkOptions{Dir: c.dir, DryRun: dryRun, Copy: copyMode, Approve: true})
	return report(cmd, res.Actions, err)
}

// report prints one line per action and fails when any entry failed; runErr
// (what stopped the whole run) wins over the count of failed entries.
func report(cmd *cobra.Command, acts []idot.Action, runErr error) error {
	failed := idot.WriteActions(cmd.OutOrStdout(), acts)
	if runErr != nil {
		return runErr
	}
	if failed > 0 {
		cmd.SilenceErrors = true
		return fmt.Errorf("%d of %d entries failed", failed, len(acts))
	}
	return nil
}

// CreateCommand builds `envmgr dotfiles` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
