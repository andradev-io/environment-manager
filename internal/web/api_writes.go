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

// relayOutcome is one relay attempt's classified result, shared by the
// single-machine write handlers (relayWrite) and the fan-out runner. Its
// strings carry names only, never a value.
type relayOutcome struct {
	OK      bool
	Offline bool   // machine not connected (or unknown): fan-out skips it
	Code    string // machine-readable failure code
	Status  int    // HTTP status for the single-machine response
	Message string // response body message (names only)
	Audit   string // audit error text (names only)
}

// relayOnce relays job to machine and classifies the outcome without writing
// HTTP, so the fan-out runner can continue past one machine's failure.
func (h *apiHandlers) relayOnce(machine string, job remote.Job) relayOutcome {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		switch {
		case errors.Is(err, remote.ErrAgentNotFound):
			return relayOutcome{Offline: true, Code: "not_found", Status: http.StatusNotFound, Message: "machine not found", Audit: "machine not found"}
		case errors.Is(err, remote.ErrAgentOffline):
			return relayOutcome{Offline: true, Code: "offline", Status: http.StatusConflict, Message: "agent is offline", Audit: "offline"}
		case errors.Is(err, remote.ErrAgentReadOnly):
			return relayOutcome{Code: "read_only", Status: http.StatusForbidden, Message: err.Error(), Audit: "agent is read-only"}
		case errors.Is(err, remote.ErrAgentNoHosts):
			return relayOutcome{Code: remote.CodeNotGranted, Status: http.StatusForbidden, Message: err.Error(), Audit: "hosts editing was not granted"}
		case errors.Is(err, remote.ErrRelayTimeout):
			return relayOutcome{Code: "timeout", Status: http.StatusGatewayTimeout, Message: "agent did not answer in time", Audit: "agent did not answer in time"}
		default:
			h.log.Printf("write relay: machine=%s op=%s profile=%q error: %v", machine, job.Op, job.Args.Profile, err)
			return relayOutcome{Code: "relay_error", Status: http.StatusInternalServerError, Message: "internal error", Audit: "relay failed"}
		}
	}
	if !res.OK {
		if res.Code == remote.CodeSecretProfile {
			return relayOutcome{Code: remote.CodeSecretProfile, Status: http.StatusBadRequest, Message: "profile has secret references; the panel cannot change it (manage it on the machine)", Audit: "profile has secret references"}
		}
		o := relayOutcome{Code: "request_error", Status: http.StatusBadRequest, Message: res.Error, Audit: res.Error}
		if res.NotFound {
			o.Code = "not_found"
			o.Status = http.StatusNotFound
		}
		return o
	}
	return relayOutcome{OK: true}
}

// relayWrite relays job to machine, answers HTTP exactly like the C2
// handlers always have, and records the audit entry when the handler built
// one. It logs names only — never values.
func (h *apiHandlers) relayWrite(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, audit ...auditEntry) {
	var ae *auditEntry
	if len(audit) > 0 {
		ae = &audit[0]
		if ae.Machine == "" {
			ae.Machine = machine
		}
	}
	out := h.relayOnce(machine, job)
	h.auditRelay(ae, out.OK, out.Audit)
	if !out.OK {
		writeJSONError(w, out.Status, out.Message)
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
	h.relayWrite(w, r, machine, job, auditEntry{Op: "profiles.put", Profile: name})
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
	h.relayWrite(w, r, machine, job, auditEntry{Op: "profiles.set", Profile: name, Variable: req.Variable})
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
	h.relayWrite(w, r, machine, job, auditEntry{Op: "profiles.unset", Profile: name, Variable: req.Variable})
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
	h.relayWrite(w, r, machine, job, auditEntry{Op: "profiles.delete", Profile: name})
}
