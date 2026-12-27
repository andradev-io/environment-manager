package web

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// NewHandler returns an http.Handler that routes /api/v1/* to the API
// handlers and everything else to the embedded SPA. Every /api/v1 request
// passes, in this order: the body cap (limitAPIBody), authentication
// (withAuth: an API token and its scope, or a session and its CSRF token),
// the Idempotency-Key layer, then its route. parentDir is the
// ENVMGR_HOME/parent directory (recovery codes, tokens, audit log).
func NewHandler(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error), parentDir string, logger *log.Logger) http.Handler {
	return NewHandlerWithSetup(hub, sessMgr, credsLoader, parentDir, logger, nil, nil)
}

// NewHandlerWithSetup is NewHandler with the first-run admin setup (phase G,
// G4) and the admin-id check. A nil setup means "admin present, no setup":
// every non-setup request reaches withAuth unchanged and every setup path
// answers 404. adminID, when set, returns the current admin id, against which
// withAuth checks every session and token (nil = no check). The one
// production caller is server.go's web starter.
func NewHandlerWithSetup(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error),
	parentDir string, logger *log.Logger, setup *admin.Setup, adminID func() (string, error)) http.Handler {
	return newWebStackWithSetup(hub, sessMgr, credsLoader, parentDir, logger, setup, adminID).top
}

// webStack is what NewHandler builds, kept together so tests can reach the
// registered routes, the idempotency cache and the bearer guard.
type webStack struct {
	top         http.Handler   // root behind the security headers: what the listener serves
	root        *http.ServeMux // "/" serves the SPA, "/api/v1/" the API
	api         *http.ServeMux // the /api/v1 routes
	routes      *routeRecorder
	setupRoutes *setupRouteRecorder // the /api/v1/setup routes, outside withAuth and apiRouteRules
	idem        *idempotencyCache
	guard       *bearerGuard
	h           *apiHandlers
}

func newWebStack(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error), parentDir string, logger *log.Logger) *webStack {
	return newWebStackWithSetup(hub, sessMgr, credsLoader, parentDir, logger, nil, nil)
}

func newWebStackWithSetup(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error),
	parentDir string, logger *log.Logger, setup *admin.Setup, adminID func() (string, error)) *webStack {
	if logger == nil {
		logger = log.Default()
	}
	h := &apiHandlers{hub: hub, sessMgr: sessMgr, credsLoader: credsLoader, parentDir: parentDir, limiter: admin.NewLoginLimiter(), revealLimiter: newRevealLimiter(), log: logger,
		loginSlots: make(chan struct{}, loginSlotCount)}
	routes := newRouteRecorder()
	h.registerCoreRoutes(routes)
	// Every route registers through the recorder, so the route-coverage test
	// sees them all; it also scans the package source and fails on a route
	// registered on the mux directly.
	registerPhaseCRest(routes, h)
	registerTokenRest(routes, h)
	RegisterWebhookRest(routes, h)
	registerDotfilesRest(routes, h)
	registerPackagesRest(routes, h)
	registerConfigRest(routes, h)
	registerConfigServersRest(routes, h)
	registerInvitesRest(routes, h)
	s := &webStack{api: routes.mux, routes: routes, setupRoutes: newSetupRouteRecorder(), h: h}
	// The first-run setup routes (phase G, G4) live on their own mux behind
	// the setup gate: no token, session or idempotency key reaches them.
	registerSetupRest(s.setupRoutes, h)
	s.idem = newIdempotencyCache(func(r *http.Request) idemPolicy { return routePolicy(s.api, r) })
	s.guard = newBearerGuard(parentDir, logger)
	s.root = http.NewServeMux()
	s.root.Handle("/api/v1/", limitAPIBody(withSetupGate(setup, s.setupRoutes.mux, withAuth(s.api, sessMgr, s.idem, s.guard, adminID))))
	// The child API (/v1/agent/*, /v1/enroll) lives on the child listener and
	// the admin API (/admin/v1/*) on the loopback admin listener, never here:
	// their paths answer 404, not the panel's page, so nothing on this
	// listener looks like either.
	s.root.Handle("/v1/", http.NotFoundHandler())
	s.root.Handle("/admin/", http.NotFoundHandler())
	s.root.Handle("/", setupPageGate(setup, spaHandler()))
	s.top = withSecurityHeaders(s.root)
	return s
}

