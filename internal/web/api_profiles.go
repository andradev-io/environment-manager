package web

import (
	"context"
	"net/http"
	"slices"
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
	// Config is the profile's config-server source as the hub accepted it
	// (phase G, 4.8), omitted without a source or when the hub dropped the
	// block; a locked profile's remote names are emptied (count kept).
	Config *remote.InventoryConfig `json:"config,omitempty"`
	// ConfigInvalid: the hub dropped the machine's block (4.8).
	ConfigInvalid bool `json:"configInvalid,omitempty"`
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
				Config:          lockedConfig(p.Config, p.HasReferences),
				ConfigInvalid:   p.ConfigInvalid,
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
	// Config and ConfigInvalid as in profileSummary.
	Config        *remote.InventoryConfig `json:"config,omitempty"`
	ConfigInvalid bool                    `json:"configInvalid,omitempty"`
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
				Config:          lockedConfig(p.Config, p.HasReferences),
				ConfigInvalid:   p.ConfigInvalid,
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

// remoteVariableText refuses a reveal of a name that only the config server
// gives the profile (phase G, 4.10): its value never leaves the machine.
const remoteVariableText = "this variable comes from the config server; its value stays on the machine"

// revealProfile handles POST /api/v1/profiles/{name}/reveal {machine,
// variable, totpCode}. Session-only. Invalid input answers 400 before the
// TOTP re-check (so a typo never burns the admin's TOTP step); an unknown
// or revoked machine answers 404; no internal error text ever reaches the
// caller, and the revealed value is never logged or audited.
//
// Order (phase G, 4.10): (1) session, body, required fields and names (400,
// not audited); (2) one inventory read (a failure: 500, audited, no code
// spent); (3) a name the stored inventory lists in config.remoteNames and
// not in varNames, of a profile without secret references: 400
// remote_variable, audited, no code spent; (4) the TOTP re-check; (5)
// machine not found, references and profile not found on the inventory read
// in (2), audited; (6) the relay. The child is the real guard: it reveals
// local values only. A locked profile (secret references) skips (3): every
// panel route hides its names (G3-14), and a 400 before the TOTP step would
// tell its remote names from unknown ones at no cost; it gets the references
// refusal after the step, as before phase G.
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
	// The one inventory read, before the code is spent: a failure is
	// audited and costs no TOTP step.
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		h.log.Printf("reveal: inventory read: %v", err)
		revealAudit(h, r, req, profileName, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	machInv, ok := invMap[req.Machine]
	if ok && remoteOnlyVariable(machInv, profileName, req.Variable) {
		revealAudit(h, r, req, profileName, false, remoteVariableText)
		writeJSONErrorCode(w, http.StatusBadRequest, remoteVariableText, "remote_variable")
		return
	}
	// Rate-limited per session id and client IP, verified and claimed
	// (replay prevention) before the relay.
	if !h.hdlTOTPGate(w, r, req.TOTPCode, "totpCode") {
		return
	}
	// Every refusal from here on comes after a spent TOTP code, so it is
	// audited like a refusal from the child: a reveal attempt that passed the
	// re-check always leaves a line.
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
		// The child's own words, a reference refusal included (it also
		// refuses a profile that exists but cannot be read).
		out := hdlProfileRefusal(res)
		revealAudit(h, r, req, profileName, false, out.Audit)
		writeJSONError(w, out.Status, out.Message)
		return
	}
	w.Header().Set("Cache-Control", "no-store, no-cache")
	w.Header().Set("Pragma", "no-cache")
	revealAudit(h, r, req, profileName, true, "")
	writeJSON(w, http.StatusOK, revealResponse{Value: res.Value})
}

// remoteOnlyVariable reports whether inv lists variable for profileName in
// its config block's remote names and not among its local variable names
// (a name in both is a local override, revealed as today). Always false for
// a profile with secret references, whose names stay hidden (G3-14).
func remoteOnlyVariable(inv remote.InventoryResult, profileName, variable string) bool {
	for _, p := range inv.Profiles {
		if p.Name != profileName || p.Config == nil {
			continue
		}
		if p.HasReferences {
			return false
		}
		return slices.Contains(p.Config.RemoteNames, variable) && !slices.Contains(p.VarNames, variable)
	}
	return false
}

// revealAudit records one profiles.reveal audit line as the request's
// caller (names and result only — the revealed value itself is never
// audited).
func revealAudit(h *apiHandlers, r *http.Request, req revealRequest, profileName string, ok bool, errText string) {
	h.hdlAuditResult(r, &auditEntry{Op: "profiles.reveal", Machine: req.Machine, Profile: profileName, Variable: req.Variable}, ok, errText)
}
