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
		handler := NewHandler(hub, sessMgr, credsLoader, dir, logger)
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
		if cfg.CertFile != "" && cfg.KeyFile != "" {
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
		srv.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
		ln, err := net.Listen("tcp", cfg.Addr)
		if err != nil {
			return nil, fmt.Errorf("web listener: %w", err)
		}
		go func() {
			if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Printf("web listener error: %v", err)
			}
		}()
		return &remote.WebServerHandle{Server: srv, Addr_: ln.Addr().String(), Stop: sessMgr.StopCleanup}, nil
	})
}
