// Package hook implements `envmgr hook`: print (or install in the shell's
// profile file) the init code that makes a shell follow the machine-wide
// profile selection.
package hook

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/andradev-io/environment-manager/helpers"
	ihook "github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	install       bool
	uninstall     bool
	dryRun        bool
}

// Overridable for tests.
var (
	currentParams = ihook.CurrentParams
	currentEnv    = ihook.CurrentEnv
)

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	if c.install && c.uninstall {
		return fmt.Errorf("--install and --uninstall are mutually exclusive")
	}
	if c.dryRun && !c.install && !c.uninstall {
		return fmt.Errorf("--dry-run needs --install or --uninstall")
	}
	cmd.SilenceUsage = true
	kind, err := shell.Parse(args[0])
	if err != nil {
		return err
	}
	if kind == shell.Cmd {
		return ihook.ErrCmdUnsupported
	}
	params, err := currentParams()
	if err != nil {
		return err
	}
	if !c.install && !c.uninstall {
		script, err := ihook.Script(kind, params)
		if err != nil {
			return err
		}
		_, err = io.WriteString(cmd.OutOrStdout(), script)
		return err
	}
	env, err := currentEnv()
	if err != nil {
		return err
	}
	paths, err := ihook.ProfilePaths(kind, env)
	if err != nil {
		return err
	}
	block, err := ihook.Block(kind, params.Exe, env.GOOS)
	if err != nil {
		return err
	}
	op := ihook.OpUninstall
	if c.install {
		op = ihook.OpInstall
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	refused := 0
	for _, p := range paths {
		// Read each file right before it is written: two profile paths may be
		// links to one file, and the second must see the first one's change.
		ch := ihook.InspectFile(kind, p, block).Plan(op)
		if ch.Refused != nil {
			// Left alone: report it, go on with the other files, fail at the end.
			refused++
			dry := ""
			if c.dryRun {
				dry = " (dry run)"
			}
			fmt.Fprintf(out, "%s%s: %s\n", ihook.RefusalWord(ch.Refused), dry, p)
			explainRefusal(errOut, p, kind, ch.Refused, c.install)
			continue
		}
		status := ihook.DescribeChange(ch, op)
		if c.dryRun {
			fmt.Fprintf(out, "%s (dry run): %s\n", status, p)
			if c.install && ch.Changed {
				fmt.Fprint(out, block)
			}
			if need, err := ihook.NeedsBackup(ch); err == nil && need {
				fmt.Fprintf(errOut, "envmgr: a copy of %s would be kept as %s\n", p, ihook.BackupName(p, time.Now()))
			}
			continue
		}
		backup, err := ihook.ApplyChange(ch, ihook.ApplyOptions{})
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		fmt.Fprintf(out, "%s: %s\n", status, p)
		if backup != "" {
			fmt.Fprintf(errOut, "envmgr: kept a copy of the previous %s as %s\n", p, backup)
		}
	}
	if c.install && !c.dryRun && refused < len(paths) {
		fmt.Fprintln(errOut, "envmgr: open a new shell (or reload its profile) to start following the selection")
	}
	if refused > 0 {
		noun := "file"
		if refused > 1 {
			noun = "files"
		}
		return fmt.Errorf("%d profile %s left unchanged", refused, noun)
	}
	return nil
}

// explainRefusal tells the user what to fix in a file left alone.
func explainRefusal(w io.Writer, path string, kind shell.Kind, err error, install bool) {
	flag := "--uninstall"
	if install {
		flag = "--install"
	}
	again := "envmgr hook " + flag + " " + string(kind)
	if errors.Is(err, ihook.ErrUnsupportedEncoding) {
		fmt.Fprintf(w, "envmgr: %s: %v.\n", path, err)
		if install {
			fmt.Fprintf(w, "envmgr: add this line to it yourself:\n  %s\n", ihook.ManualLine(kind))
			fmt.Fprintf(w, "envmgr: or save it as UTF-8 and run %q again\n", again)
		} else {
			fmt.Fprintf(w, "envmgr: remove the envmgr block from it yourself, or save it as UTF-8 and run %q again\n", again)
		}
		return
	}
	if errors.Is(err, ihook.ErrNotWritable) {
		fmt.Fprintf(w, "envmgr: %s: %v; nothing was written.\n", path, err)
		if install {
			fmt.Fprintf(w, "envmgr: fix that and run %q again, or add this line to the profile yourself:\n  %s\n", again, ihook.ManualLine(kind))
		} else {
			fmt.Fprintf(w, "envmgr: fix that and run %q again, or remove the envmgr block yourself\n", again)
		}
		return
	}
	if errors.Is(err, ihook.ErrUnreadable) {
		fmt.Fprintf(w, "envmgr: %s: %v; nothing was written.\n", path, err)
		if install {
			fmt.Fprintf(w, "envmgr: fix that and run %q again, or add this line to the profile yourself:\n  %s\n", again, ihook.ManualLine(kind))
		} else {
			fmt.Fprintf(w, "envmgr: fix that and run %q again, or remove the envmgr block yourself\n", again)
		}
		return
	}
	fmt.Fprintf(w, "envmgr: %s: %v; nothing was written.\n", path, err)
	fmt.Fprintf(w, "envmgr: fix or delete that line, then run %q again\n", again)
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "hook <powershell|bash|zsh|fish>",
		Short: "Print or install the shell hook that follows the machine-wide selection",
		Long: `Print the init code that makes a shell follow the machine-wide profile
selection (the tray icon / "envmgr select"). On every prompt it checks
selected.json cheaply inside the shell and runs "envmgr sync" only when it
changed. Pinned shells ("envmgr use", TUI activation) ignore the selection
until "envmgr follow". Nothing is printed when nothing changes; sourcing it
twice is harmless; the existing prompt is kept.

Add it to your shell's profile, or let --install do it:

  PowerShell:  envmgr hook powershell | Out-String | Invoke-Expression   (in $PROFILE)
  bash:        eval "$(envmgr hook bash)"                                (in ~/.bashrc)
  zsh:         eval "$(envmgr hook zsh)"                                 (in ~/.zshrc)
  fish:        envmgr hook fish | source                                 (in config.fish)

--install appends a marked block to the profile file (creating it if missing;
running it again only refreshes the block); for PowerShell on Windows both the
Windows PowerShell 5.1 and the PowerShell 7 profiles. --uninstall removes only
that block. --dry-run shows what would change. The paths are printed.
Before envmgr first changes an existing profile file, it keeps a copy next
to it (<file>.envmgr-hook-bak-<time>, once per file; the path is printed).
A file is left unchanged, and the command exits with an error, when its
envmgr block is damaged (a marker line without its pair: the line is named),
when it is not UTF-8/ANSI text (e.g. UTF-16), or when it cannot be read or
written (read-only, or a symlink to a missing file); then the line to add by
hand is shown. Markers count only on lines of their own.

cmd has no prompt hook, so it cannot follow the selection automatically.`,
		Args:          cobra.ExactArgs(1),
		ValidArgs:     []string{"powershell", "bash", "zsh", "fish"},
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
	f := c.cmd.Flags()
	f.BoolVar(&c.install, "install", false, "add the hook to the shell's profile file (idempotent)")
	f.BoolVar(&c.uninstall, "uninstall", false, "remove the hook block from the shell's profile file")
	f.BoolVar(&c.dryRun, "dry-run", false, "with --install/--uninstall: show what would change without writing")
}

// CreateCommand builds `envmgr hook` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
