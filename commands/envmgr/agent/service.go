package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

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

func newAgentServiceInstallCmd() *cobra.Command {
	var mode string
	cmd := &cobra.Command{
		Use:          "install",
		Short:        "Install envmgr agent run as a background service",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !service.Supported(runtime.GOOS) {
				return fmt.Errorf("service install is not supported on %s", runtime.GOOS)
			}
			binPath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve binary path: %w", err)
			}
			binPath, err = filepath.EvalSymlinks(binPath)
			if err != nil {
				return fmt.Errorf("resolve symlinks: %w", err)
			}
			name := service.ServiceName(service.RoleAgent)
			dir, err := remote.AgentDir()
			if err != nil {
				return err
			}
			logFile := filepath.Join(dir, "service.log")
			cfg := service.Config{
				Name:       name,
				Role:       service.RoleAgent,
				BinaryPath: binPath,
				Args:       []string{"agent", "run"},
				LogFile:    logFile,
				Env:        map[string]string{"ENVMGR_HOME": os.Getenv("ENVMGR_HOME")},
				Mode:       service.Mode(mode),
			}
			mgr := service.NewManager("")
			if err := mgr.Install(cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "installed %s (%s)\n", name, runtime.GOOS)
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
			mgr := service.NewManager("")
			if err := mgr.Uninstall(name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "uninstalled %s\n", name)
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
			mgr := service.NewManager("")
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
