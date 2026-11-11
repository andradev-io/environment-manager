package configsrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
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

func timeout() time.Duration {
	if v := os.Getenv(EnvTimeout); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return DefaultTimeout
}

func (c *Client) http() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{
		Timeout: timeout(),
		// Never follow redirects: the key must only go to the configured host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Fetch reads GET {server}/config/{app}/{env}?format=env with the API key in
// the X-Api-Key header. server must already be normalized (NormalizeServer).
func (c *Client) Fetch(ctx context.Context, server, app, env, key string) (Result, error) {
	if !ValidSegment(app) || !ValidSegment(env) {
		return Result{}, fmt.Errorf("invalid config target %s/%s", app, env)
	}
	u := server + "/config/" + url.PathEscape(app) + "/" + url.PathEscape(env) + "?format=env"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("X-Api-Key", key)
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("User-Agent", "envmgr")
	resp, err := c.http().Do(req)
	if err != nil {
		// The key travels in a header, so it can never appear in err.
		return Result{}, &Unavailable{Err: fmt.Errorf("config server %s unreachable: %w", server, err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return Result{}, &Unavailable{Err: fmt.Errorf("reading config server response: %w", err)}
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return Result{}, fmt.Errorf("%s/%s: %w (the app or the %q environment override does not exist; there is no fallback)", app, env, ErrNotFound, env)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Result{}, fmt.Errorf("%s/%s: %w (HTTP %d: the key is wrong, revoked or not allowed for this app/env; run \"envmgr config login %s/%s --server %s\")", app, env, ErrAuth, resp.StatusCode, app, env, server)
	case resp.StatusCode >= 500:
		return Result{}, &Unavailable{Err: fmt.Errorf("config server %s answered HTTP %d", server, resp.StatusCode)}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return Result{}, fmt.Errorf("config server answered a redirect (HTTP %d) which envmgr does not follow; use the final https URL as the server", resp.StatusCode)
	default:
		return Result{}, fmt.Errorf("config server answered HTTP %d: %s", resp.StatusCode, snippet(body))
	}
	if len(body) > maxBody {
		return Result{}, fmt.Errorf("config server response is larger than %d bytes", maxBody)
	}
	vars, skipped, err := ParseEnv(string(body))
	if err != nil {
		return Result{}, err
	}
	return Result{Vars: vars, Skipped: skipped}, nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
