package web

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Texts of the refusals of behindProxy. They name what to fix and nothing of
// the request.
const (
	proxyOnlyText    = "this address answers only the reverse proxy; open the panel at the proxy's address"
	proxyHTTPSText   = "the panel is only served over https: the proxy must redirect http to https and send X-Forwarded-Proto: https"
	proxyAddressText = "the proxy must send the visitor's address in X-Forwarded-For"
)

// behindProxy wraps the panel for `parent serve --web-behind-proxy`, where the
// listener speaks plain HTTP and a reverse proxy ends TLS:
//
//   - only a peer in proxies is answered. Anyone else could send any
//     X-Forwarded-For, and would send passwords in cleartext;
//   - the proxy must say the visitor used https, so a proxy without its
//     redirect never carries a login over http;
//   - RemoteAddr becomes the visitor's address, so the lockouts, the hub's log
//     and the webhooks keep working per visitor and not per proxy.
//
// Everything behind it, clientIP included, works as on the TLS listener.
func behindProxy(proxies []netip.Prefix, next http.Handler) http.Handler {
	return withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !inPrefixes(proxies, peer.Addr()) {
			http.Error(w, proxyOnlyText, http.StatusForbidden)
			return
		}
		if proto := r.Header.Values("X-Forwarded-Proto"); len(proto) != 1 || !strings.EqualFold(strings.TrimSpace(proto[0]), "https") {
			http.Error(w, proxyHTTPSText, http.StatusForbidden)
			return
		}
		visitor, err := forwardedFor(proxies, r.Header.Values("X-Forwarded-For"))
		if err != nil {
			http.Error(w, proxyAddressText, http.StatusBadRequest)
			return
		}
		seen := *r // a shallow copy: the server keeps its own request
		seen.RemoteAddr = net.JoinHostPort(visitor.String(), "0")
		next.ServeHTTP(w, &seen)
	}))
}

// forwardedFor is the visitor's address in X-Forwarded-For: read from the
// right, where the proxies append, the first address that is not a proxy's
// own. What stands left of it came from the visitor and is not believed. A
// visitor who is on a trusted address is skipped like a proxy, so such a
// visitor could forge the hop left of it when the proxy appends to a header it
// was sent: trust only the proxy's own address.
func forwardedFor(proxies []netip.Prefix, values []string) (netip.Addr, error) {
	hops := strings.Split(strings.Join(values, ","), ",")
	var last netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}, errors.New("not an address")
		}
		last = a.Unmap().WithZone("")
		if !inPrefixes(proxies, last) {
			return last, nil
		}
	}
	return last, nil
}

func inPrefixes(list []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
