package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Profile write endpoints (phase C2). Every handler builds the same
// allow-listed Job the `envmgr parent` CLI builds and relays it through
// Hub.Relay; the child re-checks role, grants and secret references.

// relayWrite relays job to machine and maps relay/child failures onto HTTP
// responses. It logs machine/op/profile/variable names only — never values.
func (h *apiHandlers) relayWrite(w http.ResponseWriter, r *http.Request, machine string, job remote.Job) {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		switch {
		case errors.Is(err, remote.ErrAgentNotFound):
			writeJSONError(w, http.StatusNotFound, "machine not found")
		case errors.Is(err, remote.ErrAgentOffline):
			writeJSONError(w, http.StatusConflict, "agent is offline")
		case errors.Is(err, remote.ErrAgentReadOnly):
			writeJSONError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, remote.ErrAgentNoHosts):
			writeJSONError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, remote.ErrRelayTimeout):
			writeJSONError(w, http.StatusGatewayTimeout, "agent did not answer in time")
		default:
			h.log.Printf("write relay: machine=%s op=%s profile=%q error: %v", machine, job.Op, job.Args.Profile, err)
			writeJSONError(w, http.StatusInternalServerError, "internal error")
		}
		return
	}
	if !res.OK {
		if res.Code == remote.CodeSecretProfile {
			writeJSONError(w, http.StatusBadRequest, "profile has secret references; the panel cannot change it (manage it on the machine)")
			return
		}
		if res.NotFound {
			writeJSONError(w, http.StatusNotFound, res.Error)
			return
		}
		writeJSONError(w, http.StatusBadRequest, res.Error)
		return
	}
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

type writeResponse struct {
	OK bool `json:"ok"`
}

// profileHasReferences reports whether the machine's cached inventory marks
// the profile as holding secret references. A profile absent from inventory
// is allowed (a put may create it); the child still guards.
func (h *apiHandlers) profileHasReferences(machine, profileName string) (bool, error) {
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		return false, err
	}
	inv, ok := invMap[machine]
	if !ok {
		return false, nil
	}
	for _, p := range inv.Profiles {
		if p.Name == profileName {
			return p.HasReferences, nil
		}
	}
	return false, nil
}

// writeRefused is the hub-side fast rejection for writes to a reference
// profile (the child refuses independently — defense in depth).
func (h *apiHandlers) writeRefused(w http.ResponseWriter, machine, profileName string) bool {
	refs, err := h.profileHasReferences(machine, profileName)
	if err != nil {
		h.log.Printf("write: machine=%s profile=%q inventory error: %v", machine, profileName, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	if refs {
		writeJSONError(w, http.StatusBadRequest, "profile has secret references; the panel cannot change it (manage it on the machine)")
		return true
	}
	return false
}

// putProfile handles PUT /api/v1/machines/{machine}/profiles/{profile}.
// Body: {"vars": {"K": "V", ...}}. Hosts entries cannot come from the
// panel: an existing profile keeps its own, a new one has none.
type putProfileRequest struct {
	Vars map[string]string `json:"vars"`
}

func (h *apiHandlers) putProfile(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	name := r.PathValue("profile")
	if machine == "" || name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid machine or profile name")
		return
	}
	var req putProfileRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	for k := range req.Vars {
		if !profile.ValidVar(k) {
			writeJSONError(w, http.StatusBadRequest, "invalid variable name")
			return
		}
	}
	if req.Vars == nil {
		req.Vars = map[string]string{}
	}
	if h.writeRefused(w, machine, name) {
		return
	}
	job := remote.Job{Op: remote.OpPut, Args: remote.JobArgs{Profile: name, Vars: req.Vars}}
	h.log.Printf("write: machine=%s op=put profile=%q vars=%d", machine, name, len(req.Vars))
	h.relayWrite(w, r, machine, job)
}

// setProfileVariable handles POST .../profiles/{profile}/set.
// Body: {"variable": "K", "value": "V"}. The value goes to the child only;
// it is never logged or stored on the hub.
type setVarRequest struct {
	Variable string `json:"variable"`
	Value    string `json:"value"`
}

func (h *apiHandlers) setProfileVariable(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	name := r.PathValue("profile")
	if machine == "" || name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid machine or profile name")
		return
	}
	var req setVarRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid variable name")
		return
	}
	if h.writeRefused(w, machine, name) {
		return
	}
	value := req.Value
	job := remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: name, Var: req.Variable, Value: &value}}
	h.log.Printf("write: machine=%s op=set profile=%q variable=%q", machine, name, req.Variable)
	h.relayWrite(w, r, machine, job)
}

// unsetProfileVariable handles POST .../profiles/{profile}/unset.
type unsetVarRequest struct {
	Variable string `json:"variable"`
}

func (h *apiHandlers) unsetProfileVariable(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	name := r.PathValue("profile")
	if machine == "" || name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid machine or profile name")
		return
	}
	var req unsetVarRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid variable name")
		return
	}
	if h.writeRefused(w, machine, name) {
		return
	}
	job := remote.Job{Op: remote.OpUnset, Args: remote.JobArgs{Profile: name, Var: req.Variable}}
	h.log.Printf("write: machine=%s op=unset profile=%q variable=%q", machine, name, req.Variable)
	h.relayWrite(w, r, machine, job)
}

// deleteProfile handles DELETE /api/v1/machines/{machine}/profiles/{profile}.
// Deletion needs no reference check: the child's secret guard refuses a
// reference profile regardless (underSecretGuard runs before Delete).
func (h *apiHandlers) deleteProfile(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	name := r.PathValue("profile")
	if machine == "" || name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid machine or profile name")
		return
	}
	job := remote.Job{Op: remote.OpDelete, Args: remote.JobArgs{Profile: name}}
	h.log.Printf("write: machine=%s op=delete profile=%q", machine, name)
	h.relayWrite(w, r, machine, job)
}
