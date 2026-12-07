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
			IdleTimeout:       60 * time.Second,
			ErrorLog:          logger,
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
