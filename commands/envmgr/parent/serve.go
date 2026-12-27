package parent

import (
	ctx "context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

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
func startServedHub(st *remote.HubState, addr, inviteAddr string, webCfg remote.WebConfig, logger *log.Logger) (*servedHub, error) {
	n := newServeNotifier(st.Dir(), logger)
	rh, err := remote.StartHub(remote.HubConfig{State: st, Logger: logger, Notifier: n, InviteAddr: inviteAddr}, addr, webCfg)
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

// parent serve [--addr 127.0.0.1:7777] [--addr-public <host:port>] [--web] [--web-addr 127.0.0.1:7780] [--web-behind-proxy <ip>] [--home <dir>]
func createServeCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	var addr, addrPublic string
	var webEnabled bool
	var webAddr string
	var webCert string
	var webKey string
	var webProxies []string
	var home string
	var noSetup bool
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
			if addrPublic != "" {
				if err := remote.ValidAddress(addrPublic); err != nil {
					return fmt.Errorf("invalid --addr-public: %w", err)
				}
				if remote.IsUnspecifiedAddr(addrPublic) {
					return fmt.Errorf("invalid --addr-public %q: a child cannot dial it; use a name or IP address of this machine", addrPublic)
				}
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
			if err := prepareAdminID(st.Dir()); err != nil {
				return err
			}
			webCfg := remote.WebConfig{
				Enabled:  webEnabled,
				Addr:     webAddr,
				CertFile: webCert,
				KeyFile:  webKey,
				Setup:    !noSetup,
			}
			webNonLoopback := false
			if !webEnabled && cmd.Flags().Changed("web-behind-proxy") {
				return fmt.Errorf("--web-behind-proxy needs --web")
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
				if cmd.Flags().Changed("web-behind-proxy") {
					if webCfg.CertFile != "" {
						return fmt.Errorf("--web-behind-proxy serves plain http and uses no certificate; drop --web-cert and --web-key")
					}
					if !cmd.Flags().Changed("web-addr") {
						return fmt.Errorf("--web-behind-proxy needs --web-addr: the address the proxy connects to, for example <lan-ip>:80, or a free port such as 127.0.0.1:8081 when the proxy runs on this machine")
					}
					if webCfg.Proxies, err = remote.ParseWebProxies(webProxies); err != nil {
						return fmt.Errorf("invalid --web-behind-proxy: %w", err)
					}
					if len(webCfg.Proxies) == 0 {
						return fmt.Errorf("--web-behind-proxy needs the proxy's address")
					}
				}
				behindProxy := len(webCfg.Proxies) > 0
				// Behind a proxy the panel is reachable from wherever the
				// proxy is, so the rules of a non-loopback address hold.
				webNonLoopback = behindProxy || !serveIsLoopback(webCfg.Addr)
				where := "non-loopback address " + webCfg.Addr
				if behindProxy {
					where = webCfg.Addr + " for a reverse proxy"
				}
				if err := webBindRule(st.Dir(), where, webNonLoopback, noSetup); err != nil {
					return err
				}
				if behindProxy && !serveIsLoopback(webCfg.Addr) {
					fmt.Fprintf(stderr, "WARNING: the admin panel speaks plain http on %s; passwords and codes cross the network between the proxy and this machine unencrypted\n", webCfg.Addr)
				}
				if !webNonLoopback {
					fmt.Fprintf(stderr, "WARNING: web listener on loopback only; use --web-addr <lan-ip>:7780 to expose it on the LAN (finish the admin setup first)\n")
				}
			}
			// One logger for the hub and the notifier: both write to stderr.
			hub, err := startServedHub(st, addr, addrPublic, webCfg, remote.NewHubLogger(stderr))
			if err != nil {
				return err
			}
			defer hub.stop()
			fmt.Fprintf(stderr, "envmgr parent hub listening on https://%s (profile operations only)\n", hub.PublicAddr)
			fmt.Fprintf(stderr, "certificate fingerprint (SHA-256): %s\n", hub.Identity.Fingerprint)
			fmt.Fprintf(stderr, "local admin API on https://%s (loopback only; credentials in %s)\n", hub.AdminAddr, st.Dir())
			var setup remote.SetupHandle
			panelHost := hub.WebAddr
			if hub.WebAddr != "" {
				behindProxy := len(webCfg.Proxies) > 0
				if behindProxy {
					panelHost = proxiedPanelHost
				}
				setup = printSetupCode(stderr, hub.Setup(), panelHost)
				if behindProxy {
					fmt.Fprintf(stderr, "admin panel on http://%s, answering only the proxy (%s)\n", hub.WebAddr, strings.Join(webProxies, ", "))
				} else {
					fmt.Fprintf(stderr, "admin panel on https://%s\n", hub.WebAddr)
				}
			}
			if addrPublic != "" {
				fmt.Fprintf(stderr, "invites tell children to dial %s\n", addrPublic)
			} else if remote.IsLoopbackAddr(hub.PublicAddr) {
				fmt.Fprintln(stderr, "note: only children on this machine (or through a tunnel) can reach a loopback address; use --addr <lan-ip>:7777 for other machines")
			}
			fmt.Fprintln(stderr, "invite a child with: envmgr parent invite --name <child>")
			if setup != nil {
				// serve alone prints the setup warning and the close line;
				// the watcher is stopped and gone before serve returns.
				stopWatch := watchSetup(stderr, setup, panelHost, webNonLoopback)
				defer stopWatch()
			}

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
	command.Flags().StringVar(&addrPublic, "addr-public", "", "host:port children dial, put in every new invite (default: the listen address)")
	command.Flags().BoolVar(&webEnabled, "web", false, "enable the admin panel web listener")
	command.Flags().StringVar(&webAddr, "web-addr", "127.0.0.1:7780", "web listener address host:port")
	command.Flags().StringVar(&webCert, "web-cert", "", "TLS certificate file for the web listener (default: reuse hub identity cert)")
	command.Flags().StringVar(&webKey, "web-key", "", "TLS private key file for the web listener (required with --web-cert)")
	command.Flags().StringSliceVar(&webProxies, "web-behind-proxy", nil, "serve the panel as plain http for a reverse proxy at this IP or range (repeatable); every other address is refused")
	command.Flags().BoolVar(&noSetup, "no-setup", false, "do not offer the first-run setup page; create the admin with 'envmgr parent admin init'")
	command.Flags().StringVar(&home, service.HomeFlag, "", service.HomeFlagUsage)
	return command
}

// proxiedPanelHost stands for the panel's host in serve's lines when a proxy
// is in front: the hub does not know the name the proxy serves it under.
const proxiedPanelHost = "<the panel's name on your proxy>"

// serveIsLoopback is remote.IsLoopbackAddr; a variable only so a test can
// run the non-loopback rules of section 15.8 on a loopback listener (no test
// ever listens beyond loopback).
var serveIsLoopback = remote.IsLoopbackAddr

// ensureAdminID is admin.EnsureAdminID; a variable only so a test can see
// when serve calls it and make it fail.
var ensureAdminID = agent.EnsureAdminID

// prepareAdminID gives a creds file made before phase G its admin id (and
// binds the earlier tokens once) before the hub starts (section 15.6). No
// creds file is fine (there is no admin yet), and so is a file that cannot
// be read or decoded: the bind rule decides about it (on loopback the hub
// starts and login answers 500 until admin init --force). Any other failure,
// the file vanishing between the check and the lock included, stops serve
// with the fixed text.
func prepareAdminID(dir string) error {
	if !agent.CredsPresent(dir) {
		return nil
	}
	if _, err := agent.LoadCreds(dir); err != nil {
		return nil
	}
	if _, err := ensureAdminID(dir); err != nil {
		reason := err.Error()
		if errors.Is(err, agent.ErrCredsNotExist) {
			reason = "the file disappeared while it was being read"
		}
		return fmt.Errorf("cannot start: could not prepare admin-creds.json (%s); make sure no other envmgr command is using this home, then start again", reason)
	}
	return nil
}

// webBindRule is the bind rule of section 15.8 for a non-loopback web
// address: refused when the admin file is present but cannot be used, and
// when no admin exists and --no-setup is set. With no admin and setup on,
// the hub starts with setup open (serve prints the warning). A proxied
// address counts as non-loopback; where names the address in the refusals.
func webBindRule(dir, where string, nonLoopback, noSetup bool) error {
	if !nonLoopback {
		return nil
	}
	if agent.CredsPresent(dir) {
		creds, err := agent.LoadCreds(dir)
		if err != nil || creds.TOTPSecret == "" {
			return fmt.Errorf("refusing to bind web listener to %s: admin-creds.json cannot be used (run 'envmgr parent admin init --force')", where)
		}
		return nil
	}
	if noSetup {
		return fmt.Errorf("refusing to bind web listener to %s: no admin exists and --no-setup is set (run 'envmgr parent admin init' first)", where)
	}
	return nil
}

// printSetupCode takes the setup code once and prints its one fixed line
// (section 15.2), the only place the code is ever written. It returns the
// handle to watch when a code was printed, nil otherwise.
func printSetupCode(stderr io.Writer, h remote.SetupHandle, webAddr string) remote.SetupHandle {
	if h == nil {
		return nil
	}
	code, expires := h.TakeCode()
	if code == "" {
		return nil
	}
	fmt.Fprintf(stderr, "envmgr admin setup code: %s (valid until %s; open https://%s/setup)\n", code, expires.UTC().Format(time.RFC3339), webAddr)
	return h
}

// setupWarnEvery is how often serve repeats the non-loopback setup warning
// while setup is open.
const setupWarnEvery = 5 * time.Minute

// newSetupTicker is time.NewTicker as a channel and a stop function; a
// variable only so a test can tick by hand.
var newSetupTicker = func(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// setupWarning is the non-loopback warning; the code is never part of it.
func setupWarning(webAddr string) string {
	return fmt.Sprintf("WARNING: admin setup is open on https://%s (not loopback): anyone who can reach this address and has the setup code can become the admin; finish the setup now or stop the hub\n", webAddr)
}

// watchSetup prints the non-loopback warning now and on every tick while
// setup is open, and the close line once when setup closes. Each tick also
// lets the setup notice an expired code. The returned function stops the
// watcher and waits for it, so nothing is printed after serve returned.
func watchSetup(stderr io.Writer, h remote.SetupHandle, webAddr string, nonLoopback bool) func() {
	if nonLoopback && h.Status().State == "open" {
		fmt.Fprint(stderr, setupWarning(webAddr))
	}
	tick, stopTick := newSetupTicker(setupWarnEvery)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer stopTick()
		for {
			select {
			case <-stop:
				return
			case <-h.Closed():
				fmt.Fprintf(stderr, "admin setup closed: %s\n", h.Status().Reason)
				return
			case <-tick:
				if st := h.Status(); nonLoopback && st.State == "open" {
					fmt.Fprint(stderr, setupWarning(webAddr))
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(stop) })
		wg.Wait()
	}
}
