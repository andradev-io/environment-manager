// Package configsrc pulls environment variables from the user's config server
// (read-only): URL rules, the HTTP client, the .env parser, the offline cache
// and the OS credential store holding the API key. See
// .claude/docs/config-server.md.
package configsrc

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

var segRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ParseTarget splits "app/env" into its two segments.
func ParseTarget(s string) (app, env string, err error) {
	a, e, ok := strings.Cut(s, "/")
	if !ok || !segRe.MatchString(a) || !segRe.MatchString(e) {
		return "", "", fmt.Errorf("invalid config target %q: expected <app>/<env>, e.g. billing-service/dev", s)
	}
	return a, e, nil
}

// ValidSegment reports whether s is a usable app or env name.
func ValidSegment(s string) bool { return segRe.MatchString(s) }

func isLoopbackHost(h string) bool {
	h = strings.ToLower(h)
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// NormalizeServer validates a server base URL and returns it without a
// trailing slash. HTTPS is required, except for loopback hosts. User info,
// query and fragment are refused (they could carry secrets into the profile).
func NormalizeServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid config server URL %q", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("config server URL must not contain credentials, a query or a fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("config server %q: plain http is only allowed for localhost; use https", u.Host)
		}
	default:
		return "", fmt.Errorf("config server URL must start with https:// (got %q)", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}
