package web

import (
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// requestActor names who made a request, for the audit log and the hub log:
// "token:<name>" for an API-token request, else the session's admin username
// (phase G). A request with no session never reaches an audited handler; the
// admin.DefaultUsername fallback only keeps the answer total. It never
// returns a token, a token hash, a session id or a CSRF token.
func requestActor(r *http.Request) string {
	if t := getToken(r); t != nil {
		return "token:" + t.Name
	}
	return sessionUser(r)
}

// sessionUser is the username of the request's session, admin.DefaultUsername
// without one.
func sessionUser(r *http.Request) string {
	if u := getSession(r).User; u != "" {
		return u
	}
	return admin.DefaultUsername
}