// registerCoreRoutes registers the routes whose handlers live outside the
// phase C and D register functions.
func (h *apiHandlers) registerCoreRoutes(api routeRegistrar) {
	api.HandleFunc("POST /api/v1/login", h.login)
	api.HandleFunc("POST /api/v1/logout", h.logout)
	api.HandleFunc("GET /api/v1/session", h.sessionProbe)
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
}

// routeRegistrar is what registering a route needs from the API mux; both
// *http.ServeMux and *routeRecorder satisfy it.
type routeRegistrar interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// routeRecorder registers routes on its mux and remembers every pattern, so
// a test can list what is registered (http.ServeMux cannot list its
// patterns).
type routeRecorder struct {
	mux      *http.ServeMux
	patterns []string
}

func newRouteRecorder() *routeRecorder { return &routeRecorder{mux: http.NewServeMux()} }

// HandleFunc records pattern and registers handler for it.
func (rr *routeRecorder) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	rr.patterns = append(rr.patterns, pattern)
	rr.mux.HandleFunc(pattern, handler)
}

// setupRouteRegistrar is what registering a first-run setup route needs
// (registerSetupRest). Only *setupRouteRecorder satisfies it, so a setup
// route can never land on the API mux, and an API route never on the setup
// mux.
type setupRouteRegistrar interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
	setupMux()
}

// setupRouteRecorder registers the setup routes on the setup mux and
// remembers every pattern, as routeRecorder does for the API routes.
type setupRouteRecorder struct {
	mux      *http.ServeMux
	patterns []string
}

func newSetupRouteRecorder() *setupRouteRecorder { return &setupRouteRecorder{mux: http.NewServeMux()} }

// HandleFunc records pattern and registers handler for it on the setup mux.
func (rr *setupRouteRecorder) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	rr.patterns = append(rr.patterns, pattern)
	rr.mux.HandleFunc(pattern, handler)
}

func (rr *setupRouteRecorder) setupMux() {}

// scopeNever marks a route no token may call, whatever scopes it holds.
const scopeNever = "(never-for-tokens)"

// idemPolicy is what the Idempotency-Key layer does on a state-changing route
// (D5). A read route has none (the layer ignores reads).
type idemPolicy string

const (
	// idemNone: the key is ignored and nothing is stored.
	idemNone idemPolicy = "none"
	// idemMarker: the 2xx body holds a one-time secret, so only a marker is
	// kept and a replay is refused without it.
	idemMarker idemPolicy = "marker"
	// idemCache: a 2xx response is stored and replayed.
	idemCache idemPolicy = "cache"
)

// routeRule is one row of the route table: the scope a token needs (or
// scopeNever) and, for a state-changing route, its idempotency policy.
type routeRule struct {
	scope string
	idem  idemPolicy
}

