package parent

import (
	ctx "context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"

	agent "github.com/andradev-io/environment-manager/internal/admin"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"

	// Register the web listener starter via init().
	_ "github.com/andradev-io/environment-manager/internal/web"
)

// parent serve [--addr 127.0.0.1:7777] [--web] [--web-addr 127.0.0.1:7780]
func createServeCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var addr string
	var webEnabled bool
	var webAddr string
	var webCert string
	var webKey string
	command := newLeaf(parent, "serve", "Run the hub that children connect to (foreground; Ctrl+C stops)", 0,
		func(cmd *cobra.Command, args []string) error {
			stderr := cmd.ErrOrStderr()
			if _, _, err := net.SplitHostPort(addr); err != nil {
				return fmt.Errorf("invalid --addr %q: %w", addr, err)
			}
			if !remote.IsLoopbackAddr(addr) {
				fmt.Fprintf(stderr, "WARNING: listening on non-loopback address %s. Anyone who can reach it can try join codes;\n"+
					"         restrict it with a firewall. Children need only outbound access to this port.\n", addr)
			}
			st, err := hubState()
			if err != nil {
				return err
			}
			if ai, err := remote.ReadAdminInfo(st.Dir()); err == nil {
				if c, err := remote.NewAdminClient(st.Dir()); err == nil {
					if _, err := c.Agents(); err == nil {
						return fmt.Errorf("a hub is already running (pid %d, %s)", ai.PID, ai.PublicAddr)
					}
				}
			}
			webCfg := remote.WebConfig{
				Enabled:  webEnabled,
				Addr:     webAddr,
				CertFile: webCert,
				KeyFile:  webKey,
			}
			if webCfg.Enabled {
				if _, _, err := net.SplitHostPort(webCfg.Addr); err != nil {
					return fmt.Errorf("invalid --web-addr %q: %w", webCfg.Addr, err)
				}
				if webCfg.CertFile != "" && webCfg.KeyFile == "" {
					return fmt.Errorf("--web-cert requires --web-key")
				}
				if webCfg.KeyFile != "" && webCfg.CertFile == "" {
					return fmt.Errorf("--web-key requires --web-cert")
				}
				if !remote.IsLoopbackAddr(webCfg.Addr) {
					creds, err := agent.LoadCreds(st.Dir())
					if err != nil || creds.TOTPSecret == "" {
						return fmt.Errorf("refusing to bind web listener to non-loopback address %s: run 'envmgr parent admin init' first", webCfg.Addr)
					}
				} else {
					fmt.Fprintf(stderr, "WARNING: web listener on loopback only; use --web-addr <lan-ip>:7780 after 'envmgr parent admin init' to expose on LAN\n")
				}
			}
			// Outgoing webhook notifier (phase D): constructed always, not only
			// with --web; every hub emit is nil-safe.
			notifier := webhooks.New(st.Dir(), remote.NewHubLogger(stderr))
			rh, err := remote.StartHub(remote.HubConfig{State: st, Logger: remote.NewHubLogger(stderr), Notifier: notifier}, addr, webCfg)
			if err != nil {
				notifier.Stop()
				return err
			}
			defer notifier.Stop()
			defer rh.Close()
			fmt.Fprintf(stderr, "envmgr parent hub listening on https://%s (profile operations only)\n", rh.PublicAddr)
			fmt.Fprintf(stderr, "certificate fingerprint (SHA-256): %s\n", rh.Identity.Fingerprint)
			fmt.Fprintf(stderr, "local admin API on https://%s (loopback only; credentials in %s)\n", rh.AdminAddr, st.Dir())
			if rh.WebAddr != "" {
				fmt.Fprintf(stderr, "admin panel on https://%s\n", rh.WebAddr)
			}
			if remote.IsLoopbackAddr(rh.PublicAddr) {
				fmt.Fprintln(stderr, "note: only children on this machine (or through a tunnel) can reach a loopback address; use --addr <lan-ip>:7777 for other machines")
			}
			fmt.Fprintln(stderr, "invite a child with: envmgr parent invite --name <child>")

			sigCtx, stop := signal.NotifyContext(ctx.Background(), os.Interrupt)
			defer stop()
			select {
			case err := <-rh.Done():
				if errors.Is(err, http.ErrServerClosed) {
					return nil
				}
				return err
			case <-sigCtx.Done():
				fmt.Fprintln(stderr, "shutting down")
				return nil
			}
		})
	command.Flags().StringVar(&addr, "addr", remote.DefaultAddr, "listen address host:port (non-loopback prints a warning)")
	command.Flags().BoolVar(&webEnabled, "web", false, "enable the admin panel web listener")
	command.Flags().StringVar(&webAddr, "web-addr", "127.0.0.1:7780", "web listener address host:port")
	command.Flags().StringVar(&webCert, "web-cert", "", "TLS certificate file for the web listener (default: reuse hub identity cert)")
	command.Flags().StringVar(&webKey, "web-key", "", "TLS private key file for the web listener (required with --web-cert)")
	return command
}
