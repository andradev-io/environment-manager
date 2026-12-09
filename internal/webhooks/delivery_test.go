package webhooks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestPlainHTTPRecheckedAtSend (group 8): the rule holds at send time too,
// whatever subscriptions.json says, and on the resolved address, whatever the
// host name says. Nothing here opens a connection.
func TestPlainHTTPRecheckedAtSend(t *testing.T) {
	h := newHTTPDelivery(time.Second)
	// 192.0.2.1 is TEST-NET-1; the send must stop before any dial.
	for _, raw := range []string{"http://192.0.2.1/hook", "https://user:pw@192.0.2.1/hook"} {
		code, err := h.send(raw, "secret", time.Now().Unix(), []byte(`{}`))
		if !errors.Is(err, ErrBadURL) || code != 0 {
			t.Fatalf("%s at send time: code %d, err %v", raw, code, err)
		}
	}
	for addr, ok := range map[string]bool{
		"127.0.0.1:8080":        true,
		"127.200.3.4:80":        true,
		"[::1]:8080":            true,
		"[::ffff:127.0.0.1]:80": true,
		"192.0.2.1:80":          false,
		"10.0.0.5:8080":         false,
		"[2001:db8::1]:80":      false,
		"[::ffff:192.0.2.1]:80": false,
		"0.0.0.0:80":            false,
		"[::]:80":               false,
		"localhost:80":          false, // the dialer hands over addresses, never names
		"":                      false,
	} {
		err := loopbackOnly("tcp", addr, nil)
		if ok && err != nil {
			t.Errorf("dial to %q refused: %v", addr, err)
		}
		if !ok && (!errors.Is(err, ErrBadURL) || !errors.Is(err, errNotLoopback)) {
			t.Errorf("dial to %q: got %v, want the loopback refusal", addr, err)
		}
	}
}

// TestPlainHTTPRefusedAtDialTime (group 8): a .localhost name passes the URL
// rules, so the address it resolves to decides. The production dialer runs
// behind a resolver stand-in: the name that resolves to this machine is
// delivered, the one that resolves elsewhere is refused before connecting,
// once, without a retry.
func TestPlainHTTPRefusedAtDialTime(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(200)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	_, port, err := net.SplitHostPort(hs.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	resolved := map[string]string{"good.localhost": "127.0.0.1", "evil.localhost": "192.0.2.1"}
	d, _, logs := testDispatcher(dir, true, func(d *dispatcher) {
		tr := d.client.plain.Transport.(*http.Transport)
		dial := tr.DialContext // the production dialer, loopback check included
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, p, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if ip, ok := resolved[host]; ok {
				addr = net.JoinHostPort(ip, p)
			}
			return dial(ctx, network, addr)
		}
	})
	defer d.Stop()
	st := NewStore(dir)
	good, _, err := st.AddSubscription("good", "http://good.localhost:"+port+"/hook", []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	evil, _, err := st.AddSubscription("evil", "http://evil.localhost:"+port+"/hook", []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	d.Emit("machine.online", map[string]string{"machine": "laptop"})
	d.Wait()

	if got := len(srv.requests()); got != 1 {
		t.Fatalf("the target got %d requests, want 1 (the loopback one)", got)
	}
	if ds, _ := st.Deliveries(good.ID); len(ds) != 1 || ds[0].Status != StatusDelivered {
		t.Fatalf("loopback delivery: %+v", ds)
	}
	ds, _ := st.Deliveries(evil.ID)
	if len(ds) != 1 || ds[0].Status != StatusFailed || ds[0].Error != "address not allowed" || ds[0].HTTPStatus != 0 || ds[0].NextRetryAt != "" {
		t.Fatalf("non-loopback delivery: %+v", ds)
	}
	if logs.count(`subscription "evil" failed after 1 attempt(s): address not allowed`) != 1 {
		t.Fatalf("the refusal was not logged: %s", logs.String())
	}
}

// TestRedirectRefused (group 8, D13): a 3xx answer is never followed and
// never retried: one attempt, failed, "redirect refused".
func TestRedirectRefused(t *testing.T) {
	var followed atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Add(1)
	}))
	defer elsewhere.Close()
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect, http.StatusMultipleChoices, http.StatusNotModified} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			dir := t.TempDir()
			var hits atomic.Int32
			redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if code != http.StatusMultipleChoices && code != http.StatusNotModified {
					// A loopback target the client could reach, so only the
					// no-redirect rule keeps it away.
					w.Header().Set("Location", elsewhere.URL+"/hook")
				}
				w.WriteHeader(code)
			}))
			defer redirect.Close()
			// The test clock runs a retry at once: one would show at once.
			d, _, _ := testDispatcher(dir, true)
			defer d.Stop()
			st := NewStore(dir)
			sub, _, err := st.AddSubscription("r", redirect.URL, []string{"machine.offline"})
			if err != nil {
				t.Fatalf("add: %v", err)
			}
			d.Emit("machine.offline", map[string]string{"machine": "laptop"})
			d.Wait()
			ds, _ := st.Deliveries(sub.ID)
			if len(ds) != 1 || hits.Load() != 1 {
				t.Fatalf("%d attempts logged, %d requests made, want 1 of each: %+v", len(ds), hits.Load(), ds)
			}
			if rec := ds[0]; rec.Status != StatusFailed || rec.Error != reasonRedirect || rec.HTTPStatus != code || rec.NextRetryAt != "" {
				t.Fatalf("redirect attempt: %+v", rec)
			}
		})
	}
	if n := followed.Load(); n != 0 {
		t.Fatalf("a redirect was followed %d times", n)
	}
}

