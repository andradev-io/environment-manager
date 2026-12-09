package web

import (
	"encoding/json"
	"net/http"
)

// Dotfiles endpoints (admin panel phase E, section 5 of the design note).
// They relay the five dotfiles operations to one machine, which acts only on
// its registered repository: no body key can name a path, a URL, a
// repository, a branch or an entry (strict decoding refuses every other key).
// Status, plan, pull and unlink take the dotfiles:write scope; a real link
// needs a session and a TOTP re-check (never a token). The route table rows
// are in handler.go (apiRouteRules); every route registers through the
// routeRegistrar newWebStack passes, so the route-coverage test sees it.
//
// Stubs (phase E contracts): every handler answers 501 and relays nothing.
// Work package E-4 builds them.

func registerDotfilesRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/status", h.dotfilesStatus)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/plan", h.dotfilesPlan)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/pull", h.dotfilesPull)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/link", h.dotfilesLink)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/unlink", h.dotfilesUnlink)
}

// codeNotImplemented answers a dotfiles route this build does not serve yet.
const codeNotImplemented = "not_implemented"

// writeJSONErrorCode answers status with {"error": msg, "code": code}: msg is
// the hub's fixed text, never a child's.
func writeJSONErrorCode(w http.ResponseWriter, status int, msg, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, err := json.Marshal(struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}{Error: msg, Code: code})
	if err != nil {
		b = []byte(`{"error":"internal error"}`)
	}
	_, _ = w.Write(append(b, '\n'))
}

// dotfilesNotImplemented is the stub answer of every dotfiles route.
func dotfilesNotImplemented(w http.ResponseWriter) {
	writeJSONErrorCode(w, http.StatusNotImplemented, "remote dotfiles control is not implemented in this build", codeNotImplemented)
}

// dotfilesStatus handles POST /api/v1/machines/{machine}/dotfiles/status.
func (h *apiHandlers) dotfilesStatus(w http.ResponseWriter, r *http.Request) {
	dotfilesNotImplemented(w)
}

// dotfilesPlan handles POST /api/v1/machines/{machine}/dotfiles/plan.
func (h *apiHandlers) dotfilesPlan(w http.ResponseWriter, r *http.Request) {
	dotfilesNotImplemented(w)
}

// dotfilesPull handles POST /api/v1/machines/{machine}/dotfiles/pull.
func (h *apiHandlers) dotfilesPull(w http.ResponseWriter, r *http.Request) {
	dotfilesNotImplemented(w)
}

// dotfilesLink handles POST /api/v1/machines/{machine}/dotfiles/link
// (session only, TOTP re-check).
func (h *apiHandlers) dotfilesLink(w http.ResponseWriter, r *http.Request) {
	dotfilesNotImplemented(w)
}

// dotfilesUnlink handles POST /api/v1/machines/{machine}/dotfiles/unlink.
func (h *apiHandlers) dotfilesUnlink(w http.ResponseWriter, r *http.Request) {
	dotfilesNotImplemented(w)
}
