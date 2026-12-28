package agent

import (
	"errors"
	"fmt"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/agentproc"
	"github.com/andradev-io/environment-manager/internal/buildinfo"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// createServiceCommand builds `envmgr agent service` (install, uninstall,
// status) and attaches it to parent.
func createServiceCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	cmd := newGroup(parent, "service", "Install, uninstall or query the background service for envmgr agent run")
	cmd.AddCommand(
		newAgentServiceInstallCmd(),
		newAgentServiceUninstallCmd(),
		newAgentServiceStatusCmd(),
	)
	return cmd
}

// newServiceManager returns the manager the service commands use. It is a
// variable only so a test can stand in a service.FakeManager; production
// always uses the real manager of this OS.
var newServiceManager = func() service.Manager { return service.NewManager("") }

func newAgentServiceInstallCmd() *cobra.Command {
	mode := string(service.ModeLogin) // windows only; the others ignore it
	cmd := &cobra.Command{
		Use:          "install",
		Short:        "Install envmgr agent run as a background service",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service install is not supported on %s", runtime.GOOS)
			}
			switch service.Mode(mode) {
			case service.ModeLogin, service.ModeService:
			case service.ModeTask:
				return errors.New("the agent no longer runs as a scheduled task, which antivirus programs can block: leave --mode out")
			default:
				return fmt.Errorf("unknown --mode %q: login or service", mode)
			}
			// The log goes to the agent folder, never the parent folder.
			dir, err := remote.AgentDir()
			if err != nil {
				return err
			}
			// A set ENVMGR_HOME goes to the service as --home.
			cfg, err := service.InstallConfig(service.RoleAgent, dir, service.Mode(mode))
			if err != nil {
				return err
			}
			if runtime.GOOS == "darwin" {
				// launchd starts its own agent at once, and only one runs.
				if s, err := agentproc.Stop(dir, stopWait); err != nil && !errors.Is(err, agentproc.ErrNotRunning) {
					return stopError(s, err)
				}
			}
			mgr := newServiceManager()
			if err := mgr.Install(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "installed %s (%s)\n", cfg.Name, runtime.GOOS)
			if runtime.GOOS == "linux" {
				fmt.Fprintln(cmd.ErrOrStderr(), "note: run 'loginctl enable-linger $USER' to keep the service running after logout")
			}
			if runtime.GOOS == "windows" && cfg.Mode == service.ModeLogin {
				fmt.Fprintln(cmd.ErrOrStderr(), "the agent starts in the background when you sign in to Windows")
				if _, err := remote.LoadBinding(dir); err == nil {
					if err := startIn(cmd.ErrOrStderr(), dir, false, startWait); err != nil {
						return err
					}
				}
			}
			if buildinfo.IsDev() {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: this is a dev build; the service will stop working when the binary moves")
			}
			return nil
		},
	}
	if runtime.GOOS == "windows" {
		cmd.Flags().StringVar(&mode, "mode", string(service.ModeLogin), "login (start in the background at sign-in) or service (untried)")
	}
	return cmd
}

func newAgentServiceUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "uninstall",
		Short:        "Remove the envmgr agent run background service",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service uninstall is not supported on %s", runtime.GOOS)
			}
			name := service.ServiceName(service.RoleAgent)
			mgr := newServiceManager()
			if err := mgr.Uninstall(name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "uninstalled %s\n", name)
			if dir, err := remote.AgentDir(); err == nil {
				if _, running, err := agentproc.Read(dir); err == nil && running {
					fmt.Fprintln(cmd.ErrOrStderr(), "the agent still runs; stop it with: envmgr agent stop")
				}
			}
			return nil
		},
	}
}

func newAgentServiceStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "status",
		Short:        "Show whether the envmgr agent run service is installed and running",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service status is not supported on %s", runtime.GOOS)
			}
			name := service.ServiceName(service.RoleAgent)
			mgr := newServiceManager()
			s, err := mgr.Status(name)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !s.Installed {
				fmt.Fprintf(out, "%s: not installed\n", name)
				return nil
			}
			state := "stopped"
			if s.Mode == service.ModeLogin {
				dir, err := remote.AgentDir()
				if err != nil {
					return err
				}
				if _, s.Running, err = agentproc.Read(dir); err != nil {
					return err
				}
			}
			if s.Running {
				state = "running"
			}
			fmt.Fprintf(out, "%s: installed, %s\n", name, state)
			if s.Mode != "" {
				fmt.Fprintf(out, "mode: %s\n", s.Mode)
			}
			if !s.LastRun.IsZero() {
				fmt.Fprintf(out, "last run: %s\n", s.LastRun.Local().Format("2006-01-02 15:04:05"))
			}
			if s.Error != "" {
				fmt.Fprintf(out, "error: %s\n", s.Error)
			}
			return nil
		},
	}
}
