package web

import "net/http"

// requestActor names who made a request, for the audit log and the hub log:
// "token:<name>" for an API-token request, "admin" for the admin session.
// It never returns a token, a token hash, a session id or a CSRF token.
func requestActor(r *http.Request) string {
	if t := getToken(r); t != nil {
		return "token:" + t.Name
	}
	return "admin"
}
