package configsrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// EnvTimeout overrides the request timeout (a Go duration, e.g. "10s").
const EnvTimeout = "ENVMGR_CONFIG_TIMEOUT"

// DefaultTimeout is the whole-request timeout.
const DefaultTimeout = 5 * time.Second

const maxBody = 1 << 20

var (
	// ErrNotFound: the app or its environment override does not exist (the
	// server never falls back to defaults, so neither does envmgr).
	ErrNotFound = errors.New("not found on the config server")
	// ErrAuth: the API key is missing, wrong, or not allowed for this app/env.
	ErrAuth = errors.New("config server rejected the API key")
)

// Unavailable marks failures where the server could not be reached or failed
// (network error, timeout, 5xx). Only these may be answered from the cache.
type Unavailable struct{ Err error }

func (e *Unavailable) Error() string { return e.Err.Error() }
func (e *Unavailable) Unwrap() error { return e.Err }

// Result is one parsed response.
type Result struct {
	Vars    map[string]string
	Skipped []string // keys that are not valid variable names
}

// Client fetches configuration. The zero value is usable.
type Client struct {
	HTTP *http.Client
}

// RequestTimeout is the whole-request timeout: $ENVMGR_CONFIG_TIMEOUT, else
// DefaultTimeout (`envmgr config status` bounds its key lookup with it too).
func RequestTimeout() time.Duration { return timeout() }

func timeout() time.Duration {
	if v := os.Getenv(EnvTimeout); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return DefaultTimeout
}

// http is the client of one request to server: Client.HTTP when set
// (tests), else a client that never follows redirects and, for a plain-http
// server, ignores proxy settings and dials loopback addresses only.
func (c *Client) http(server string) *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	hc := &http.Client{
		Timeout: timeout(),
		// Never follow redirects: the key must only go to the configured host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if plainHTTP(server) {
		hc.Transport = loopbackTransport()
	}
	return hc
}

// plainHTTP reports whether server is reached without TLS: anything that is
// not an https URL (the scheme compared without case, as net/http does), so
// the plain-http rules (no proxy, loopback only) are the default.
func plainHTTP(server string) bool {
	scheme, _, ok := strings.Cut(server, ":")
	return !ok || !strings.EqualFold(scheme, "https")
}

// TransportFor is the transport the default client uses for server: for a
// plain-http server the loopback-only transport without a proxy, else
// http.DefaultTransport. A caller that builds its own http.Client (to
// observe the response, as `envmgr config status` does) wraps it, so the
// plain-http rules hold on that path too.
func TransportFor(server string) http.RoundTripper {
	if plainHTTP(server) {
		return loopbackTransport()
	}
	return http.DefaultTransport
}

// lookupIP resolves a host name for the plain-http dial guard (tests
// replace it; no test resolves a real name).
var lookupIP = net.DefaultResolver.LookupIPAddr

// errNotLoopback: a plain-http server's host resolved to no loopback address.
var errNotLoopback = errors.New("does not resolve to a loopback address")

var (
	loopbackOnce sync.Once
	loopbackRT   *http.Transport
)

// loopbackTransport is the transport of every plain-http request: a clone of
// the default one without a proxy (HTTP_PROXY would otherwise receive the
// X-Api-Key header in cleartext: Go's bypass covers localhost and loopback
// IPs but not *.localhost) whose DialContext connects only to loopback
// addresses, whatever the name resolves to (a hosts entry or a DNS answer
// cannot send the key off the machine).
func loopbackTransport() *http.Transport {
	loopbackOnce.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil
		t.DialContext = dialLoopback
		loopbackRT = t
	})
	return loopbackRT
}

