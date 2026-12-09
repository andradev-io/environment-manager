package web

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// NewHandler returns an http.Handler that routes /api/v1/* to API handlers
// (with session and CSRF middleware) and everything else to the embedded SPA.
// parentDir is the ENVMGR_HOME/parent directory used for recovery code
// consumption and admin-creds.json access.
func NewHandler(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error), parentDir string, logger *log.Logger) http.Handler {
	if logger == nil {
		logger = log.Default()
	}
	api := http.NewServeMux()
	h := &apiHandlers{hub: hub, sessMgr: sessMgr, credsLoader: credsLoader, parentDir: parentDir, limiter: admin.NewLoginLimiter(), revealLimiter: newRevealLimiter(), log: logger}
	api.HandleFunc("POST /api/v1/login", h.login)
	api.HandleFunc("POST /api/v1/logout", h.logout)
	api.HandleFunc("GET /api/v1/machines", h.listMachines)
	api.HandleFunc("GET /api/v1/machines/{name}", h.getMachine)
	api.HandleFunc("GET /api/v1/machines/{name}/inventory", h.getMachineInventory)
	api.HandleFunc("GET /api/v1/profiles", h.listProfiles)
	api.HandleFunc("GET /api/v1/profiles/{name}", h.getProfile)
	api.HandleFunc("POST /api/v1/profiles/{name}/reveal", h.revealProfile)
	// Phase C2: profile writes relayed through Hub.Relay.
	api.HandleFunc("PUT /api/v1/machines/{machine}/profiles/{profile}", h.putProfile)
	api.HandleFunc("POST /api/v1/machines/{machine}/profiles/{profile}/set", h.setProfileVariable)
	api.HandleFunc("POST /api/v1/machines/{machine}/profiles/{profile}/unset", h.unsetProfileVariable)
	api.HandleFunc("DELETE /api/v1/machines/{machine}/profiles/{profile}", h.deleteProfile)
	// Phase C3: hosts writes behind the hosts grant (the child re-checks it).
	api.HandleFunc("POST /api/v1/machines/{machine}/profiles/{profile}/apply", h.applyProfileHosts)
	api.HandleFunc("POST /api/v1/machines/{machine}/hosts/apply", h.hostsUnapply)
	api.HandleFunc("POST /api/v1/machines/{machine}/hosts", h.hostsAdd)
	api.HandleFunc("DELETE /api/v1/machines/{machine}/hosts/{hostname}", h.hostsRemove)
	api.HandleFunc("POST /api/v1/machines/{machine}/hosts/{group}/enabled", h.hostsSetGroup)
	// Phase C7: grant removal (remove-only; there is no add-grant endpoint).
	api.HandleFunc("DELETE /api/v1/machines/{machine}/grants/{cap}", h.removeGrant)
	// Phase C4-C6: audit log, tags, fan-out and templates (same session+CSRF
	// middleware applies to everything under /api/v1).
	registerPhaseCRest(api, h)
	// Phase D: API token management (session-only, never for tokens) and the
	// webhook subscription/delivery REST layer.
	registerTokenRest(api, h)
	RegisterWebhookRest(api, h)
	mux := http.NewServeMux()
	idem := newIdempotencyCache()
	sessionHandler := idem.handler(sessionRequester(), withSessionAndCSRF(api, sessMgr))
	mux.Handle("/api/v1/", withAuth(api, sessionHandler, idem, parentDir, logger))
	mux.Handle("/", spaHandler())
	return mux
}

// routeScope is one entry of the token route-scope table. scopeNever
// marks routes a token may NEVER reach (login/logout, reveal, grant removal,
// the token endpoints themselves): a bearer request is 403 before the handler.
type routeScope struct {
	method string
	pattern string
	scope  string
}

// scopeNever marks a route no token may call, whatever scopes it holds.
const scopeNever = "(never-for-tokens)"

