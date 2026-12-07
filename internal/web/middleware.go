package web

import (
	"context"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
)

const (
	sessionCookieName = "envmgr_session"
	csrfCookieName    = "envmgr_csrf"
)

type contextKey string

const sessionContextKey contextKey = "session"

// validateSession extracts the session cookie, validates it via SessionManager,
// and returns the session. Returns an error when the cookie is missing or the
// session is expired/not found.
func validateSession(r *http.Request, sessMgr *admin.SessionManager) (*admin.Session, error) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil, admin.ErrSessionNotFound
	}
	return sessMgr.Validate(c.Value)
}

// setSessionContext stores the validated session in the request context.
func setSessionContext(r *http.Request, sess *admin.Session) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionContextKey, sess))
}

// getSession retrieves the validated session from the request context.
// Panics if called outside the session middleware (programming error).
func getSession(r *http.Request) *admin.Session {
	s := r.Context().Value(sessionContextKey)
	if s == nil {
		panic("web: getSession called without session middleware")
	}
	return s.(*admin.Session)
}

// setSessionCookie sets the HttpOnly Secure SameSite=Strict session cookie.
func setSessionCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// setCSRFCookie sets the non-HttpOnly Secure SameSite=Strict CSRF cookie so
// JavaScript can read it for header submission.
func setCSRFCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// clearSessionCookies removes both session and CSRF cookies on logout or error.
func clearSessionCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}
