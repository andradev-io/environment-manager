package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

func testProxies(t *testing.T, v ...string) []netip.Prefix {
	t.Helper()
	p, err := remote.ParseWebProxies(v)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The visitor's address is the first one from the right that is no proxy's;
// whatever the visitor put in front of it is never believed.
func TestBehindProxyVisitor(t *testing.T) {
	for _, tc := range []struct {
		name, peer string
		proto, xff []string
		status     int
		visitor    string
	}{
		{"visitor", "10.0.0.7:5000", []string{"https"}, []string{"192.0.2.9"}, 200, "192.0.2.9"},
		{"forged hop on the left", "10.0.0.7:5000", []string{"https"}, []string{"203.0.113.1, 192.0.2.9"}, 200, "192.0.2.9"},
		{"forged header line", "10.0.0.7:5000", []string{"https"}, []string{"203.0.113.1", "192.0.2.9"}, 200, "192.0.2.9"},
		{"garbage left of the visitor", "10.0.0.7:5000", []string{"https"}, []string{"x, 192.0.2.9"}, 200, "192.0.2.9"},
		{"two proxies", "10.0.0.7:5000", []string{"https"}, []string{"192.0.2.9, 10.0.0.7"}, 200, "192.0.2.9"},
		{"visitor on the proxy itself", "10.0.0.7:5000", []string{"https"}, []string{"10.0.0.7"}, 200, "10.0.0.7"},
		{"IPv4 peer on an IPv6 socket", "[::ffff:10.0.0.7]:5000", []string{"https"}, []string{"::ffff:192.0.2.9"}, 200, "192.0.2.9"},
		{"IPv6 visitor", "10.0.0.7:5000", []string{"HTTPS"}, []string{"2001:db8::1"}, 200, "[2001:db8::1]"},
		{"not the proxy", "192.0.2.9:5000", []string{"https"}, []string{"10.0.0.7"}, 403, ""},
		{"no address", "", []string{"https"}, []string{"192.0.2.9"}, 403, ""},
		{"visitor on http", "10.0.0.7:5000", []string{"http"}, []string{"192.0.2.9"}, 403, ""},
		{"no scheme", "10.0.0.7:5000", nil, []string{"192.0.2.9"}, 403, ""},
		{"two schemes", "10.0.0.7:5000", []string{"https", "http"}, []string{"192.0.2.9"}, 403, ""},
		{"scheme list", "10.0.0.7:5000", []string{"https,http"}, []string{"192.0.2.9"}, 403, ""},
		{"no visitor", "10.0.0.7:5000", []string{"https"}, nil, 400, ""},
		{"visitor is no address", "10.0.0.7:5000", []string{"https"}, []string{"unknown"}, 400, ""},
		{"empty last hop", "10.0.0.7:5000", []string{"https"}, []string{"192.0.2.9,"}, 400, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			h := behindProxy(testProxies(t, "10.0.0.7"), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = clientIP(r) }))
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.peer
			r.Header["X-Forwarded-Proto"], r.Header["X-Forwarded-For"] = tc.proto, tc.xff
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != tc.status || got != tc.visitor {
				t.Fatalf("status %d, visitor %q; want %d, %q", rec.Code, got, tc.status, tc.visitor)
			}
			if r.RemoteAddr != tc.peer {
				t.Errorf("the server's own request changed: %q", r.RemoteAddr)
			}
			if rec.Header().Get("X-Frame-Options") != "DENY" {
				t.Error("no security headers")
			}
		})
	}
}

// Failed logins lock the visitor's address, not the proxy's: another visitor
// behind the same proxy can still sign in, and rotating a forged hop does not
// help the first.
func TestBehindProxyLocksTheVisitorOnly(t *testing.T) {
	e := coreNewEnv(t)
	h := behindProxy(testProxies(t, "10.0.0.7"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := e.coreServe(r)
		w.WriteHeader(rec.Code)
	}))
	login := func(xff string) int {
		r := coreRequest(http.MethodPost, "/api/v1/login", coreJSON(t, map[string]string{"username": "admin", "password": "wrong-password", "totpCode": "000000"}), nil)
		r.RemoteAddr = "10.0.0.7:5000"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	for i := 0; i < 5; i++ {
		if got := login(fmt.Sprintf("203.0.113.%d, 192.0.2.9", i)); got != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d, want 401", i+1, got)
		}
	}
	if got := login("203.0.113.99, 192.0.2.9"); got != http.StatusTooManyRequests {
		t.Fatalf("the visitor after five failures: %d, want 429", got)
	}
	if got := login("192.0.2.10"); got != http.StatusUnauthorized {
		t.Fatalf("another visitor: %d, want 401", got)
	}
}
