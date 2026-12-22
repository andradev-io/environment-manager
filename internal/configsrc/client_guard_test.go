package configsrc

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const guardKey = "cfs_guard_test_key_0123"

// replaceLookup maps every name through m (no real name is resolved).
func replaceLookup(t *testing.T, m map[string]string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	saved := lookupIP
	lookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		calls.Add(1)
		ip, ok := m[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host (test)", Name: host, IsNotFound: true}
		}
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
	t.Cleanup(func() { lookupIP = saved })
	return &calls
}

// recordingProxy counts every request it receives (plain or CONNECT).
func recordingProxy(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var plain, connect atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			connect.Add(1)
		} else {
			plain.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(p.Close)
	return p, &plain, &connect
}

func counting(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("A=1\n"))
	}))
	t.Cleanup(s.Close)
	return s, &hits
}

// G3-18: a plain-http server dials loopback addresses only, whatever its
// name resolves to.
func TestPlainHTTPDialsLoopbackOnly(t *testing.T) {
	srv, hits := counting(t)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	// A non-loopback address of this machine stands for the LAN host the
	// hosts file could name; the listener there must see nothing.
	lan := nonLoopbackIP(t)
	ln, err := net.Listen("tcp", net.JoinHostPort(lan, "0"))
	if err != nil {
		t.Skipf("no non-loopback listener: %v", err)
	}
	var lanHits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			lanHits.Add(1)
			c.Close()
		}
	}()
	t.Cleanup(func() { ln.Close() })
	_, lanPort, _ := net.SplitHostPort(ln.Addr().String())

	replaceLookup(t, map[string]string{"cfg.localhost": lan})
	_, err = (&Client{}).Fetch(context.Background(), "http://cfg.localhost:"+lanPort, "a", "b", guardKey)
	var un *Unavailable
	if !errors.As(err, &un) || ErrorCode(err) != "unreachable" || !strings.Contains(err.Error(), "does not resolve to a loopback address") {
		t.Fatalf("err = %v (%s)", err, ErrorCode(err))
	}
	if lanHits.Load() != 0 {
		t.Fatal("the non-loopback listener was dialled")
	}

	replaceLookup(t, map[string]string{"cfg.localhost": "127.0.0.1"})
	if _, err := (&Client{}).Fetch(context.Background(), "http://cfg.localhost:"+port, "a", "b", guardKey); err != nil || hits.Load() != 1 {
		t.Fatalf("loopback: %v hits=%d", err, hits.Load())
	}
	// An IP literal is checked without a lookup.
	calls := replaceLookup(t, nil)
	if _, err := (&Client{}).Fetch(context.Background(), srv.URL, "a", "b", guardKey); err != nil || calls.Load() != 0 {
		t.Fatalf("literal: %v lookups=%d", err, calls.Load())
	}
}

func nonLoopbackIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skip(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return ""
}

// A plain-http fetch ignores HTTP_PROXY and HTTPS_PROXY (the X-Api-Key
// header would travel in cleartext to the proxy); an https fetch still
// honours ProxyFromEnvironment, where the proxy sees only a CONNECT.
func TestProxyIgnoredForPlainHTTP(t *testing.T) {
	proxy, plain, connect := recordingProxy(t)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	srv, hits := counting(t)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	replaceLookup(t, map[string]string{"cfg.localhost": "127.0.0.1"})
	if _, err := (&Client{}).Fetch(context.Background(), "http://cfg.localhost:"+port, "a", "b", guardKey); err != nil || hits.Load() != 1 {
		t.Fatalf("%v hits=%d", err, hits.Load())
	}
	if plain.Load() != 0 || connect.Load() != 0 {
		t.Fatalf("the proxy saw the request: plain %d connect %d", plain.Load(), connect.Load())
	}
	// https keeps the default transport, whose proxy comes from the
	// environment (the proxy then sees a CONNECT tunnel only).
	if hc := (&Client{}).http("https://config.example.com"); hc.Transport != nil {
		t.Fatal("an https client got the plain-http transport")
	}
	if http.DefaultTransport.(*http.Transport).Proxy == nil {
		t.Fatal("the default transport ignores the proxy settings")
	}
	if loopbackTransport().Proxy != nil {
		t.Fatal("the plain-http transport has a proxy")
	}
}

// Regression (fix round 1, F4): the scheme is compared without case, as
// net/http does: HTTP:// keeps the plain-http rules, HTTPS:// the default.
func TestUppercaseSchemeKeepsTheLoopbackRules(t *testing.T) {
	for _, server := range []string{"HTTP://cfg.localhost:1", "Http://127.0.0.1:1", "http://127.0.0.1:1"} {
		if hc := (&Client{}).http(server); hc.Transport != loopbackTransport() {
			t.Errorf("Client.http(%q) did not get the loopback transport", server)
		}
		if TransportFor(server) != loopbackTransport() {
			t.Errorf("TransportFor(%q) did not get the loopback transport", server)
		}
	}
	for _, server := range []string{"HTTPS://config.example.com", "https://config.example.com"} {
		if hc := (&Client{}).http(server); hc.Transport != nil {
			t.Errorf("Client.http(%q) got the plain-http transport", server)
		}
		if TransportFor(server) != http.DefaultTransport {
			t.Errorf("TransportFor(%q) is not the default transport", server)
		}
	}
}
