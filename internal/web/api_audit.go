package web

import (
	"errors"
	"net/http"
	"strconv"
)

// Phase C REST endpoints (audit view, tags, fan-out, templates), wired into
// NewHandler. Like the rest of /api/v1 they run behind withAuth
// (middleware.go): a request is either the admin session (a state-changing
// method also needs the CSRF token) or an API token holding the scope its
// route has in apiRouteRules (handler.go), which is the place to look before
// assuming who can call a route. Here: GET /api/v1/audit, /tags and
// /templates are open to tokens with the read scope, so whatever an audit
// entry holds can be read with a read token; the fan-out routes, template
// push included, take profiles:write tokens; tag and template writes are
// session-only (scopeNever).
func registerPhaseCRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("GET /api/v1/audit", h.listAudit)
	api.HandleFunc("POST /api/v1/tags", h.setMachineTags)
	api.HandleFunc("GET /api/v1/tags", h.listTags)
	api.HandleFunc("POST /api/v1/fanout/use", h.fanoutUse)
	api.HandleFunc("POST /api/v1/fanout/unset", h.fanoutUnset)
	api.HandleFunc("POST /api/v1/fanout/delete", h.fanoutDelete)
	api.HandleFunc("POST /api/v1/fanout/push-template", h.fanoutPushTemplate)
	api.HandleFunc("GET /api/v1/templates", h.listTemplates)
	api.HandleFunc("PUT /api/v1/templates/{name}", h.putTemplate)
	api.HandleFunc("DELETE /api/v1/templates/{name}", h.deleteTemplate)
}

// auditResponse is one page of the audit log: entries newest first, and
// next, the before cursor of the next older page (omitted when nothing
// older is left).
type auditResponse struct {
	Entries []auditEntry `json:"entries"`
	Next    string       `json:"next,omitempty"`
}

// listAudit handles GET /api/v1/audit?limit=&before=. Read-only; entries are
// names and results, never values (an audit entry never carries one). They
// come from the current file and then the rotated files, so paging with
// next reaches every retained entry. The cursor is opaque (hdlPage in
// audit.go); a malformed cursor, one in the older two-part form, or one
// into a file that rotation has deleted or may have deleted answers 400,
// and the client starts again from the newest page.
func (h *apiHandlers) listAudit(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 1000 {
			writeJSONError(w, http.StatusBadRequest, "limit must be between 1 and 1000")
			return
		}
		limit = n
	}
	entries, next, err := auditFor(h.parentDir).hdlPage(r.URL.Query().Get("before"), limit)
	if errors.Is(err, errHdlBadCursor) {
		writeJSONError(w, http.StatusBadRequest, errHdlBadCursor.Error())
		return
	}
	if err != nil {
		h.log.Printf("audit read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, auditResponse{Entries: entries, Next: next})
}
