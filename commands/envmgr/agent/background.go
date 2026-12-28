package agent

// The agent in the background: `envmgr agent start` and `stop`, and what
// `envmgr join` does once this machine is enrolled.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/andradev-io/environment-manager/internal/agentproc"
	"github.com/andradev-io/environment-manager/internal/prompt"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/spf13/cobra"
)

// backgroundFlag marks the `agent run` that start launches: it writes to
// agent.log, as it has no terminal.
const backgroundFlag = "background"

// Seams (tests replace them): how the background agent is started, how long
// start waits for the connection, and how long stop waits for the end.
var (
	launch    = agentproc.Launch
	startWait = 15 * time.Second
	stopWait  = 15 * time.Second
)

func (c *commandDefinition) defineBackgroundCommands() {
	leaf := func(use, short string, run func(cmd *cobra.Command, dir string) error) *cobra.Command {
		command := &cobra.Command{
			Use: use, Short: short, Args: cobra.NoArgs, SilenceUsage: true,
			RunE: func(cmd *cobra.Command, _ []string) error {
				dir, err := c.deps.agentDir()
				if err != nil {
					return err
				}
				return run(cmd, dir)
			},
		}
		c.cmd.AddCommand(command)
		return command
	}
	var home string
	var noWait bool
	start := &cobra.Command{
		Use: "start", Short: "Connect to the parent in the background; the terminal stays free", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := service.UseHome(home); err != nil { // before anything reads the home
				return err
			}
			dir, err := c.deps.agentDir()
			if err != nil {
				return err
			}
			wait := startWait
			if noWait {
				wait = 0
			}
			return startIn(cmd.ErrOrStderr(), dir, false, wait)
		},
	}
	start.Flags().StringVar(&home, service.HomeFlag, "", service.HomeFlagUsage)
	start.Flags().BoolVar(&noWait, "no-wait", false, "do not wait for the connection")
	c.cmd.AddCommand(start)
	leaf("stop", "Stop the running agent of this machine (the parent stays bound)", func(cmd *cobra.Command, dir string) error {
		s, err := agentproc.Stop(dir, stopWait)
		if errors.Is(err, agentproc.ErrNotRunning) {
			fmt.Fprintln(cmd.ErrOrStderr(), "the agent is not running")
			return nil
		}
		if err != nil {
			return stopError(s, err)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "stopped the agent (pid %d); start it again with: envmgr agent start\n", s.PID)
		return nil
	})
}

func stopError(s agentproc.State, err error) error {
	if errors.Is(err, agentproc.ErrStillRunning) {
		return fmt.Errorf("the agent (pid %d) was asked to stop but is still busy; look again with `envmgr agent status`", s.PID)
	}
	return err
}

// StartBackground starts the agent for the binding `envmgr join` just saved,
// in place of one that still runs for an earlier binding, and returns once it
// is connected (or after startWait, while it keeps trying).
func StartBackground(cmd *cobra.Command) error {
	dir, err := remote.AgentDir()
	if err != nil {
		return err
	}
	return startIn(cmd.ErrOrStderr(), dir, true, startWait)
}

