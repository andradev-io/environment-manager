package web

import (
	"context"
	"io/fs"
	"net/http"
	"strings"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// First-run admin setup gate (phase G, G4, section 15.5). The /api/v1 tree
// runs limitAPIBody(withSetupGate(setup, setupMux, withAuth(...))) and "/"
// runs setupPageGate(setup, spaHandler()).
//
// Presence of an admin is asked of the Setup on every request (never a value
// cached at start). A nil Setup means "admin present, no setup": every
// non-setup request goes on unchanged and every setup path answers 404.

// isSetupAPIPath reports whether path is a first-run setup route's.
func isSetupAPIPath(path string) bool {
	return path == "/api/v1/setup" || strings.HasPrefix(path, "/api/v1/setup/")
}

// withSetupGate sends /api/v1/setup and /api/v1/setup/* to setupMux while
// setup is open, and every other API request to next.
//
// While an admin exists (or setup is nil) every setup path, any method,
// answers 404 before anything is dispatched, so no 405 or other status says
// what is there. The one exception is the finished marker: a POST
// /api/v1/setup/finish carrying the cookie of the session that just
// finished, which after the content-type, Origin and CSRF checks answers 200
// {"username", "signInRequired": true} (it grants nothing).
//
// While no admin exists every other API path answers 503 setup_required
// before authentication, so no session, API token or idempotency replay
// reaches anything.
func withSetupGate(setup *admin.Setup, setupMux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSetupAPIPath(r.URL.Path) {
			setNoStore(w)
			if setup == nil || setup.AdminPresent() {
				if setup != nil && r.Method == http.MethodPost && r.URL.Path == "/api/v1/setup/finish" {
					if id := cookieValue(r, setupCookieName); id != "" {
						if _, ok := setup.FinishedBy(id); ok {
							finishedMarkerAnswer(w, r, setup, id)
							return
						}
					}
				}
				writeJSONError(w, http.StatusNotFound, "not found")
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), setupContextKey, setup))
			setupMux.ServeHTTP(w, r)
			return
		}
		if setup != nil && !setup.AdminPresent() {
			writeJSONErrorCode(w, http.StatusServiceUnavailable, setupRequiredText, "setup_required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// finishedMarkerAnswer answers a repeat of a finish that succeeded (route 7)
// after the checks every setup POST passes.
func finishedMarkerAnswer(w http.ResponseWriter, r *http.Request, setup *admin.Setup, id string) {
	if !setupRequestChecks(w, r) {
		return
	}
	user, ok := setup.FinishedWith(id, r.Header.Get("X-CSRF-Token"), cookieValue(r, setupCSRFCookieName))
	if !ok {
		writeJSONError(w, http.StatusForbidden, "invalid CSRF token")
		return
	}
	writeSetupSignIn(w, user)
}

// setupPageGate redirects page requests to /setup while no admin exists and
// answers 404 for /setup once one does (or with a nil setup). Embedded files
// (the scripts, styles and icons the setup page itself needs) are served
// either way.
func setupPageGate(setup *admin.Setup, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup" || r.URL.Path == "/setup/" {
			if setup == nil || setup.AdminPresent() {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("<!DOCTYPE html><title>Not found</title><p>Not found</p>\n"))
				return
			}
			setNoStore(w)
			next.ServeHTTP(w, r)
			return
		}
		if setup != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && !isEmbeddedAsset(r.URL.Path) && !setup.AdminPresent() {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// panelFiles is the embedded panel's file tree; a variable only so a test can
// stand in a built panel's assets (the repository holds only the placeholder
// page).
var panelFiles = func() fs.FS {
	root, err := fs.Sub(panelFS, "dist")
	if err != nil {
		return nil
	}
	return root
}

// isEmbeddedAsset reports whether path names a file of the embedded panel
// other than its page (index.html): the assets the setup page loads.
func isEmbeddedAsset(path string) bool {
	name := strings.TrimPrefix(path, "/")
	if name == "" || name == "index.html" {
		return false
	}
	root := panelFiles()
	if root == nil {
		return false
	}
	st, err := fs.Stat(root, name)
	return err == nil && !st.IsDir()
}
