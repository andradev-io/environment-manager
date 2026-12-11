package parent

import (
	ctx "context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"

	agent "github.com/andradev-io/environment-manager/internal/admin"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"

	// Register the web listener starter via init().
	_ "github.com/andradev-io/environment-manager/internal/web"
)

// serveNotifier is what parent serve needs from the outgoing webhook
// notifier: the hub emits into it and serve stops it on the way out.
type serveNotifier interface {
	webhooks.Notifier
	Stop()
}

// newServeNotifier builds the notifier parent serve runs. It is a variable
// only so a test can watch when serve stops it; production always uses
// webhooks.New, whose notifier is also the webhooks.Resender the web API
// finds through Hub.Notifier.
var newServeNotifier = func(parentDir string, logger *log.Logger) serveNotifier {
	return webhooks.New(parentDir, logger)
}

// servedHub is the running hub of parent serve and the webhook notifier wired
// into it.
type servedHub struct {
	*remote.RunningHub
	notifier serveNotifier
}

// startServedHub starts the hub with its outgoing webhook notifier. The
// notifier is built always, not only with --web: the hub itself emits the
// machine and operation events, and every emit point is nil-safe anyway.
func startServedHub(st *remote.HubState, addr string, webCfg remote.WebConfig, logger *log.Logger) (*servedHub, error) {
	n := newServeNotifier(st.Dir(), logger)
	rh, err := remote.StartHub(remote.HubConfig{State: st, Logger: logger, Notifier: n}, addr, webCfg)
	if err != nil {
		n.Stop()
		return nil, err
	}
	return &servedHub{RunningHub: rh, notifier: n}, nil
}

// stop closes the listeners first, so no new request or child poll can emit
// an event, then stops the notifier, which ends its deliveries (an event a
// request still in flight emits after that is dropped). It returns when both
// are down.
func (s *servedHub) stop() {
	_ = s.Close()
	s.notifier.Stop()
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

// parent serve [--addr 127.0.0.1:7777] [--web] [--web-addr 127.0.0.1:7780] [--home <dir>]
func createServeCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var addr string
	var webEnabled bool
	var webAddr string
	var webCert string
	var webKey string
	var home string
	command := newLeaf(parent, "serve", "Run the hub that children connect to (foreground; Ctrl+C stops)", 0,
		func(cmd *cobra.Command, args []string) error {
			// First, before anything reads the home: the installed
			// service passes --home (a Windows task has no environment).
			if err := service.UseHome(home); err != nil {
				return err
			}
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
			// One logger for the hub and the notifier: both write to stderr.
			hub, err := startServedHub(st, addr, webCfg, remote.NewHubLogger(stderr))
			if err != nil {
				return err
			}
			defer hub.stop()
			fmt.Fprintf(stderr, "envmgr parent hub listening on https://%s (profile operations only)\n", hub.PublicAddr)
			fmt.Fprintf(stderr, "certificate fingerprint (SHA-256): %s\n", hub.Identity.Fingerprint)
			fmt.Fprintf(stderr, "local admin API on https://%s (loopback only; credentials in %s)\n", hub.AdminAddr, st.Dir())
			if hub.WebAddr != "" {
				fmt.Fprintf(stderr, "admin panel on https://%s\n", hub.WebAddr)
			}
			if remote.IsLoopbackAddr(hub.PublicAddr) {
				fmt.Fprintln(stderr, "note: only children on this machine (or through a tunnel) can reach a loopback address; use --addr <lan-ip>:7777 for other machines")
			}
			fmt.Fprintln(stderr, "invite a child with: envmgr parent invite --name <child>")

			// Ctrl+C or a service stop (SIGTERM; stopsignals_*.go) stops
			// the hub, and so does the end of the command's context (a
			// test, or an embedding caller).
			base := cmd.Context()
			if base == nil {
				base = ctx.Background()
			}
			sigCtx, release := stopOnSignals(base)
			// Deferred after hub.stop, so it runs first: the signals are let
			// go as the stop begins, and a second one ends the process at
			// once instead of waiting for the hub to close.
			defer release()
			select {
			case err := <-hub.Done():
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
	command.Flags().StringVar(&home, service.HomeFlag, "", service.HomeFlagUsage)
	return command
}
