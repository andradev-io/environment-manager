package web

import "net/http"

// withSecurityHeaders sets the security headers of every answer of the web
// listener, redirects and 404s included (phase G, decision G4-12):
// Content-Security-Policy: frame-ancestors 'none', X-Frame-Options: DENY,
// X-Content-Type-Options: nosniff and Referrer-Policy: no-referrer. They are
// set before anything below runs, so no answer can leave without them. A
// full Content-Security-Policy is out of scope (MUI's inline styles would
// need a nonce plan).
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// setNoStore marks an answer that must never be cached (every setup answer).
func setNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}
