// Package mcp implements `envmgr mcp`: an MCP server over stdio for AI
// agents, read-only, that never returns values or secrets
// (.claude/plans/mcp-server.md). stdout carries protocol frames only; every
// log line goes to stderr.
package mcp

import (
	ctx "context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/buildinfo"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpview"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// knownGrants are the names --allow accepts. A grant only adds tools; it is
// never read from a tool's arguments.
var knownGrants = []string{"gopass", "hub"}

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	allow         []string
}

const long = `Serve envmgr to an AI agent over the Model Context Protocol (MCP), on stdin and
stdout. The client starts it; it stops when the client closes stdin or on an
interrupt or termination signal.

Every tool is read-only. Values and secrets are never returned: tools give
variable names, counts and flags. Text that came from files, servers or other
machines is returned under "untrusted".

Opt-in tools need a grant on the command line (repeat --allow or give a
comma list): gopass (tools that run gopass), hub (the parent's inventory of
child machines). Without a grant the tool is not offered. No tool uses
either grant yet: they are accepted and listed by envmgr_overview.

Each call has a deadline: ` + mcpserver.TimeoutEnv + ` (a Go duration, default 10s).

Client setup, for example Claude Code:

  claude mcp add --transport stdio envmgr -- envmgr mcp

Exit codes: 0 stopped (stdin closed or a stop signal), 1 the client sent
something that is not JSON-RPC, or envmgr's home could not be found, 2 bad
flags, arguments, grant names or ` + mcpserver.TimeoutEnv + `.`

// CreateCommand builds `envmgr mcp` and attaches it to parent.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	c := &commandDefinition{context: context, parentCommand: parentCommand}
	return c.createCommandDefinition()
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:   "mcp",
		Short: "Serve envmgr to AI agents over MCP (stdio, read-only, never values)",
		Long:  long,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return exitcode.New(exitcode.Refused, err)
			}
			return nil
		},
		// A leaf with no help path of its own: stdout is the protocol's.
		SilenceUsage: true,
		RunE:         c.runCommand,
	}
	command.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return exitcode.New(exitcode.Refused, err)
	})
	command.Flags().StringSliceVar(&c.allow, "allow", nil, "turn on opt-in tools: "+strings.Join(knownGrants, ", ")+" (repeat or comma list)")
	c.cmd = command
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, _ []string) error {
	parent := cmd.Context()
	if parent == nil {
		parent = ctx.Background()
	}
	return serve(parent, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), c.allow, os.Getenv)
}

// serve checks the grants and the deadline, builds the server and speaks MCP
// on in and out until in ends or a stop signal arrives.
func serve(parent ctx.Context, in io.Reader, out, errw io.Writer, allow []string, getenv func(string) string) error {
	grants, err := parseGrants(allow)
	if err != nil {
		return exitcode.New(exitcode.Refused, err)
	}
	timeout, err := mcpserver.TimeoutFromEnv(getenv)
	if err != nil {
		return exitcode.New(exitcode.Refused, err)
	}
	env, err := buildEnv(grants, getenv)
	if err != nil {
		return err
	}
	srv := mcpserver.New(mcpserver.Options{Version: buildinfo.Version, Timeout: timeout, Log: errw})
	registerTools(srv, env)

	sctx, release := stopOnSignals(parent)
	defer release()
	err = srv.Serve(sctx, in, out)
	if errors.Is(err, ctx.Canceled) {
		return nil // a stop signal (or the caller's cancel) is a clean stop
	}
	return err
}

// parseGrants checks --allow names: known names only, empty entries skipped.
func parseGrants(allow []string) (map[string]bool, error) {
	grants := map[string]bool{}
	for _, a := range allow {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if !slices.Contains(knownGrants, a) {
			return nil, fmt.Errorf("unknown grant %q for --allow; known grants: %s", a, strings.Join(knownGrants, ", "))
		}
		grants[a] = true
	}
	return grants, nil
}

// buildEnv builds the view every tool reads; a variable only so a test can
// hand serve its own Env.
var buildEnv = newEnv

// newEnv opens the read-only view of envmgr's state (ENVMGR_HOME or the
// default home). Nothing is created or written. The selector has no Warn
// writer (stdout belongs to the protocol) and the tools never call its sync
// path. The hosts file is $ENVMGR_HOSTS_FILE when set, else the system file
// (hosts.ResolvePath without a --file flag; "" lets the collector pick the
// system file and label it "system").
func newEnv(grants map[string]bool, getenv func(string) string) (mcpview.Env, error) {
	store, err := profile.NewStore()
	if err != nil {
		return mcpview.Env{}, fmt.Errorf("cannot find envmgr's home: %w", err)
	}
	return mcpview.Env{
		Store:       store,
		Selected:    selected.For(store),
		Home:        store.Dir,
		HostsPath:   getenv(hosts.EnvFile),
		ConfigCache: configsrc.Cache{Dir: store.Dir},
		Grants:      grants,
	}, nil
}

// signalNotify and signalStop are signal.Notify and signal.Stop, variables
// only so a test can deliver a stop signal by hand.
var (
	signalNotify = signal.Notify
	signalStop   = signal.Stop
)

var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// stopOnSignals returns a copy of parent cancelled by the first stop signal,
// and a release function that stops catching them and cancels the copy.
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
