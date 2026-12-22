package configsrc

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ErrorCode maps every outcome of Fetch and of the key lookups.
func TestErrorCodeForEveryOutcome(t *testing.T) {
	_, base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/config/a/ok":
			w.Write([]byte("A=1\n"))
		case "/config/a/unauth":
			w.WriteHeader(http.StatusUnauthorized)
		case "/config/a/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/config/a/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/config/a/bad":
			http.Error(w, "bad", http.StatusBadRequest)
		case "/config/a/redir":
			http.Redirect(w, r, "https://elsewhere.invalid/", http.StatusFound)
		case "/config/a/boom":
			w.WriteHeader(http.StatusInternalServerError)
		case "/config/a/big":
			w.Write([]byte(strings.Repeat("A=1\n", maxBody/4+10)))
		case "/config/a/slow":
			time.Sleep(400 * time.Millisecond)
		}
	})
	c := &Client{}
	for env, want := range map[string]string{
		"ok": "", "unauth": "unauthorized", "forbidden": "unauthorized", "missing": "not_found",
		"bad": "bad_request", "redir": "redirect_refused", "boom": "server_error", "big": "invalid_response",
	} {
		_, err := c.Fetch(context.Background(), base, "a", env, "k")
		if got := ErrorCode(err); got != want {
			t.Errorf("%s: ErrorCode(%v) = %q, want %q", env, err, got, want)
		}
	}
	// A deadline: the request's own timeout, and a context deadline.
	t.Setenv(EnvTimeout, "100ms")
	_, err := c.Fetch(context.Background(), base, "a", "slow", "k")
	if got := ErrorCode(err); got != "timeout" {
		t.Errorf("client timeout: %q (%v)", got, err)
	}
	t.Setenv(EnvTimeout, "")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = c.Fetch(ctx, base, "a", "slow", "k")
	cancel()
	if got := ErrorCode(err); got != "timeout" {
		t.Errorf("context deadline: %q (%v)", got, err)
	}
	// A cancellation is no code at all.
	ctx, cancel = context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err = c.Fetch(ctx, base, "a", "slow", "k")
	if got := ErrorCode(err); err == nil || got != "" {
		t.Errorf("cancel: %q (%v)", got, err)
	}
	// A refused connection.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	_, err = c.Fetch(context.Background(), "http://"+addr, "a", "ok", "k")
	if got := ErrorCode(err); got != "unreachable" {
		t.Errorf("refused: %q (%v)", got, err)
	}
	// An answer that does not parse.
	_, base2 := serve(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("A=\"unterminated\n")) })
	if _, err := c.Fetch(context.Background(), base2, "a", "b", "k"); ErrorCode(err) != "invalid_response" {
		t.Errorf("parse: %q (%v)", ErrorCode(err), err)
	}
	// Key lookups.
	if ErrorCode(ErrNoKey) != "no_key" || ErrorCode(nil) != "" || ErrorCode(context.Canceled) != "" {
		t.Error("simple codes")
	}
	if got := ErrorCode(&keyStoreError{msg: "x", err: errors.New("dbus")}); got != "key_store_error" {
		t.Errorf("key store: %q", got)
	}
	if got := ErrorCode(keyWaitError(context.DeadlineExceeded)); got != "key_store_error" {
		t.Errorf("key wait: %q", got)
	}
	if got := ErrorCode(keyWaitError(context.Canceled)); got != "" {
		t.Errorf("key cancel: %q", got)
	}
	for err, want := range map[error]string{nil: "", ErrNoKey: "no_key", context.Canceled: "", errors.New("odd hook"): "key_store_error"} {
		if got := LookupErrorCode(err); got != want {
			t.Errorf("LookupErrorCode(%v) = %q", err, got)
		}
	}
	for _, code := range []string{"no_key", "key_store_error", "unauthorized", "not_found", "bad_request", "redirect_refused", "server_error", "unreachable", "timeout", "invalid_response"} {
		found := false
		for _, c := range ErrorCodes {
			found = found || c == code
		}
		if !found {
			t.Errorf("%s is not in ErrorCodes", code)
		}
	}
}

// Fetch's 401 and 403 text names no command (decision G3-17) and still
// wraps ErrAuth.
func TestFetchAuthTextHoldsNoCommand(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		_, base := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		_, err := (&Client{}).Fetch(context.Background(), base, "billing", "dev", "k")
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("%d: %v", status, err)
		}
		want := "billing/dev: config server rejected the API key (HTTP " + http.StatusText(status)[:0]
		if !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "envmgr") || strings.Contains(err.Error(), base) {
			t.Fatalf("%d: %q", status, err)
		}
	}
}