// TestFailureReasons: each failed attempt says why in a few words, never
// with the URL.
func TestFailureReasons(t *testing.T) {
	refused, reset := syscall.ECONNREFUSED, syscall.ECONNRESET
	if runtime.GOOS == "windows" {
		refused, reset = wsaECONNREFUSED, wsaECONNRESET
	}
	wrap := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://hooks.example.com/T000/tls: x509: /secret-path", Err: err}
	}
	dial := func(err error) error {
		return wrap(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", err)})
	}
	for _, tc := range []struct {
		code int
		err  error
		want string
	}{
		{500, nil, "HTTP 500"},
		{404, nil, "HTTP 404"},
		{301, wrap(errRedirect), reasonRedirect},
		{304, nil, reasonRedirect},
		{0, ErrBadURL, "URL not allowed"},
		{0, errURLCredentials, "URL not allowed"},
		{0, wrap(&net.OpError{Op: "dial", Err: errNotLoopback}), "address not allowed"},
		{0, wrap(context.DeadlineExceeded), "timeout"},
		{0, dial(refused), "connection refused"},
		{0, dial(reset), "connection reset"},
		{0, wrap(&net.DNSError{Err: "no such host", Name: "nowhere.example", IsNotFound: true}), "DNS lookup failed"},
		{0, wrap(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), "TLS error"},
		{0, wrap(http.ErrSchemeMismatch), "TLS error"},
		{0, wrap(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), "TLS error"},
		{0, wrap(&net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}), "TLS error"},
		{0, wrap(io.EOF), "connection closed"},
		{0, wrap(errors.New("something else")), "request failed"},
	} {
		if got := failureReason(tc.code, tc.err); got != tc.want {
			t.Errorf("failureReason(%d, %v) = %q, want %q", tc.code, tc.err, got, tc.want)
		}
	}
}

// TestFailureReasonsOnTheWire: the reasons real failures produce.
func TestFailureReasonsOnTheWire(t *testing.T) {
	quiet := log.New(io.Discard, "", 0)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reading the body lets the server notice the client hanging up,
		// so the handler (and Close) end with the attempt.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	plain.Config.ErrorLog = quiet
	defer plain.Close()
	untrusted := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	untrusted.Config.ErrorLog = quiet
	untrusted.StartTLS()
	defer untrusted.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + ln.Addr().String() + "/hook"
	ln.Close()

	for _, tc := range []struct {
		why, url, want string
		timeout        time.Duration
	}{
		{"a target slower than the attempt timeout", slow.URL, "timeout", 300 * time.Millisecond},
		{"https to a plain http server", strings.Replace(plain.URL, "http://", "https://", 1), "TLS error", 5 * time.Second},
		{"an untrusted certificate", untrusted.URL, "TLS error", 5 * time.Second},
		{"a port nothing listens on", closed, "connection refused", 5 * time.Second},
	} {
		code, err := newHTTPDelivery(tc.timeout).send(tc.url, "secret", time.Now().Unix(), []byte(`{}`))
		if got := failureReason(code, err); got != tc.want {
			t.Errorf("%s: %q (code %d, %v), want %q", tc.why, got, code, err, tc.want)
		}
	}
}