// startIn starts the background agent of the agent folder dir. replace stops
// one that runs already; without it that one is left alone. The parent's texts
// are printed through prompt.Printable.
func startIn(w io.Writer, dir string, replace bool, wait time.Duration) error {
	b, err := remote.LoadBinding(dir)
	if err != nil {
		return err
	}
	s, running, err := agentproc.Read(dir)
	if err != nil {
		return err
	}
	// An administrator terminal can give a running agent what it lacks.
	if running && !replace && !s.HostsEdits && s.HelperPID == 0 && canDrop() && remote.HasCap(b.Caps, remote.CapHosts) {
		fmt.Fprintf(w, "starting the agent again (pid %d ran without the rights to edit the hosts file)\n", s.PID)
		replace = true
	}
	if running && !replace {
		fmt.Fprintf(w, "already running (%s)\n", runningText(s))
		return nil
	}
	if running {
		if s, err := agentproc.Stop(dir, stopWait); err != nil && !errors.Is(err, agentproc.ErrNotRunning) {
			return stopError(s, err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"agent", "run", "--" + backgroundFlag}
	// A relative ENVMGR_HOME would name another folder there.
	home, err := service.HomeFromEnv()
	if err != nil {
		return err
	}
	if home != "" {
		args = append(args, "--"+service.HomeFlag, home)
	}
	child, err := launch(exe, args)
	if err != nil {
		return fmt.Errorf("the background agent did not start: %w (`envmgr agent run` runs it in this terminal)", err)
	}
	printGrantNotes(w, b, agentPrivileged())
	if wait <= 0 {
		fmt.Fprintln(w, "started in the background; see `envmgr agent status`")
		return nil
	}
	return waitConnected(w, dir, b, child, s.Instance, wait)
}

// waitConnected reports how the agent child fares: connected, not yet after
// wait (it keeps trying), or ended. before is the instance that wrote the
// state last: a state it left is not the child's, even with the same pid.
func waitConnected(w io.Writer, dir string, b *remote.Binding, child *agentproc.Child, before string, wait time.Duration) error {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	mine := func() (agentproc.State, bool) {
		s, _, err := agentproc.Read(dir)
		// An agent that dropped its administrator rights is another process,
		// and the one launched here is its hosts helper (runSplit).
		return s, err == nil && (s.PID == child.PID || s.HelperPID == child.PID) && s.Instance != before
	}
	for {
		select {
		case <-child.Exited:
			// Two starts at once: the other one's agent runs, which is fine.
			if s, running, err := agentproc.Read(dir); err == nil && running {
				fmt.Fprintf(w, "already running (%s)\n", runningText(s))
				return nil
			}
			detail := "it wrote no reason"
			if s, ok := mine(); ok && s.Detail != "" {
				detail = prompt.Printable(s.Detail)
			}
			return fmt.Errorf("the background agent ended: %s (log: %s)", detail, filepath.Join(dir, agentproc.LogFile))
		case <-tick.C:
			if s, ok := mine(); ok && s.Phase == agentproc.PhaseConnected {
				fmt.Fprintf(w, "connected to parent %s as %s; it keeps running in the background (pid %d), so you can close this terminal\n", quoted(b.Parent), quoted(b.Name), s.PID)
				if remote.HasCap(b.Caps, remote.CapHosts) && !s.HostsEdits {
					fmt.Fprintln(w, hostsOffHint)
				}
				fmt.Fprintln(w, "  envmgr agent status   see the connection\n  envmgr agent stop     stop it")
				return nil
			}
		case <-deadline.C:
			why := ""
			if s, ok := mine(); ok && s.Detail != "" {
				why = ": " + prompt.Printable(s.Detail)
			}
			fmt.Fprintf(w, "not connected yet%s\nit keeps trying in the background; see `envmgr agent status`\n", why)
			return nil
		}
	}
}

// runningText describes a running agent: how, since when and its connection.
func runningText(s agentproc.State) string {
	where := "in a terminal or as a service"
	if s.Background {
		where = "in the background"
	}
	text := fmt.Sprintf("%s, pid %d, since %s, %s", where, s.PID, s.StartedAt.Local().Format("2006-01-02 15:04"), prompt.Printable(s.Phase))
	if s.Detail != "" {
		text += ": " + prompt.Printable(s.Detail)
	}
	if s.Version != "" {
		text += ", envmgr " + prompt.Printable(s.Version)
	}
	return text
}

// runningLine is the value of `agent status`'s running line.
func runningLine(dir string) string {
	s, running, err := agentproc.Read(dir)
	switch {
	case err != nil:
		return "unknown (" + prompt.Printable(err.Error()) + ")"
	case running:
		return "yes (" + runningText(s) + ")"
	case s.Phase == agentproc.PhaseFailed && s.Detail != "":
		return "no (it ended: " + prompt.Printable(s.Detail) + ")"
	case s.Phase != "" && s.Phase != agentproc.PhaseStopped:
		return "no (it ended without a word: killed, or a crash, see " + agentproc.CrashFile + " in " + dir + "); start it with: envmgr agent start"
	}
	return "no; start it with: envmgr agent start"
}

// hostsLine is the hosts line of `agent status`, for a running agent whose
// parent may edit the hosts file.
func hostsLine(dir string, b *remote.Binding) string {
	s, running, err := agentproc.Read(dir)
	if err != nil || !running || !remote.HasCap(b.Caps, remote.CapHosts) {
		return ""
	}
	if s.HostsEdits {
		return "hosts edits: on\n"
	}
	return "hosts edits: off: " + hostsOffHint + "\n"
}
