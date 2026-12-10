package web

import (
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// First-run admin setup gate (phase G, G4, section 15.5). The /api/v1 tree
// runs limitAPIBody(withSetupGate(setup, setupMux, withAuth(...))) and "/"
// runs setupPageGate(setup, spaHandler()).
//
// C0 contract: both are pass-through stubs; the gate (404 for every setup
// path while an admin exists or setup is nil, the finished-marker answer,
// 503 setup_required for every other API path while no admin exists) and
// the page gate are wp-setup's.

// withSetupGate sends /api/v1/setup and /api/v1/setup/* to setupMux while
// setup is open, and every other API request to next.
func withSetupGate(setup *admin.Setup, setupMux *http.ServeMux, next http.Handler) http.Handler {
	_, _ = setup, setupMux
	return next
}

// setupPageGate redirects page requests to /setup while no admin exists and
// answers 404 for /setup once one does.
func setupPageGate(setup *admin.Setup, next http.Handler) http.Handler {
	_ = setup
	return next
}
