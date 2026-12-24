// Package web implements the admin panel HTTPS listener, session-based API,
// and embedded SPA serving for envmgr parent serve --web.
package web

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

func init() {
	remote.RegisterWebStarter(func(cfg remote.WebConfig, hub *remote.Hub, id *remote.Identity, logger *log.Logger) (*remote.WebServerHandle, error) {
		dir := hub.State().Dir()
		sessMgr := admin.NewSessionManager()
		sessMgr.StartCleanup(5 * time.Minute)
		credsLoader := func() (*admin.AdminCreds, error) {
			return admin.LoadCreds(dir)
		}
		// The first-run admin setup (phase G, G4): a code is made only when
		// no admin exists and --no-setup was not given; serve takes it once
		// through the handle and prints it.
		setup, err := admin.NewSetup(admin.SetupOptions{Dir: dir, Enabled: cfg.Setup, Loopback: remote.IsLoopbackAddr(cfg.Addr) && len(cfg.Proxies) == 0})
		if err != nil {
			return nil, err
		}
		setup.SetLogger(logger)
		// Every session and API token is checked against the admin id of the
		// creds file as it is now, read on every request (decision G4-6).
		adminID := func() (string, error) { return admin.CurrentAdminID(dir) }
		handler := NewHandlerWithSetup(hub, sessMgr, credsLoader, dir, logger, setup, adminID)
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			// ReadTimeout bounds reading a whole request (the bodies are
			// capped at 1 MiB, so 30 s is plenty) and MaxHeaderBytes the
			// header, the same limits as the child listener.
			//
			// ReadTimeout also cancels r.Context() of an HTTP/1.1 request
			// still running after 30 s, so handlers must not hand
			// r.Context() to Hub.Relay; they relay with context.Background().
			//
			// There is deliberately no WriteTimeout: a fan-out relays to its
			// machines one after another and each relay may wait the hub's
			// RelayTimeout (15 s by default), so a legitimate fan-out over a
			// few slow machines runs past any fixed limit, and a write
			// timeout would drop its response (HTTP/2 resets the stream)
			// after the changes were made. The cost: a client that stops
			// reading a large response holds its connection until it goes
			// away, and only an authenticated caller gets a large response.
			ReadTimeout:    30 * time.Second,
			MaxHeaderBytes: 64 << 10,
			IdleTimeout:    60 * time.Second,
			ErrorLog:       logger,
		}
		var cert tls.Certificate
		if len(cfg.Proxies) > 0 {
			srv.Handler = behindProxy(cfg.Proxies, handler)
		} else if cfg.CertFile != "" && cfg.KeyFile != "" {
			c, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
			if err != nil {
				return nil, fmt.Errorf("loading web TLS cert: %w", err)
			}
			cert = c
		} else if id != nil {
			cert = id.Cert
		} else {
			return nil, errors.New("web listener requires a TLS certificate (--web-cert/--web-key or hub identity)")
		}
		serve := srv.Serve // plain HTTP, for the proxy only
		if len(cfg.Proxies) == 0 {
			srv.TLSConfig = &tls.Config{
				Certificates: []tls.Certificate{cert},
				MinVersion:   tls.VersionTLS12,
			}
			serve = func(ln net.Listener) error { return srv.ServeTLS(ln, "", "") }
		}
		ln, err := net.Listen("tcp", cfg.Addr)
		if err != nil {
			return nil, fmt.Errorf("web listener: %w", err)
		}
		go func() {
			if err := serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Printf("web listener error: %v", err)
			}
		}()
		return &remote.WebServerHandle{Server: srv, Addr_: ln.Addr().String(), Stop: sessMgr.StopCleanup, Setup: setupHandle{setup}}, nil
	})
}

// setupHandle adapts *admin.Setup to remote.SetupHandle (internal/remote
// does not import internal/admin).
type setupHandle struct{ s *admin.Setup }

func (h setupHandle) TakeCode() (string, time.Time) { return h.s.TakeCode() }

func (h setupHandle) Closed() <-chan struct{} { return h.s.Closed() }

// Status is the state a caller without a setup session sees; once setup
// closed, Reason is the reason it closed with.
func (h setupHandle) Status() remote.SetupView {
	st := h.s.Status()
	reason := st.Reason
	if r := h.s.CloseReason(); r != "" {
		reason = r
	}
	return remote.SetupView{State: string(st.State), Reason: reason, ExpiresAt: st.ExpiresAt, Loopback: st.Loopback}
}
