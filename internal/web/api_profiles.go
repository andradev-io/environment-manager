package web

import (
	"context"
	"net/http"
	"sort"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

type profileSummary struct {
	Machine         string   `json:"machine"`
	Name            string   `json:"name"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
	Locked          bool     `json:"locked"`
}

type profilesResponse struct {
	Profiles []profileSummary `json:"profiles"`
}

// listProfiles handles GET /api/v1/profiles. A hub with no inventory yet
// lists nothing (LoadInventory returns an empty map for a missing file); an
// inventory that cannot be read is a 500, like a machine's inventory page,
// never an empty list.
func (h *apiHandlers) listProfiles(w http.ResponseWriter, r *http.Request) {
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		h.log.Printf("profiles: inventory read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	var out []profileSummary
	for machine, inv := range invMap {
		for _, p := range inv.Profiles {
			ps := profileSummary{
				Machine:         machine,
				Name:            p.Name,
				HostsEntryCount: p.HostsEntryCount,
				RemoteWritten:   p.RemoteWritten,
				HasReferences:   p.HasReferences,
				Locked:          p.HasReferences,
			}
			if !p.HasReferences {
				ps.VarNames = p.VarNames
			} else {
				ps.VarNames = []string{}
			}
			out = append(out, ps)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Machine != out[j].Machine {
			return out[i].Machine < out[j].Machine
		}
		return out[i].Name < out[j].Name
	})
	if out == nil {
		out = []profileSummary{}
	}
	writeJSON(w, http.StatusOK, profilesResponse{Profiles: out})
}

type profileInstance struct {
	Machine         string   `json:"machine"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
	Locked          bool     `json:"locked"`
}

type profileDetailResponse struct {
	Name      string            `json:"name"`
	Instances []profileInstance `json:"instances"`
}

// getProfile handles GET /api/v1/profiles/{name}: 404 when no machine's
// inventory lists the profile, 500 (never 404) when the inventory cannot
// be read.
func (h *apiHandlers) getProfile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing profile name")
		return
	}
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		h.log.Printf("profile: inventory read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	var instances []profileInstance
	for machine, inv := range invMap {
		for _, p := range inv.Profiles {
			if p.Name != name {
				continue
			}
			pi := profileInstance{
				Machine:         machine,
				HostsEntryCount: p.HostsEntryCount,
				RemoteWritten:   p.RemoteWritten,
				HasReferences:   p.HasReferences,
				Locked:          p.HasReferences,
			}
			if !p.HasReferences {
				pi.VarNames = p.VarNames
			} else {
				pi.VarNames = []string{}
			}
			instances = append(instances, pi)
		}
	}
	if len(instances) == 0 {
		writeJSONError(w, http.StatusNotFound, "profile not found")
		return
	}
	sort.Slice(instances, func(i, j int) bool {
		return instances[i].Machine < instances[j].Machine
	})
	writeJSON(w, http.StatusOK, profileDetailResponse{Name: name, Instances: instances})
}

type revealRequest struct {
	Machine  string `json:"machine"`
	Variable string `json:"variable"`
	TOTPCode string `json:"totpCode"`
}

type revealResponse struct {
	Value string `json:"value"`
}

// revealProfile handles POST /api/v1/profiles/{name}/reveal {machine,
// variable, totpCode}. Session-only. Invalid input answers 400 before the
// TOTP re-check (so a typo never burns the admin's TOTP step); an unknown
// or revoked machine answers 404; no internal error text ever reaches the
// caller, and the revealed value is never logged or audited.
func (h *apiHandlers) revealProfile(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	profileName := r.PathValue("name")
	var req revealRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Machine == "" || req.Variable == "" || req.TOTPCode == "" {
		writeJSONError(w, http.StatusBadRequest, "machine, variable and totpCode are required")
		return
	}
	if !hdlValidMachine(w, req.Machine) {
		return
	}
	if !profile.ValidName(profileName) || !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid profile or variable name")
		return
	}
	// Rate-limited per session id and client IP, verified and claimed
	// (replay prevention) BEFORE any work.
	if !h.hdlTOTPGate(w, r, req.TOTPCode, "totpCode") {
		return
	}
	// Every refusal from here on comes after a spent TOTP code, so it is
	// audited like a refusal from the child: a reveal attempt that passed the
	// re-check always leaves a line, a failed inventory read included.
	// Check profile is not locked (has references) from inventory cache.
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		h.log.Printf("reveal: inventory read: %v", err)
		revealAudit(h, r, req, profileName, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	machInv, ok := invMap[req.Machine]
	if !ok {
		// Unknown, or revoked (revoking deletes the stored inventory).
		revealAudit(h, r, req, profileName, false, "machine not found")
		writeJSONError(w, http.StatusNotFound, "machine not found")
		return
	}
	found := false
	for _, p := range machInv.Profiles {
		if p.Name == profileName {
			found = true
			if p.HasReferences {
				revealAudit(h, r, req, profileName, false, "profile has secret references")
				writeJSONError(w, http.StatusBadRequest, "profile has secret references; values cannot be revealed")
				return
			}
			break
		}
	}
	if !found {
		revealAudit(h, r, req, profileName, false, "profile not found")
		writeJSONError(w, http.StatusNotFound, "profile not found")
		return
	}
	// Relay OpReveal to the child. This fetches the value fresh from the
	// child's store rather than trusting cached inventory.
	job := remote.Job{
		Op: remote.OpReveal,
		Args: remote.JobArgs{
			Profile: profileName,
			Var:     req.Variable,
		},
	}
	res, err := h.hub.Relay(context.Background(), req.Machine, job)
	if err != nil {
		out := h.hdlRelayErr(req.Machine, job, err)
		revealAudit(h, r, req, profileName, false, out.Audit)
		writeJSONError(w, out.Status, out.Message)
		return
	}
	if !res.OK {
		if res.Code == remote.CodeSecretProfile {
			revealAudit(h, r, req, profileName, false, "profile has secret references")
			writeJSONError(w, http.StatusBadRequest, "profile has secret references; values cannot be revealed")
			return
		}
		out := hdlChildRefusal(res)
		revealAudit(h, r, req, profileName, false, out.Audit)
		writeJSONError(w, out.Status, out.Message)
		return
	}
	w.Header().Set("Cache-Control", "no-store, no-cache")
	w.Header().Set("Pragma", "no-cache")
	revealAudit(h, r, req, profileName, true, "")
	writeJSON(w, http.StatusOK, revealResponse{Value: res.Value})
}

// revealAudit records one profiles.reveal audit line as the request's
// caller (names and result only — the revealed value itself is never
// audited).
func revealAudit(h *apiHandlers, r *http.Request, req revealRequest, profileName string, ok bool, errText string) {
	h.hdlAuditResult(r, &auditEntry{Op: "profiles.reveal", Machine: req.Machine, Profile: profileName, Variable: req.Variable}, ok, errText)
}