// routeScopes covers EVERY registered /api/v1 route (handler.go,
// registerPhaseCRest, registerTokenRest, RegisterWebhookRest). Adding an
// endpoint without an entry here fails the route-coverage test.
var routeScopes = []routeScope{
	{"POST", "/api/v1/login", scopeNever},
	{"POST", "/api/v1/logout", scopeNever},
	{"GET", "/api/v1/machines", "read"},
	{"GET", "/api/v1/machines/{name}", "read"},
	{"GET", "/api/v1/machines/{name}/inventory", "read"},
	{"GET", "/api/v1/profiles", "read"},
	{"GET", "/api/v1/profiles/{name}", "read"},
	{"POST", "/api/v1/profiles/{name}/reveal", scopeNever},
	{"PUT", "/api/v1/machines/{machine}/profiles/{profile}", "profiles:write"},
	{"POST", "/api/v1/machines/{machine}/profiles/{profile}/set", "profiles:write"},
	{"POST", "/api/v1/machines/{machine}/profiles/{profile}/unset", "profiles:write"},
	{"DELETE", "/api/v1/machines/{machine}/profiles/{profile}", "profiles:write"},
	{"POST", "/api/v1/machines/{machine}/profiles/{profile}/apply", "hosts:write"},
	{"POST", "/api/v1/machines/{machine}/hosts/apply", "hosts:write"},
	{"POST", "/api/v1/machines/{machine}/hosts", "hosts:write"},
	{"DELETE", "/api/v1/machines/{machine}/hosts/{hostname}", "hosts:write"},
	{"POST", "/api/v1/machines/{machine}/hosts/{group}/enabled", "hosts:write"},
	{"DELETE", "/api/v1/machines/{machine}/grants/{cap}", scopeNever},
	{"GET", "/api/v1/audit", "read"},
	{"POST", "/api/v1/tags", "profiles:write"},
	{"GET", "/api/v1/tags", "read"},
	{"POST", "/api/v1/fanout/use", "profiles:write"},
	{"POST", "/api/v1/fanout/unset", "profiles:write"},
	{"POST", "/api/v1/fanout/delete", "profiles:write"},
	{"POST", "/api/v1/fanout/push-template", "profiles:write"},
	{"GET", "/api/v1/templates", "read"},
	{"PUT", "/api/v1/templates/{name}", "profiles:write"},
	{"DELETE", "/api/v1/templates/{name}", "profiles:write"},
	{"POST", "/api/v1/tokens", scopeNever},
	{"GET", "/api/v1/tokens", scopeNever},
	{"DELETE", "/api/v1/tokens/{name}", scopeNever},
	{"GET", "/api/v1/webhooks/subscriptions", "webhooks:admin"},
	{"POST", "/api/v1/webhooks/subscriptions", "webhooks:admin"},
	{"DELETE", "/api/v1/webhooks/subscriptions/{id}", "webhooks:admin"},
	{"GET", "/api/v1/webhooks/subscriptions/{id}/deliveries", "webhooks:admin"},
	{"POST", "/api/v1/webhooks/deliveries/{id}/resend", "webhooks:admin"},
}

// routeScopeFor resolves the required scope for method+path by segment
// matching: a {name} pattern segment matches any single non-empty segment.
func routeScopeFor(method, path string) (scope string, ok bool) {
	for _, rs := range routeScopes {
		if rs.method != method {
			continue
		}
		if pathSegmentsMatch(rs.pattern, path) {
			return rs.scope, true
		}
	}
	return "", false
}

// pathSegmentsMatch reports whether pattern matches path segment by segment
// (both rooted; {var} segments match any non-empty segment).
func pathSegmentsMatch(pattern, path string) bool {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	ss := strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(ss) {
		return false
	}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if ss[i] == "" {
				return false
			}
			continue
		}
		if p != ss[i] {
			return false
		}
	}
	return true
}

// withSessionAndCSRF wraps the API mux so every request under /api/v1/ except
// POST /api/v1/login requires a valid session, and state-changing methods also
// require a matching CSRF token.
func withSessionAndCSRF(api http.Handler, sessMgr *admin.SessionManager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/login" && r.Method == http.MethodPost {
			api.ServeHTTP(w, r)
			return
		}
		sess, err := validateSession(r, sessMgr)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		if isStateChanging(r.Method) {
			headerToken := r.Header.Get("X-CSRF-Token")
			cookieToken := cookieValue(r, csrfCookieName)
			if !admin.ValidateToken(sess, headerToken, cookieToken) {
				writeJSONError(w, http.StatusForbidden, "invalid CSRF token")
				return
			}
		}
		r = setSessionContext(r, sess)
		api.ServeHTTP(w, r)
	})
}

func isStateChanging(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
		return true
	}
	return false
}

func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// apiHandlers groups the shared dependencies for all API endpoints.
type apiHandlers struct {
	hub           *remote.Hub
	sessMgr       *admin.SessionManager
	credsLoader   func() (*admin.AdminCreds, error)
	parentDir     string // ENVMGR_HOME/parent for recovery code consumption
	limiter       *admin.LoginLimiter
	revealLimiter *revealLimiter
	log           *log.Logger
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: msg})
	if err != nil {
		b = []byte(`{"error":"internal error"}` + "\n")
	}
	_, _ = w.Write(append(b, '\n'))
}
