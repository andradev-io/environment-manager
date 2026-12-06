package parent

import (
	stdctx "context"
	"fmt"
	"os"
	"syscall"

	"github.com/andradev-io/environment-manager/internal/admin"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/prompt"
	envctx "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func createAdminCommand(_ *envctx.EnvContext, parent *cobra.Command) *cobra.Command {
	command := &cobra.Command{
		Use:   "admin",
		Short: "Manage admin panel credentials",
	}
	createAdminInitCommand(command)
	return command
}

func createAdminInitCommand(parent *cobra.Command) {
	var force bool
	command := newLeaf(parent, "init", "Initialize admin panel credentials (password, TOTP, recovery codes)", 0,
		func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			st, err := hubState()
			if err != nil {
				return err
			}
			dir := st.Dir()

			// Refuse if hub is running.
			if ai, err := agent.ReadAdminInfo(dir); err == nil {
				if processAlive(ai.PID) {
					return fmt.Errorf("a hub is running (pid %d); stop it before initializing admin credentials", ai.PID)
				}
			}

			// Refuse if creds exist without --force.
			if admin.CredsExist(dir) && !force {
				return fmt.Errorf("admin credentials already exist at %s; use --force to overwrite", dir)
			}
			if force && admin.CredsExist(dir) {
				if err := os.Remove(dir + "/admin-creds.json"); err != nil {
					return fmt.Errorf("removing existing credentials: %w", err)
				}
			}

			// Prompt for password.
			reader := prompt.NewReader(os.Stdin)
			sr := prompt.NewSecretReader(reader, stderr)

			password, err := sr.ReadSecret(stdctx.Background(), "Admin password (min 12 characters)")
			if err != nil {
				return fmt.Errorf("reading password: %w", err)
			}
			if len(password) < 12 {
				return fmt.Errorf("password must be at least 12 characters")
			}

			confirm, err := sr.ReadSecret(stdctx.Background(), "Confirm password")
			if err != nil {
				return fmt.Errorf("reading confirmation: %w", err)
			}
			if password != confirm {
				return fmt.Errorf("passwords do not match")
			}

			// Generate credentials.
			codes, err := admin.InitCreds(dir, password)
			if err != nil {
				return err
			}

			// Load back to get the TOTP secret for QR display.
			creds, err := admin.LoadCreds(dir)
			if err != nil {
				return err
			}

			hostname, _ := os.Hostname()
			if hostname == "" {
				hostname = "envmgr"
			}
			uri := admin.GenerateQRURI(hostname, creds.TOTPSecret)

			fmt.Fprintln(stderr, "\nScan this QR code with your authenticator app:")
			if err := admin.RenderTerminal(stderr, uri); err != nil {
				fmt.Fprintf(stderr, "QR rendering failed: %v\n", err)
			}

			fmt.Fprintln(stderr, "\nRecovery codes (store securely; each works once):")
			for _, c := range codes {
				fmt.Fprintf(stderr, "  %s\n", admin.FormatRecoveryCode(c))
			}

			fmt.Fprintf(stderr, "\nAdmin credentials written to %s/admin-creds.json\n", dir)
			fmt.Fprintln(stderr, "Start the web panel with: envmgr parent serve --web")
			return nil
		})
	command.Flags().BoolVar(&force, "force", false, "overwrite existing credentials")
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil
}