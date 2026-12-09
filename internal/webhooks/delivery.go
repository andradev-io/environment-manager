package webhooks

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	// attemptTimeout bounds one attempt from dial to response headers, so a
	// slow receiver can hold neither a slot nor Stop for longer.
	attemptTimeout = 5 * time.Second
	// maxResponseHeaderBytes bounds what a receiver can make the hub read:
	// the body is never read at all.
	maxResponseHeaderBytes = 64 << 10
)

// errRedirect is what a redirecting target gets: redirects are never
// followed, so a subscription URL cannot be turned into an SSRF redirect
// chain.
var errRedirect = errors.New("webhooks: redirects are not followed")

// errNotLoopback is the plain-http dialer's refusal: the host name passed the
// URL rules ("localhost", "*.localhost") but resolved to an address that is
// not loopback. It matches ErrBadURL.
var errNotLoopback = refinedError{"webhooks: plain http resolved to a non-loopback address", ErrBadURL}

// Short failure reasons recorded in DeliveryAttempt.Error. They name the
// kind of failure only: never the URL (it may hold a token in its path) and
// never the receiver's response body.
const (
	reasonRedirect   = "redirect refused"
	reasonRemoved    = "subscription removed"
	reasonHubStopped = "hub stopped before the next attempt"
)

// httpDelivery performs one signed HTTP attempt. No redirects are followed
// and the URL rules are re-checked on every attempt, on the URL text and, for
// plain http, on the address actually dialed.
type httpDelivery struct {
	timeout time.Duration
	https   *http.Client
	plain   *http.Client // plain http: no proxy, its dialer connects to loopback only
}

func newHTTPDelivery(timeout time.Duration) *httpDelivery {
	newClient := func(tr *http.Transport) *http.Client {
		// A delivery is rare and its target arbitrary: no connection is kept
		// open between attempts, so nothing outlives the attempt.
		tr.DisableKeepAlives = true
		tr.TLSHandshakeTimeout = timeout
		tr.ResponseHeaderTimeout = timeout
		tr.MaxResponseHeaderBytes = maxResponseHeaderBytes
		return &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errRedirect
			},
		}
	}
	return &httpDelivery{
		timeout: timeout,
		https: newClient(&http.Transport{
			Proxy:       http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{Timeout: timeout}).DialContext,
		}),
		// No proxy: a loopback target is reached directly or not at all, and
		// a proxy would resolve the name on its own side.
		plain: newClient(&http.Transport{
			DialContext: (&net.Dialer{Timeout: timeout, Control: loopbackOnly}).DialContext,
		}),
	}
}

// loopbackOnly is the plain-http dialer's last check, made on the address the
// host name resolved to, before connecting: ValidateURL trusts the names
// "localhost" and "*.localhost", and a hosts file or a resolver can point
// such a name anywhere.
func loopbackOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !ap.Addr().IsLoopback() {
		return errNotLoopback
	}
	return nil
}

// send posts payload to rawURL with the signature header made for ts. It
// returns the HTTP status when the target answered, also together with the
// error of a refused redirect, so the record can show it. The response body
// is never read.
func (h *httpDelivery) send(rawURL, secret string, ts int64, payload []byte) (int, error) {
	if err := ValidateURL(rawURL); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "envmgr-webhooks")
	req.Header.Set(SignatureHeader, SignPayload(secret, ts, payload))
	client := h.https
	if req.URL.Scheme == "http" {
		client = h.plain
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil { // a refused redirect: the body is already closed
			return resp.StatusCode, err
		}
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// isRedirect reports an answer that must not be followed or retried: any
// 3xx, whether the client saw a Location to refuse or not.
func isRedirect(code int, err error) bool {
	return errors.Is(err, errRedirect) || (code >= 300 && code < 400)
}

// retryable reports whether a failed attempt is worth another try. A
// redirect or a target the URL rules refuse fails the same way every time.
func retryable(code int, err error) bool {
	return !isRedirect(code, err) && !errors.Is(err, ErrBadURL)
}

// failureReason names why an attempt failed, in a few words for the
// delivery log and the panel: never the URL and never the response body.
func failureReason(code int, err error) string {
	switch {
	case isRedirect(code, err):
		return reasonRedirect
	case err == nil:
		return fmt.Sprintf("HTTP %d", code)
	case errors.Is(err, errNotLoopback):
		return "address not allowed"
	case errors.Is(err, ErrBadURL):
		return "URL not allowed"
	case isTimeout(err):
		return "timeout"
	case isErrno(err, syscall.ECONNREFUSED, wsaECONNREFUSED):
		return "connection refused"
	case isErrno(err, syscall.ECONNRESET, wsaECONNRESET), isErrno(err, syscall.ECONNABORTED, wsaECONNABORTED):
		return "connection reset"
	case isDNSError(err):
		return "DNS lookup failed"
	case isTLSError(err):
		return "TLS error"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed"
	default:
		return "request failed"
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// Windows reports socket errors with WSA numbers that package syscall does
// not name, and its ECONNREFUSED and friends are invented values no socket
// call returns.
const (
	wsaECONNABORTED syscall.Errno = 10053
	wsaECONNRESET   syscall.Errno = 10054
	wsaECONNREFUSED syscall.Errno = 10061
)

// isErrno reports whether err carries the given errno (its WSA twin on
// Windows).
func isErrno(err error, unix, windows syscall.Errno) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == unix || (runtime.GOOS == "windows" && errno == windows)
}

func isDNSError(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de)
}

// isTLSError recognises a failed handshake or certificate check, including
// an https URL pointed at a plain http server (net/http names that one
// itself). A remote alert has no exported type, so the "tls: " prefix of
// crypto/tls messages is the fallback; the URL is cut off first so it cannot
// match.
func isTLSError(err error) bool {
	var (
		verify    *tls.CertificateVerificationError
		header    tls.RecordHeaderError
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
	)
	if errors.Is(err, http.ErrSchemeMismatch) || errors.As(err, &verify) || errors.As(err, &header) ||
		errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid) {
		return true
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	return strings.Contains(msg, "tls: ") || strings.Contains(msg, "x509: ")
}
