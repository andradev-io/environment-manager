package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/shell"
	tuiapp "github.com/andradev-io/environment-manager/internal/tui"
	"github.com/andradev-io/environment-manager/types/context"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	shellName     string
}

// isTerminal reports whether v is an *os.File attached to a terminal.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

// ShouldLaunch reports whether a bare "envmgr" should open the TUI: stdin
// and stderr must be terminals (stdout may be captured by eval).
func ShouldLaunch() bool {
	return isTerminal(os.Stdin) && isTerminal(os.Stderr)
}

// gopassInstaller is the Secrets tab's gopass install (phase 5 plan,
// section 5): envmgr's own executable run as `secrets install
// --expect-plan <id>`, planned on the package service the other commands
// use (this process's environment, cleaned by the service; the envmgr home).
// Building it starts nothing: Plan runs only when the person asks. nil when
// envmgr cannot tell its own path (the tab then offers no install). Tests
// replace it.
var gopassInstaller = func() secretcheck.Installer {
	self, err := os.Executable()
	if err != nil || self == "" {
		return nil
	}
	return gopassinstall.NewInstaller(self, &packages.Service{Environ: os.Environ()}, gopassinstall.Options{})
}

// secretsInstaller is the tab's installer for terminal: the tab's gopass
// install runs `envmgr secrets install` on that same terminal, so it is
// offered only when there is one (nil otherwise).
func secretsInstaller(terminal *os.File) secretcheck.Installer {
	if terminal == nil {
		return nil
	}
	return gopassInstaller()
}

// shutdownTimeout caps how long envmgr waits, after the UI ended, for
// cancelled secret reads to stop (gopass and what it started are killed).
const shutdownTimeout = 3 * time.Second

// Run starts the TUI with the --shell value shellName ("" = auto-detect) on
// cmd's streams: the UI on stderr, keys from stdin (or the controlling
// terminal when stdin is redirected), and only the shell code of an
// activate/deactivate on stdout.
func Run(cmd *cobra.Command, shellName string) error {
	cmd.SilenceUsage = true
	// With a shell that can run no code the TUI still opens: it manages
	// profiles and refuses to activate.
	kind, shellErr := shell.Resolve(shellName)
	var unsupported *shell.UnsupportedError
	if errors.As(shellErr, &unsupported) {
		kind = shell.Bash
	} else if shellErr != nil {
		return shellErr
	}
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	in, out, errOut := cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()

	opts := []tea.ProgramOption{tea.WithOutput(errOut)}
	if ctx := cmd.Context(); ctx != nil {
		opts = append(opts, tea.WithContext(ctx))
	}
	interactive := isTerminal(errOut)
	if _, isFile := errOut.(*os.File); isFile && !interactive {
		return errors.New("envmgr tui needs a terminal on stderr (stdout may be redirected)")
	}
	if interactive {
		// Default input: stdin when it is a terminal, else the controlling
		// terminal (Bubble Tea opens /dev/tty or CONIN$).
		opts = append(opts, tea.WithAltScreen())
	} else {
		// Non-file streams (tests): read keys from the given reader.
		opts = append(opts, tea.WithInput(in))
	}

	o := tuiapp.Options{
		Store:            store,
		Shell:            kind,
		ShellError:       shellErr,
		Lookup:           shell.OSLookup,
		StdoutIsTerminal: isTerminal(out),
		Tick:             tea.Tick,
	}
	// The Requests tab reads this machine's package requests (read-only) and
	// hands approve and reject to envmgr's own `packages pending` commands.
	if dir, err := remote.AgentDir(); err == nil {
		o.AgentDir = dir
	}
	if interactive {
		r := tuiapp.NewRenderer(errOut)
		// Query the terminal (colors, background) before Bubble Tea takes
		// over the input, so the answers do not race with key presses.
		r.ColorProfile()
		r.HasDarkBackground()
		st := tuiapp.NewStyles(r)
		o.Styles = &st
		o.Copy = tuiapp.SystemCopy(errOut)
		// "gopass setup" from the Secrets tab writes to this terminal (the
		// stderr file), never to stdout, which the shell evaluates.
		o.Terminal, _ = errOut.(*os.File)
		o.Installer = secretsInstaller(o.Terminal)
	}

	app := tuiapp.New(o)
	// Every exit path (quit, error, cancelled context, signal, panic) stops
	// the work still running, so no gopass outlives envmgr.
	shutdown := func() {
		if err := app.Shutdown(shutdownTimeout); err != nil {
			fmt.Fprintln(errOut, "envmgr: warning:", err)
		}
	}
	defer func() {
		if shutdown != nil {
			shutdown()
		}
	}()
	_, runErr := tea.NewProgram(app, opts...).Run()
	shutdown()
	shutdown = nil
	if runErr != nil {
		return runErr
	}
	res := app.Result()
	if res.Code == "" {
		return nil
	}
	if _, err := io.WriteString(out, res.Code); err != nil {
		return err
	}
	if res.Message != "" {
		fmt.Fprintln(errOut, res.Message)
	}
	return nil
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) error {
	return Run(cmd, c.shellName)
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "tui",
		Short: "Interactive terminal UI for profiles",
		Long: `Open the interactive terminal UI: browse, create and edit profiles and
activate or deactivate them.

The UI is drawn on stderr. A program cannot change its parent shell, so
activate/deactivate end the UI and print the shell code on stdout, exactly
like "envmgr use" / "envmgr deactivate". Start it so the shell evaluates it:

  bash/zsh:    eval "$(envmgr tui)"
  fish:        envmgr tui --shell fish | source
  PowerShell:  envmgr tui --shell powershell | Invoke-Expression
  cmd:         envmgr tui --shell cmd > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd"

When stdout is a terminal the UI shows the command to run (and can copy it)
instead of printing code. Quitting (q, esc, ctrl+c) prints nothing.

In the Profiles tab, s points a variable at a gopass secret (envmgr only
reads secrets). The Secrets tab (tab) checks gopass, its store and every
secret reference, tests reads without prompting (the value is thrown away),
and can hand the terminal to "gopass setup" or "gopass clone" when gopass has
no store yet.
The Requests tab lists the package requests the parent sent to this machine
that are still open (read only; its title counts those awaiting approval).
a hands the terminal to "envmgr packages pending approve <id>", which shows
the full review and asks; x to "envmgr packages pending reject <id>". Nothing
is installed from the UI itself.
Running "envmgr" with no arguments in a terminal opens the same UI.`,
		Args:          cobra.NoArgs,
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

func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}
