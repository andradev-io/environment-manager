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
// (a new invite for hosts and inventory; `envmgr agent allow dotfiles`,
// `envmgr agent allow packages` or `envmgr agent allow config` for the
// child-local allowances). Removing dotfiles, packages or config drops the
// hub's mirror, so the hub refuses at once;
// the child narrows its own allowance at its next reconcile. Removing
// packages also cancels the machine's held drafts and its open request that
// is not running (packagesGrantRemoved).
var removableCaps = map[string]bool{
	remote.CapHosts:     true,
	remote.CapInventory: true,
	remote.CapDotfiles:  true,
	remote.CapPackages:  true,
	remote.CapConfig:    true,
}

// grantNotRemovableText refuses a cap outside removableCaps.
const grantNotRemovableText = "this grant cannot be removed from the panel (only hosts, inventory, dotfiles, packages and config)"

// grantRemoveResponse is the answer of a removal. For the packages grant it
// also says how many held drafts were cancelled and what became of the
// machine's open request (grantRequestNone and the others): whether the
// cancel reached the machine.
type grantRemoveResponse struct {
	OK              bool   `json:"ok"`
	CancelledDrafts *int   `json:"cancelledDrafts,omitempty"`
	OpenRequest     string `json:"openRequest,omitempty"`
}

// removeGrant handles DELETE /api/v1/machines/{machine}/grants/{cap}.
// Body: {"totpCode": "..."}. The TOTP re-check (same limiter + replay
// prevention as reveal, session-only) protects against a hostile session
// blinding the admin by silently dropping a machine's grants. The hub
// enforces the removal at once (it refuses the capability from then on,
// a job already waiting in the queue included). For hosts and inventory the
// child is not told and keeps its own copy of the grant, which no longer
// matters because every such job goes through the hub. For dotfiles the
// child learns it from the caps of its next ping: its reconcile then deletes
// the person's local allowance (recorded before that ping), which only
// `envmgr agent allow dotfiles` on the machine gives back.
//
// Order: session-only, the names, the body, a code given; then the cheap
// refusals the hub's own record decides (unknown machine, grant not held),
// answered and audited without spending the code; only then is the code
// verified and its step claimed. A wrong code is refused (401, 429) and not
// audited; every attempt past the code is audited (D12).
func (h *apiHandlers) removeGrant(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	capName := r.PathValue("cap")
	if !removableCaps[capName] {
		writeJSONError(w, http.StatusBadRequest, grantNotRemovableText)
		return
	}
	var req struct {
		TOTPCode string `json:"totpCode"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !hdlTOTPCodeGiven(w, r, req.TOTPCode, "totpCode") {
		return
	}
	ae := &auditEntry{Machine: machine, Op: "grants.remove", Target: capName}
	if err := grantNotRemovable(h.hub.State(), machine, capName); err != nil {
		h.grantRemovalFailed(w, r, machine, capName, ae, err)
		return
	}
	if !h.checkTOTP(w, r, req.TOTPCode) {
		return
	}
	if err := h.hub.State().RemoveAgentCap(machine, capName); err != nil {
		if errors.Is(err, remote.ErrCleanupIncomplete) {
			// The grant is gone; only the machine's stored inventory could
			// not be dropped. Report the removal as done and keep the detail
			// in the hub log.
			h.log.Printf("grant removed: machine=%q cap=%s (warning: %v)", machine, capName, err)
			h.hdlAuditResult(r, ae, true, "")
			writeJSON(w, http.StatusOK, h.grantRemoved(r, machine, capName))
			return
		}
		h.grantRemovalFailed(w, r, machine, capName, ae, err)
		return
	}
	// Names only, never anything secret.
	h.log.Printf("grant removed: machine=%q cap=%s", machine, capName)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, h.grantRemoved(r, machine, capName))
}

// grantRemoved does what follows the removal of capName and builds the
// answer: for packages, the cancels of packagesGrantRemoved, each audited
// after the grants.remove line.
func (h *apiHandlers) grantRemoved(r *http.Request, machine, capName string) grantRemoveResponse {
	if capName != remote.CapPackages {
		return grantRemoveResponse{OK: true}
	}
	drafts, open := h.packagesGrantRemoved(r, machine)
	return grantRemoveResponse{OK: true, CancelledDrafts: &drafts, OpenRequest: open}
}

// grantNotRemovable returns the error RemoveAgentCap would refuse the
// removal with because of the machine's record alone: ErrAgentNotFound for
// an unknown machine, ErrCapNotGranted when it does not hold capName, or the
// error reading agents.json. It returns nil when the removal may go on;
// RemoveAgentCap checks the record again under the hub state lock.
func grantNotRemovable(state *remote.HubState, machine, capName string) error {
	rec, err := state.Agent(machine)
	if err != nil {
		return err
	}
	if !remote.HasCap(rec.Caps, capName) {
		return remote.ErrCapNotGranted
	}
	return nil
}

// grantRemovalFailed answers and audits (ae) a grant removal that failed with
// err, before or after the TOTP re-check: 404 for an unknown machine or a
// grant not held, otherwise a generic 500 whose detail goes to the hub log
// only.
func (h *apiHandlers) grantRemovalFailed(w http.ResponseWriter, r *http.Request, machine, capName string, ae *auditEntry, err error) {
	switch {
	case errors.Is(err, remote.ErrAgentNotFound):
		h.hdlAuditResult(r, ae, false, "machine not found")
		writeJSONError(w, http.StatusNotFound, "machine not found")
	case errors.Is(err, remote.ErrCapNotGranted):
		h.hdlAuditResult(r, ae, false, "grant not held")
		writeJSONError(w, http.StatusNotFound, "the machine does not hold this grant")
	default:
		h.log.Printf("grant removal: machine=%q cap=%s error: %v", machine, capName, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
	}
}