// apiRouteRules covers every registered /api/v1 route, keyed by its pattern
// exactly as registered (method included). withAuth and the Idempotency-Key
// layer look a request's rule up by the pattern the API mux itself matches
// (routeRuleFor), so no second path matcher can drift from the mux. A route
// without an entry is closed to tokens (deny by default). The route-coverage
// test fails when a registered route has no entry, a write has no policy, or
// an entry has no route.
var apiRouteRules = map[string]routeRule{
	// Never for tokens (owner decisions): login, logout and the panel's
	// session probe (it reports on the browser session); reveal (values,
	// tied to the session TOTP); grant removal (tokens cannot change
	// grants); the token endpoints (no admin actions). D11 adds the other
	// TOTP-gated actions (hosts apply and unapply) and the hub-side tag and
	// template writes.
	"POST /api/v1/login":                                       {scope: scopeNever, idem: idemNone},
	"POST /api/v1/logout":                                      {scope: scopeNever, idem: idemNone},
	"GET /api/v1/session":                                      {scope: scopeNever},
	"POST /api/v1/profiles/{name}/reveal":                      {scope: scopeNever, idem: idemNone},
	"DELETE /api/v1/machines/{machine}/grants/{cap}":           {scope: scopeNever, idem: idemCache},
	"POST /api/v1/machines/{machine}/profiles/{profile}/apply": {scope: scopeNever, idem: idemCache},
	"POST /api/v1/machines/{machine}/hosts/apply":              {scope: scopeNever, idem: idemCache},
	"POST /api/v1/tags":                                        {scope: scopeNever, idem: idemCache},
	"PUT /api/v1/templates/{name}":                             {scope: scopeNever, idem: idemCache},
	"DELETE /api/v1/templates/{name}":                          {scope: scopeNever, idem: idemCache},
	"POST /api/v1/tokens":                                      {scope: scopeNever, idem: idemMarker},
	"GET /api/v1/tokens":                                       {scope: scopeNever},
	"DELETE /api/v1/tokens/{name}":                             {scope: scopeNever, idem: idemCache},
	// Phase E: a real link needs a session and a TOTP re-check.
	"POST /api/v1/machines/{machine}/dotfiles/link": {scope: scopeNever, idem: idemCache},
	// Phase F: sending a package request a token drafted needs a session and
	// a TOTP re-check.
	"POST /api/v1/machines/{machine}/packages/requests/{id}/send": {scope: scopeNever, idem: idemCache},
	// Phase G: attaching a config-server source needs a session and a TOTP
	// re-check.
	"PUT /api/v1/machines/{machine}/profiles/{profile}/source": {scope: scopeNever, idem: idemCache},
	// The config servers saved in the panel: hub-side state, like templates.
	"PUT /api/v1/config-servers/{name}":    {scope: scopeNever, idem: idemCache},
	"DELETE /api/v1/config-servers/{name}": {scope: scopeNever, idem: idemCache},
	// Invites enroll machines: an admin action, like the token endpoints. A
	// create answers with the join code, which is never kept for a replay.
	"POST /api/v1/invites":          {scope: scopeNever, idem: idemMarker},
	"GET /api/v1/invites":           {scope: scopeNever},
	"DELETE /api/v1/invites/{name}": {scope: scopeNever, idem: idemCache},

	// Reads.
	"GET /api/v1/machines":                  {scope: "read"},
	"GET /api/v1/machines/{name}":           {scope: "read"},
	"GET /api/v1/machines/{name}/inventory": {scope: "read"},
	"GET /api/v1/profiles":                  {scope: "read"},
	"GET /api/v1/profiles/{name}":           {scope: "read"},
	"GET /api/v1/audit":                     {scope: "read"},
	"GET /api/v1/tags":                      {scope: "read"},
	"GET /api/v1/templates":                 {scope: "read"},
	"GET /api/v1/config-servers":            {scope: "read"},

	// Profile writes, single machine and fan-out (template push included).
	"PUT /api/v1/machines/{machine}/profiles/{profile}":        {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/profiles/{profile}/set":   {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/profiles/{profile}/unset": {scope: "profiles:write", idem: idemCache},
	"DELETE /api/v1/machines/{machine}/profiles/{profile}":     {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/fanout/use":                                  {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/fanout/unset":                                {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/fanout/delete":                               {scope: "profiles:write", idem: idemCache},
	"POST /api/v1/fanout/push-template":                        {scope: "profiles:write", idem: idemCache},
	// Phase G: detaching a config-server source only narrows, like delete.
	"DELETE /api/v1/machines/{machine}/profiles/{profile}/source": {scope: "profiles:write", idem: idemCache},

	// Hosts writes (the hosts grant still applies on the hub and the child).
	"POST /api/v1/machines/{machine}/hosts":                 {scope: "hosts:write", idem: idemCache},
	"DELETE /api/v1/machines/{machine}/hosts/{hostname}":    {scope: "hosts:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/hosts/{group}/enabled": {scope: "hosts:write", idem: idemCache},

	// Dotfiles (phase E; the dotfiles allowance still applies on the hub and
	// the child). Status and plan are POST: they make the child run git and
	// walk its home folder, which a read token must not trigger. Link is
	// session-only (above).
	"POST /api/v1/machines/{machine}/dotfiles/status": {scope: "dotfiles:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/dotfiles/plan":   {scope: "dotfiles:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/dotfiles/pull":   {scope: "dotfiles:write", idem: idemCache},
	"POST /api/v1/machines/{machine}/dotfiles/unlink": {scope: "dotfiles:write", idem: idemCache},

	// Package requests (phase F; the packages allowance still applies on the
	// hub and the child, and nothing installs without a person approving it
	// at the machine). Options is POST: it makes the child read its package
	// file and catalog. A token's create stores a held draft only; send is
	// session-only (above).
	"POST /api/v1/machines/{machine}/packages/options":              {scope: "packages:request", idem: idemCache},
	"POST /api/v1/machines/{machine}/packages/requests":             {scope: "packages:request", idem: idemCache},
	"POST /api/v1/machines/{machine}/packages/requests/{id}/cancel": {scope: "packages:request", idem: idemCache},
	"GET /api/v1/machines/{machine}/packages/requests":              {scope: "read"},
	"GET /api/v1/machines/{machine}/packages/requests/{id}":         {scope: "read"},

	// Webhook administration. Subscription create answers the signing secret
	// once: a marker only.
	"GET /api/v1/webhooks/subscriptions":                 {scope: "webhooks:admin"},
	"POST /api/v1/webhooks/subscriptions":                {scope: "webhooks:admin", idem: idemMarker},
	"DELETE /api/v1/webhooks/subscriptions/{id}":         {scope: "webhooks:admin", idem: idemCache},
	"GET /api/v1/webhooks/subscriptions/{id}/deliveries": {scope: "webhooks:admin"},
	"POST /api/v1/webhooks/deliveries/{id}/resend":       {scope: "webhooks:admin", idem: idemCache},
}

// routeRuleFor returns the rule of the route the API mux would serve r with,
// found through the mux's own match. ok is false when no registered route
// serves r (the mux answers 404 or 405) or the route has no rule.
func routeRuleFor(api *http.ServeMux, r *http.Request) (routeRule, bool) {
	_, pattern := api.Handler(r)
	rule, ok := apiRouteRules[pattern]
	return rule, ok
}

// routePolicy is the idempotency policy of the route serving r ("" for a
// request no route with a rule serves: the layer then stays out of the way).
func routePolicy(api *http.ServeMux, r *http.Request) idemPolicy {
	rule, ok := routeRuleFor(api, r)
	if !ok {
		return ""
	}
	return rule.idem
}

// withSessionAndCSRF wraps the API so every request under /api/v1/ except
// POST /api/v1/login requires a valid session, and state-changing methods also
// require a matching CSRF token. Its refusals are written before next runs,
// so they never reach the idempotency layer behind it.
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
	// loginLocks remembers which login lock was already reported (the zero
	// value is ready to use).
	loginLocks loginLockNotices
	// loginSlots bounds the login credential checks running at once (phase
	// G, decision G1-9): a login takes a slot after the lock checks and the
	// decode, for the argon2id and recovery-code work.
	//
	// C0 contract: made here with capacity loginSlotCount; wp-auth uses it.
	loginSlots chan struct{}
}

// loginSlotCount is the number of login credential checks that may run at
// the same time.
const loginSlotCount = 4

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
