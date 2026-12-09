package web

import (
	"errors"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// Grant removal (phase C7). Owner decision: the panel can only REMOVE a
// grant, never add one — there is deliberately no add-grant endpoint, so a
// stolen session cannot widen what a machine accepts.

// removableCaps are the caps a panel session may remove. Only these: there
// are no other caps today, and re-adding one needs the person at the child
// (a new invite for hosts and inventory; `envmgr agent allow dotfiles` for
// the child-local dotfiles allowance). Removing dotfiles drops the hub's
// mirror, so the hub refuses at once; the child narrows its own allowance at
// its next reconcile.
var removableCaps = map[string]bool{
	remote.CapHosts:     true,
	remote.CapInventory: true,
	remote.CapDotfiles:  true,
}

// removeGrant handles DELETE /api/v1/machines/{machine}/grants/{cap}.
// Body: {"totpCode": "..."}. The TOTP re-check (same limiter + replay
// prevention as reveal, session-only) protects against a hostile session
// blinding the admin by silently dropping a machine's grants. The hub
// enforces the removal at once (it refuses the capability from then on).
// For hosts and inventory the child is not told and keeps its own copy of
// the grant, which no longer matters because every such job goes through the
// hub. For dotfiles the child learns it from the caps of its next ping: its
// reconcile then deletes the person's local allowance (recorded before that
// ping), which only `envmgr agent allow dotfiles` on the machine gives back.
// Every removal attempt that passes the TOTP re-check is audited (D12).
func (h *apiHandlers) removeGrant(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	capName := r.PathValue("cap")
	if !removableCaps[capName] {
		writeJSONError(w, http.StatusBadRequest, "this grant cannot be removed from the panel (only hosts, inventory and dotfiles)")
		return
	}
	var req struct {
		TOTPCode string `json:"totpCode"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !h.checkTOTP(w, r, req.TOTPCode) {
		return
	}
	ae := &auditEntry{Machine: machine, Op: "grants.remove", Target: capName}
	if err := h.hub.State().RemoveAgentCap(machine, capName); err != nil {
		switch {
		case errors.Is(err, remote.ErrAgentNotFound):
			h.hdlAuditResult(r, ae, false, "machine not found")
			writeJSONError(w, http.StatusNotFound, "machine not found")
		case errors.Is(err, remote.ErrCapNotGranted):
			h.hdlAuditResult(r, ae, false, "grant not held")
			writeJSONError(w, http.StatusNotFound, "the machine does not hold this grant")
		case errors.Is(err, remote.ErrCleanupIncomplete):
			// The grant is gone; only the machine's stored inventory could
			// not be dropped. Report the removal as done and keep the detail
			// in the hub log.
			h.log.Printf("grant removed: machine=%q cap=%s (warning: %v)", machine, capName, err)
			h.hdlAuditResult(r, ae, true, "")
			writeJSON(w, http.StatusOK, writeResponse{OK: true})
		default:
			h.log.Printf("grant removal: machine=%q cap=%s error: %v", machine, capName, err)
			h.hdlAuditResult(r, ae, false, "internal error")
			writeJSONError(w, http.StatusInternalServerError, "internal error")
		}
		return
	}
	// Names only, never anything secret.
	h.log.Printf("grant removed: machine=%q cap=%s", machine, capName)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}
