package web

import "net/http"

// Package request endpoints (admin panel phase F, section 6 of the design
// note). A parent asks one machine for package installs by name only: groups
// of the machine's own package file or built-in catalog names, never a
// command, a manager, a package file, a catalog, a repository, a path or a
// URL. Nothing installs without a person at the machine approving it in a
// terminal (`envmgr packages pending approve`). Options, create and cancel
// take the packages:request scope (a token's create stores a held draft and
// reaches no machine); send is session-only with a TOTP re-check; the lists
// are reads. The route table rows are in handler.go (apiRouteRules); every
// route registers through the routeRegistrar newWebStack passes, so the
// route-coverage test sees it.
//
// Phase F contracts (C0): every route answers 501 not_implemented, behind
// the same authentication, scope and idempotency checks as the real
// handlers. Work package F-5 builds them.

// codePackagesNotImplemented is the code of the stubs' 501.
const codePackagesNotImplemented = "not_implemented"

func registerPackagesRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/options", h.packagesOptions)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests", h.packagesCreate)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests/{id}/send", h.packagesSend)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests/{id}/cancel", h.packagesCancel)
	api.HandleFunc("GET /api/v1/machines/{machine}/packages/requests", h.packagesList)
	api.HandleFunc("GET /api/v1/machines/{machine}/packages/requests/{id}", h.packagesGet)
}

// packagesNotImplemented is the stubs' answer: nothing is read, stored or
// relayed.
func packagesNotImplemented(w http.ResponseWriter) {
	writeJSONErrorCode(w, http.StatusNotImplemented, "package requests are not implemented in this build", codePackagesNotImplemented)
}

// packagesOptions relays packages.options: the machine's package file groups
// and built-in catalog names.
func (h *apiHandlers) packagesOptions(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}

// packagesCreate creates a request: a session's is sent at once after a TOTP
// re-check; a token's is stored held on the hub.
func (h *apiHandlers) packagesCreate(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}

// packagesSend sends a held draft (session only, TOTP).
func (h *apiHandlers) packagesSend(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}

// packagesCancel cancels a request that is not running.
func (h *apiHandlers) packagesCancel(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}

// packagesList lists a machine's requests from the hub's mirror.
func (h *apiHandlers) packagesList(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}

// packagesGet returns one request from the hub's mirror.
func (h *apiHandlers) packagesGet(w http.ResponseWriter, r *http.Request) {
	packagesNotImplemented(w)
}
