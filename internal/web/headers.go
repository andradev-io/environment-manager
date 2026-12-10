package web

import "net/http"

// withSecurityHeaders sets the security headers of every answer of the web
// listener, redirects and 404s included (phase G, decision G4-12):
// Content-Security-Policy: frame-ancestors 'none', X-Frame-Options: DENY,
// X-Content-Type-Options: nosniff and Referrer-Policy: no-referrer.
//
// C0 contract: a pass-through stub; the headers are wp-setup's.
func withSecurityHeaders(next http.Handler) http.Handler {
	return next
}
