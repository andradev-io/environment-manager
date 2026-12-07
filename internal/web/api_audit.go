package web

import (
	"net/http"
	"strconv"
)

// Phase C REST endpoints (audit view, tags, fan-out, templates). The
// orchestrator wires registerPhaseCRest into NewHandler (handler.go is being
// edited concurrently by another work package, so it is not touched here).
// All routes run under the same withSessionAndCSRF middleware as the rest of
// /api/v1: GET needs a session only, mutations need session + CSRF.
func registerPhaseCRest(api *http.ServeMux, h *apiHandlers) {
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

// listAudit handles GET /api/v1/audit?limit=&before=. Read-only; entries are
// names and results, never values (an audit entry never carries one).
type auditResponse struct {
	Entries []auditEntry `json:"entries"`
}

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
	// before is accepted for forward pagination compatibility; the current
	// file serves newest-first from its end.
	_ = r.URL.Query().Get("before")
	entries, err := readAuditLines(auditFor(h.parentDir).path, limit)
	if err != nil {
		h.log.Printf("audit read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if entries == nil {
		entries = []auditEntry{}
	}
	writeJSON(w, http.StatusOK, auditResponse{Entries: entries})
}
