package parent

import (
	"fmt"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/buildinfo"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// createServiceCommand builds `envmgr parent service` (install, uninstall,
// status) and attaches it to parent.
func createServiceCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	cmd := newGroup(parent, "service", "Install, uninstall or query the background service for envmgr parent serve")
	cmd.AddCommand(
		newServiceInstallCmd(service.RoleParent),
		newServiceUninstallCmd(service.RoleParent),
		newServiceStatusCmd(service.RoleParent),
	)
	return cmd
}

// newServiceManager returns the manager the service commands use. It is a
// variable only so a test can stand in a service.FakeManager; production
// always uses the real manager of this OS.
var newServiceManager = func() service.Manager { return service.NewManager("") }

// roleDir is the role's own folder, which holds its service log: the agent
// folder for the agent, so an agent service never writes into (or creates)
// the parent folder on a child.
func roleDir(role service.Role) (string, error) {
	if role == service.RoleAgent {
		return agent.AgentDir()
	}
	return agent.ParentDir()
}

func newServiceInstallCmd(role service.Role) *cobra.Command {
	var mode string
	cmd := &cobra.Command{
		Use:          "install",
		Short:        fmt.Sprintf("Install %s as a background service", role),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service install is not supported on %s", runtime.GOOS)
			}
			dir, err := roleDir(role)
			if err != nil {
				return err
			}
			// A set ENVMGR_HOME goes to the service as --home.
			cfg, err := service.InstallConfig(role, dir, service.Mode(mode))
			if err != nil {
				return err
			}
			mgr := newServiceManager()
			if err := mgr.Install(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "installed %s (%s)\n", cfg.Name, runtime.GOOS)
			if runtime.GOOS == "linux" {
				fmt.Fprintln(cmd.ErrOrStderr(), "note: run 'loginctl enable-linger $USER' to keep the service running after logout")
			}
			if buildinfo.IsDev() {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: this is a dev build; the service will stop working when the binary moves")
			}
			return nil
		},
	}
	if runtime.GOOS == "windows" {
		cmd.Flags().StringVar(&mode, "mode", "task", "task or service")
	}
	return cmd
}

func newServiceUninstallCmd(role service.Role) *cobra.Command {
	return &cobra.Command{
		Use:          "uninstall",
		Short:        fmt.Sprintf("Remove the %s background service", role),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service uninstall is not supported on %s", runtime.GOOS)
			}
			name := service.ServiceName(role)
			mgr := newServiceManager()
			if err := mgr.Uninstall(name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "uninstalled %s\n", name)
			return nil
		},
	}
}

func newServiceStatusCmd(role service.Role) *cobra.Command {
	return &cobra.Command{
		Use:          "status",
		Short:        fmt.Sprintf("Show whether the %s service is installed and running", role),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service status is not supported on %s", runtime.GOOS)
			}
			name := service.ServiceName(role)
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
