// Package agent implements `envmgr agent`: the child side that runs the loop
// connecting this machine to its single parent.
package agent

import (
	ctx "context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/andradev-io/environment-manager/types"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr agent"})
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "agent",
		Short: "Run or inspect this machine's connection to its parent",
		Long: `This machine as a child: it dials its single parent (set by ` + "`envmgr join <code>`" + `),
waits for profile operations and runs only those against the local profile store.
No port is opened and no command can be executed through it.`,
		Run: c.runCommand,
	}
	c.cmd = command
	c.defineFlags()
	c.defineSubCommands()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) defineSubCommands() {
	// The service group attaches itself through newGroup: a group that is only
	// returned is unreachable, and `envmgr agent service install` then fails
	// as an unknown command of `agent`.
	createServiceCommand(c.context, c.cmd)
	leaf := func(use, short string, run func(cmd *cobra.Command, args []string) error) *cobra.Command {
		command := &cobra.Command{
			Use: use, Short: short, Args: cobra.NoArgs, SilenceUsage: true, RunE: run,
		}
		helpers.CobraHelper.AddCommandToParent(command, c.cmd)
		return command
	}
	var runHome string
	run := leaf("run", "Connect to the parent and serve its requests (foreground; Ctrl+C stops)", func(cmd *cobra.Command, args []string) error {
		// First, before anything reads the home: the installed service
		// passes --home (a Windows task has no environment).
		if err := service.UseHome(runHome); err != nil {
			return err
		}
		b, err := loadBinding()
		if err != nil {
			return err
		}
		return RunLoop(cmd, b)
	})
	run.Flags().StringVar(&runHome, service.HomeFlag, "", service.HomeFlagUsage)
	leaf("status", "Show the parent this machine is bound to and whether it accepts us", func(cmd *cobra.Command, args []string) error {
		b, err := loadBinding()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		caps := "none"
		if len(b.Caps) > 0 {
			caps = strings.Join(b.Caps, ",")
		}
		fmt.Fprintf(out, "parent:      %s (%s)\nname:        %s\nrole:        %s\ncaps:        %s\nfingerprint: %s\nenrolled:    %s\n",
			b.Parent, b.Addr, b.Name, b.Role, caps, b.Fingerprint, b.EnrolledAt.Local().Format("2006-01-02 15:04"))
		a, err := remote.NewAgent(b, nil, nil)
		if err != nil {
			return err
		}
		c, cancel := ctx.WithTimeout(ctx.Background(), 10*time.Second)
		defer cancel()
		switch _, err := a.Ping(c); {
		case err == nil:
			fmt.Fprintln(out, "connected:   yes (credential accepted)")
		case errors.Is(err, remote.ErrRevoked):
			fmt.Fprintln(out, "connected:   no (revoked by the parent)")
		default:
			fmt.Fprintf(out, "connected:   no (%v)\n", err)
		}
		return nil
	})
	leaf("leave", "Forget the parent (deletes the local credential; tells the parent best-effort)", func(cmd *cobra.Command, args []string) error {
		dir, err := remote.AgentDir()
		if err != nil {
			return err
		}
		b, err := remote.LoadBinding(dir)
		if err != nil {
			return err
		}
		if a, err := remote.NewAgent(b, nil, nil); err == nil {
			c, cancel := ctx.WithTimeout(ctx.Background(), 5*time.Second)
			if err := a.Leave(c); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "could not notify the parent (%v); it can still `envmgr parent revoke %s`\n", err, b.Name)
			}
			cancel()
		}
		if err := remote.RemoveBinding(dir); err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "left parent %s\n", b.Parent)
		return nil
	})
}

func (c *commandDefinition) defineFlags() {
}

// CreateCommand builds `envmgr agent` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
	}
	return command.createCommandDefinition()
}

// newGroup builds a command that only holds subcommands and attaches it to
// parent (the same helper as in commands/envmgr/parent).
func newGroup(parent *cobra.Command, use, short string) *cobra.Command {
	command := &cobra.Command{
		Use:          use,
		Short:        short,
		SilenceUsage: true,
		RunE:         runGroup,
	}
	helpers.CobraHelper.AddCommandToParent(command, parent)
	return command
}

// runGroup is what a command that only holds subcommands runs: its help, or
// an error for a misspelled subcommand, so a script cannot take
// `agent service instal` for an install. Cobra skips the argument check of a
// command that cannot run, so a group must be runnable for the root's own
// unknown-subcommand check to reach it; this also covers the group when it is
// built without that root, as in this package's tests.
func runGroup(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown command %q for %q; run '%s --help' for usage", args[0], cmd.CommandPath(), cmd.CommandPath())
	}
	return cmd.Help()
}

func loadBinding() (*remote.Binding, error) {
	dir, err := remote.AgentDir()
	if err != nil {
		return nil, err
	}
	return remote.LoadBinding(dir)
}

// signalNotify and signalStop are signal.Notify and signal.Stop. They are
// variables only so a test can stand in for the system and deliver a stop
// signal by hand; production always uses the os/signal functions.
var (
	signalNotify = signal.Notify
	signalStop   = signal.Stop
)

// stopOnSignals returns a copy of parent that is cancelled when the first of
// stopSignals (stopsignals_*.go) arrives, and a release function that stops
// catching them and cancels the copy. Until release runs the signals do not
// end the process. It is signal.NotifyContext, wired through signalNotify.
func stopOnSignals(parent ctx.Context) (ctx.Context, func()) {
	notify, stop := signalNotify, signalStop
	c, cancel := ctx.WithCancel(parent)
	ch := make(chan os.Signal, 1)
	notify(ch, stopSignals...)
	go func() {
		select {
		case <-ch:
			cancel()
		case <-c.Done():
		}
	}()
	return c, func() {
		stop(ch)
		cancel()
	}
}

// RunLoop runs the child loop for b in the foreground. It returns nil once
// Ctrl+C or a service stop (SIGTERM; stopsignals_*.go) ends it, and
// remote.ErrRevoked when the parent revokes this machine.
func RunLoop(cmd *cobra.Command, b *remote.Binding) error {
	stderr := cmd.ErrOrStderr()
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	a, err := remote.NewAgent(b, store, log.New(stderr, "envmgr agent: ", log.LstdFlags))
	if err != nil {
		return err
	}
	a.OnState = func(s string) { fmt.Fprintf(stderr, "envmgr agent: %s\n", s) }
	base := cmd.Context()
	if base == nil {
		base = ctx.Background()
	}
	sigCtx, release := stopOnSignals(base)
	defer release()
	fmt.Fprintf(stderr, "connecting to parent %s (%s) as %q, role %s; Ctrl+C stops\n", b.Parent, b.Addr, b.Name, b.Role)
	if remote.HasCap(b.Caps, remote.CapHosts) {
		fmt.Fprintf(stderr, "this parent may edit the envmgr block of the hosts file %s\n", a.HostsFile)
	}
	if err := a.Run(sigCtx); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "stopped")
	return nil
}
