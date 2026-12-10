// Package agent implements `envmgr agent`: the child side that runs the loop
// connecting this machine to its single parent.
package agent

import (
	ctx "context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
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
	deps          deps
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, args []string) {
	helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr agent"})
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "agent",
		Short: "Run or inspect this machine's connection to its parent",
		Long: `This machine as a child: it dials its single parent (set by ` + "`envmgr join <code>`" + `),
waits for profile operations and runs only those against the local profile store,
plus dotfiles operations on the registered dotfiles repository once you allow them
here with ` + "`envmgr agent allow dotfiles`" + ` (` + "`envmgr agent deny dotfiles`" + ` takes it back).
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
		dir, err := c.deps.agentDir()
		if err != nil {
			return err
		}
		b, err := remote.LoadBinding(dir)
		if err != nil {
			return err
		}
		return runLoopIn(cmd, dir, b)
	})
	run.Flags().StringVar(&runHome, service.HomeFlag, "", service.HomeFlagUsage)
	leaf("status", "Show the parent this machine is bound to, what it may do and whether it accepts us", c.runStatus)
	leaf("leave", "Forget the parent (deletes the local credential and allowances; tells the parent best-effort)", c.runLeave)
	c.defineLocalCapCommands()
}

// runStatus is `envmgr agent status` (stdout). Every field the parent
// supplied is printed through prompt.Printable: its label, the address, the
// name it gave this machine and the text of an error it answered.
func (c *commandDefinition) runStatus(cmd *cobra.Command, args []string) error {
	dir, err := c.deps.agentDir()
	if err != nil {
		return err
	}
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	caps := "none"
	if len(b.Caps) > 0 {
		caps = strings.Join(b.Caps, ",")
	}
	fmt.Fprintf(out, "parent:      %s (%s)\nname:        %s\nrole:        %s\ncaps:        %s\nallowed:     %s\nfingerprint: %s\nenrolled:    %s\n",
		prompt.Printable(b.Parent), prompt.Printable(b.Addr), prompt.Printable(b.Name), prompt.Printable(string(b.Role)),
		prompt.Printable(caps), allowedText(b), b.Fingerprint, b.EnrolledAt.Local().Format("2006-01-02 15:04"))
	a, err := remote.NewAgent(b, nil, nil)
	if err != nil {
		return err
	}
	pctx, cancel := ctx.WithTimeout(ctx.Background(), 10*time.Second)
	defer cancel()
	switch info, err := a.Ping(pctx); {
	case err == nil:
		fmt.Fprintln(out, "connected:   yes (credential accepted)")
		for _, al := range b.Allowed {
			if !remote.HasCap(info.Caps, al.Cap) {
				fmt.Fprintf(out, "note:        the parent no longer lists %s; the running agent removes the local allowance at its next check\n", al.Cap)
			}
		}
	case errors.Is(err, remote.ErrRevoked):
		fmt.Fprintln(out, "connected:   no (revoked by the parent)")
	default:
		fmt.Fprintf(out, "connected:   no (%s)\n", prompt.Printable(err.Error()))
	}
	return nil
}

// allowedText lists the local allowances of b with their since, or "none".
func allowedText(b *remote.Binding) string {
	if len(b.Allowed) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(b.Allowed))
	for _, al := range b.Allowed {
		parts = append(parts, fmt.Sprintf("%s (since %s)", al.Cap, al.Since.Local().Format("2006-01-02 15:04")))
	}
	return strings.Join(parts, ", ")
}

// runLeave is `envmgr agent leave`: tell the parent best-effort, then remove
// parent.json (and with it the local allowances) under the binding lock.
// Output goes to stderr, the parent's texts through prompt.Printable. When
// the lock stays busy, its error says whether the parent was told.
func (c *commandDefinition) runLeave(cmd *cobra.Command, args []string) error {
	stderr := cmd.ErrOrStderr()
	dir, err := c.deps.agentDir()
	if err != nil {
		return err
	}
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return err
	}
	told := false
	if a, err := remote.NewAgent(b, nil, nil); err == nil {
		lctx, cancel := ctx.WithTimeout(ctx.Background(), 5*time.Second)
		if err := a.Leave(lctx); err != nil {
			fmt.Fprintf(stderr, "could not notify the parent (%s); it can still `envmgr parent revoke %s`\n", prompt.Printable(err.Error()), prompt.Printable(b.Name))
		} else {
			told = true
		}
		cancel()
	}
	if err := remote.RemoveBinding(dir); err != nil {
		if errors.Is(err, remote.ErrBindingBusy) {
			return &leaveBusyError{told: told}
		}
		return err
	}
	if len(b.Allowed) > 0 {
		fmt.Fprintf(stderr, "left parent %s; the local allowances (%s) went with the binding\n", quoted(b.Parent), allowedCaps(b))
		return nil
	}
	fmt.Fprintf(stderr, "left parent %s\n", quoted(b.Parent))
	return nil
}

// leaveBusyError is leave's error when the binding lock stayed busy, so
// parent.json stays. It is leave's own text, in place of RemoveBinding's,
// which cannot know whether the parent was told; errors.Is sees
// remote.ErrBindingBusy.
type leaveBusyError struct{ told bool }

func (e *leaveBusyError) Error() string {
	if e.told {
		return "the parent was told; another envmgr is changing this machine's parent binding, so the local binding stays: run `envmgr agent leave` again to remove it"
	}
	return "the parent was not told; another envmgr is changing this machine's parent binding, so the local binding stays: run `envmgr agent leave` again"
}

func (e *leaveBusyError) Is(target error) bool { return target == remote.ErrBindingBusy }

func allowedCaps(b *remote.Binding) string {
	caps := make([]string, 0, len(b.Allowed))
	for _, al := range b.Allowed {
		caps = append(caps, al.Cap)
	}
	return strings.Join(caps, ", ")
}

func (c *commandDefinition) defineFlags() {
}

// CreateCommand builds `envmgr agent` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	return newCommand(context, parentCommand, defaultDeps())
}

func newCommand(context *context.EnvContext, parentCommand *cobra.Command, d deps) *cobra.Command {
	command := &commandDefinition{
		context:       context,
		parentCommand: parentCommand,
		deps:          d,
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

// Seams of the loop (tests replace them): how the agent runs, and how the
// loop learns whether this process is privileged.
var (
	runAgent         = func(c ctx.Context, a *remote.Agent) error { return a.Run(c) }
	detectPrivileged = remote.DetectPrivileged
)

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
// remote.ErrRevoked when the parent revokes this machine. b is the binding
// saved in the agent folder (remote.AgentDir), as `envmgr join` leaves it.
func RunLoop(cmd *cobra.Command, b *remote.Binding) error {
	dir, err := remote.AgentDir()
	if err != nil {
		return err
	}
	return runLoopIn(cmd, dir, b)
}

// runLoopIn is RunLoop for the binding b read from the agent folder dir. The
// agent's BindingDir is dir: every dotfiles job reads parent.json there
// again and needs this binding's credential plus the local allowance, and
// the reconcile narrows the allowances there. Privileged is detected here,
// at agent start: a privileged agent refuses every dotfiles job and every
// package request. The start-up lines say what each allowed local grant
// (dotfiles, packages) means for this agent.
//
// Everything goes to stderr. The parent's texts (its label and the address
// in the connect line; whatever the agent logs or reports, which can hold an
// error text the parent answered) are escaped with prompt.Printable.
func runLoopIn(cmd *cobra.Command, dir string, b *remote.Binding) error {
	stderr := cmd.ErrOrStderr()
	store, err := profile.NewStore()
	if err != nil {
		return err
	}
	a, err := remote.NewAgent(b, store, log.New(printableLines{w: stderr}, "envmgr agent: ", log.LstdFlags))
	if err != nil {
		return err
	}
	a.BindingDir = dir
	a.Privileged = detectPrivileged()
	a.OnState = func(s string) { fmt.Fprintf(stderr, "envmgr agent: %s\n", prompt.Printable(s)) }
	base := cmd.Context()
	if base == nil {
		base = ctx.Background()
	}
	sigCtx, release := stopOnSignals(base)
	defer release()
	fmt.Fprintf(stderr, "connecting to parent %s (%s) as %s, role %s; Ctrl+C stops\n", quoted(b.Parent), prompt.Printable(b.Addr), quoted(b.Name), prompt.Printable(string(b.Role)))
	if remote.HasCap(b.Caps, remote.CapHosts) {
		fmt.Fprintf(stderr, "this parent may edit the envmgr block of the hosts file %s\n", a.HostsFile)
	}
	if b.Allows(remote.CapDotfiles) {
		switch {
		case a.Privileged:
			fmt.Fprintln(stderr, "dotfiles control is allowed here, but this agent runs as root, elevated or as a service, so it refuses every dotfiles job")
		case b.Role == remote.RoleReadWrite:
			fmt.Fprintln(stderr, "this parent may check, pull, link and unlink the registered dotfiles repository (`envmgr agent deny dotfiles` to undo)")
		default: // read-only: every dotfiles job but the status is refused
			fmt.Fprintln(stderr, "this parent may only check the registered dotfiles repository, as the binding is read-only (`envmgr agent deny dotfiles` to undo)")
		}
	}
	if b.Allows(remote.CapPackages) {
		switch {
		case a.Privileged:
			fmt.Fprintln(stderr, "package requests are allowed here, but this agent runs as root, elevated or as a service, so it refuses every package request")
		case b.Role == remote.RoleReadWrite:
			fmt.Fprintln(stderr, "this parent may ask this machine for packages; nothing is installed until you approve a request here with `envmgr packages pending approve` (`envmgr agent deny packages` to undo)")
		default: // read-only: options are answered, every request is refused
			fmt.Fprintln(stderr, "this parent may only see the package groups and catalog names here, as the binding is read-only; it cannot ask for packages (`envmgr agent deny packages` to undo)")
		}
	}
	if err := runAgent(sigCtx, a); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "stopped")
	return nil
}

// printableLines escapes each line written to it with prompt.Printable, the
// newline that ends it kept. The agent's log goes through it: a log line can
// carry an error text the parent answered.
type printableLines struct{ w io.Writer }

func (p printableLines) Write(b []byte) (int, error) {
	s := string(b)
	nl := strings.HasSuffix(s, "\n")
	out := prompt.Printable(strings.TrimSuffix(s, "\n"))
	if nl {
		out += "\n"
	}
	if _, err := io.WriteString(p.w, out); err != nil {
		return 0, err
	}
	return len(b), nil
}
