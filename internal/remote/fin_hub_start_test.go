package remote

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A hub whose start fails because admin.json cannot be written leaves
// nothing listening: the web listener, already serving by then, is closed
// with its Stop called, as are the public and admin listeners.
func TestFinHubStartFailureStopsTheWebListener(t *testing.T) {
	var stopped atomic.Int32
	var webAddr string
	saved := startWebListener
	t.Cleanup(func() { startWebListener = saved })
	startWebListener = func(cfg WebConfig, hub *Hub, id *Identity, logger *log.Logger) (*WebServerHandle, error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		srv := &http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: time.Second}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		webAddr = ln.Addr().String()
		// serving before StartHub goes on, as the real starter is
		waitServing(t, webAddr)
		return &WebServerHandle{Server: srv, Addr_: webAddr, Stop: func() { stopped.Add(1) }}, nil
	}

	dir := t.TempDir()
	// admin.json cannot be written: a non-empty folder holds its name
	if err := os.MkdirAll(filepath.Join(dir, adminFile, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	pub, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pubAddr := pub.Addr().String()
	pub.Close()

	rh, err := StartHub(HubConfig{State: NewHubState(dir)}, pubAddr, WebConfig{Enabled: true, Addr: "127.0.0.1:0"})
	if err == nil {
		_ = rh.Close()
		t.Fatal("StartHub started although admin.json could not be written")
	}
	if webAddr == "" {
		t.Fatal("the web listener was not started")
	}
	if n := stopped.Load(); n != 1 {
		t.Fatalf("the web handle's Stop ran %d times, want 1", n)
	}
	for _, addr := range []string{webAddr, pubAddr} {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.Close()
			t.Fatalf("%s still accepts connections after the failed start", addr)
		}
	}
}

// waitServing waits until the HTTP server on addr answers a request, so
// its listener is the server's own (closed by its Close).
func waitServing(t *testing.T, addr string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + addr + "/")
		if err == nil {
			resp.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(errors.Join(errors.New("not serving"), err))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