// dialLoopback dials addr only on a loopback address: an IP literal must be
// one, a name is resolved through lookupIP and only its loopback answers are
// tried. With none it fails before a byte is sent.
func dialLoopback(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		answers, err := lookupIP(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, a := range answers {
			ips = append(ips, a.IP)
		}
	}
	var d net.Dialer
	var last error
	for _, ip := range ips {
		if !ip.IsLoopback() {
			continue
		}
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last != nil {
		return nil, last
	}
	return nil, &notLoopbackError{host: host}
}

// notLoopbackError is errNotLoopback for one host.
type notLoopbackError struct{ host string }

func (e *notLoopbackError) Error() string {
	return "config server " + e.host + " does not resolve to a loopback address; plain http is only allowed on this machine"
}
func (e *notLoopbackError) Is(target error) bool { return target == errNotLoopback }

// Fetch reads GET {server}/config/{app}/{env}?format=env with the API key in
// the X-Api-Key header. server must already be normalized (NormalizeServer).
func (c *Client) Fetch(ctx context.Context, server, app, env, key string) (Result, error) {
	body, err := c.get(ctx, server, app, env, key, FormatEnv, "text/plain")
	if err != nil {
		return Result{}, err
	}
	vars, skipped, err := ParseEnv(string(body))
	if err != nil {
		return Result{}, withKind(err, ErrInvalidResponse)
	}
	// All or nothing: an answer over the limits is refused whole. Names are
	// valid variable names here, but may still spell the key.
	if err := checkLimits(vars, func(name string) string { return redactText(name, key, Redacted) }); err != nil {
		return Result{}, fmt.Errorf("config server answer for %s/%s refused: %w", app, env, err)
	}
	// Skipped names come from the server and reach a warning.
	for i, name := range skipped {
		skipped[i] = redactText(name, key, Redacted)
	}
	return Result{Vars: vars, Skipped: skipped}, nil
}

// get makes the one request of this client and returns the body of a 200
// answer of at most maxBody bytes. Every error it returns is free of the key,
// and no redirect is followed. server must already be normalized.
func (c *Client) get(ctx context.Context, server, app, env, key, format, accept string) ([]byte, error) {
	if !ValidSegment(app) || !ValidSegment(env) {
		return nil, fmt.Errorf("invalid config target %s/%s", app, env)
	}
	u := server + "/config/" + url.PathEscape(app) + "/" + url.PathEscape(env) + "?format=" + url.QueryEscape(format)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", key)
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "envmgr")
	resp, err := c.http(server).Do(req)
	if err != nil {
		// The key travels in a header, but a client that follows redirects
		// names the redirect URL (server-controlled) in err: redact it.
		withheld := fmt.Sprintf("config server %s unreachable (details withheld: they contained the API key)", server)
		return nil, &Unavailable{Err: redactErr(transportError(server, err), key, u, withheld)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, &Unavailable{Err: fmt.Errorf("reading config server response: %w", err)}
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s/%s: %w (the app or the %q environment override does not exist; there is no fallback)", app, env, ErrNotFound, env)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		// No command here: the client knows no profile, and a command must
		// never hold a server taken from a profile (resolve adds the hint).
		return nil, fmt.Errorf("%s/%s: %w (HTTP %d: the key is wrong, revoked or not allowed for this app/env)", app, env, ErrAuth, resp.StatusCode)
	case resp.StatusCode >= 500:
		return nil, &Unavailable{Err: withKind(fmt.Errorf("config server %s answered HTTP %d", server, resp.StatusCode), errServerStatus)}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, withKind(fmt.Errorf("config server answered a redirect (HTTP %d) which envmgr does not follow; use the final https URL as the server", resp.StatusCode), ErrRedirect)
	default:
		// The server may echo the key (`invalid key <key>`): safeBody
		// redacts it before sanitising and capping.
		return nil, withKind(fmt.Errorf("config server answered HTTP %d: %s", resp.StatusCode, safeBody(body, key)), ErrBadRequest)
	}
	if len(body) > maxBody {
		return nil, withKind(fmt.Errorf("config server response is larger than %d bytes", maxBody), ErrInvalidResponse)
	}
	return body, nil
}

// worded is an error with a fixed text that still unwraps to its cause
// (errors.Is keeps working with context and syscall errors).
type worded struct {
	msg string
	err error
}

func (e *worded) Error() string { return e.msg }
func (e *worded) Unwrap() error { return e.err }

// transportError words a failed request the same way on every OS: a refused
// connection and a timeout read alike on Windows and Unix, whose own texts
// differ. Other failures keep Go's text, which names only the configured
// URL and the network error.
func transportError(server string, err error) error {
	var ue *url.Error
	switch {
	case errors.Is(err, errNotLoopback):
		var nl *notLoopbackError
		errors.As(err, &nl)
		return &worded{msg: nl.Error(), err: err}
	case connectionRefused(err):
		return &worded{msg: fmt.Sprintf("config server %s refused the connection (is it running?)", server), err: err}
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ue) && ue.Timeout()):
		return &worded{msg: fmt.Sprintf("config server %s did not answer in time", server), err: err}
	case errors.Is(err, context.Canceled):
		return &worded{msg: fmt.Sprintf("request to config server %s was cancelled", server), err: err}
	}
	return fmt.Errorf("config server %s unreachable: %w", server, err)
}

// maxSnippetRunes caps the part of a response body shown in an error.
const maxSnippetRunes = 200

// ansiSequence matches CSI (ESC [ ... final) and OSC (ESC ] ... BEL or ST)
// terminal sequences, removed whole so no fragment of them is left.
var ansiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)`)

// snippet is a response body made safe to print: terminal sequences, control
// and format characters (bidi overrides, zero-width) and invalid UTF-8 are
// removed, line breaks and runs of white space become one space, and the
// text is capped at maxSnippetRunes. The server is not trusted: this text
// reaches stderr in the prompt hook, which must not let it forge lines or
// drive the terminal.
func snippet(b []byte) string {
	return capRunes(sanitize(string(b)))
}

// capRunes caps s at maxSnippetRunes on rune boundaries.
func capRunes(s string) string {
	if utf8.RuneCountInString(s) > maxSnippetRunes {
		s = string([]rune(s)[:maxSnippetRunes]) + "..."
	}
	return s
}

// sanitize is snippet without the length cap.
func sanitize(in string) string {
	s := strings.ToValidUTF8(in, "")
	s = ansiSequence.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
