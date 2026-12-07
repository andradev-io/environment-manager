package web

import (
	"errors"
	"net/http"
	"sort"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Fan-out (phase C5): one change relayed to every machine carrying one of
// the given tags. Tags resolve to machines at request time; each machine is
// relayed sequentially through the same core the single-machine writes use
// (relayOnce in api_writes.go), and one machine's failure never stops the
// others. Offline machines are listed as skipped (owner decision: skip
// first, queue later). Values travel to the children only; they are never
// logged, never audited, never echoed back.

// fanoutRequest is the shared shape of the fan-out endpoints. Variable and
// Value are set per op (use: variable+value; unset: variable; delete: none;
// push-template: template).
type fanoutRequest struct {
	Tags     []string `json:"tags"`
	Profile  string   `json:"profile"`
	Variable string   `json:"variable,omitempty"`
	Value    string   `json:"value,omitempty"`
	Template string   `json:"template,omitempty"`
}

type fanoutResult struct {
	Machine string `json:"machine"`
	OK      bool   `json:"ok"`
	// Skipped/Reason are set for an offline machine; Error/Code for a
	// relay or child refusal.
	Skipped bool   `json:"skipped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`
}

type fanoutResponse struct {
	Results []fanoutResult `json:"results"`
}

// machinesForTags resolves tags to machine names (sorted, deduplicated).
func (h *apiHandlers) machinesForTags(tags []string) ([]string, error) {
	all, err := h.hub.State().Tags()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, tag := range tags {
		for machine, machineTags := range all {
			has := false
			for _, t := range machineTags {
				if t == tag {
					has = true
					break
				}
			}
			if has && !seen[machine] {
				seen[machine] = true
				out = append(out, machine)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// runFanout relays the job built by jobFor to every machine matching
// req.Tags, auditing one line per machine, and answers with the per-machine
// results. variable is the audit NAME only; the value never reaches this
// code path's output.
func (h *apiHandlers) runFanout(w http.ResponseWriter, req fanoutRequest, op string, variable string, jobFor func(machine string) remote.Job) {
	if req.Profile == "" || !profile.ValidName(req.Profile) {
		writeJSONError(w, http.StatusBadRequest, "invalid profile name")
		return
	}
	if len(req.Tags) == 0 {
		writeJSONError(w, http.StatusBadRequest, "at least one tag is required")
		return
	}
	machines, err := h.machinesForTags(req.Tags)
	if err != nil {
		h.log.Printf("fanout: tags read failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	results := make([]fanoutResult, 0, len(machines))
	for _, machine := range machines {
		// Per-machine secret-reference check from cached inventory BEFORE its
		// relay (mirror the single-machine write handlers; the child refuses
		// independently — defense in depth).
		refs, rerr := h.profileHasReferences(machine, req.Profile)
		if rerr != nil {
			h.log.Printf("fanout: machine=%s inventory error: %v", machine, rerr)
			results = append(results, fanoutResult{Machine: machine, Code: "relay_error", Error: "internal error"})
			h.record(auditEntry{Machine: machine, Op: op, Profile: req.Profile, Variable: variable, Tags: req.Tags, Result: "error", Error: "internal error"})
			continue
		}
		if refs {
			msg := "profile has secret references; the panel cannot change it (manage it on the machine)"
			results = append(results, fanoutResult{Machine: machine, Code: remote.CodeSecretProfile, Error: msg})
			h.record(auditEntry{Machine: machine, Op: op, Profile: req.Profile, Variable: variable, Tags: req.Tags, Result: "error", Error: "profile has secret references"})
			continue
		}
		out := h.relayOnce(machine, jobFor(machine))
		entry := auditEntry{Machine: machine, Op: op, Profile: req.Profile, Variable: variable, Tags: req.Tags}
		switch {
		case out.OK:
			entry.Result = "ok"
			results = append(results, fanoutResult{Machine: machine, OK: true})
		case out.Offline:
			entry.Result = "error"
			entry.Error = out.Audit
			results = append(results, fanoutResult{Machine: machine, Skipped: true, Reason: "offline"})
		default:
			entry.Result = "error"
			entry.Error = out.Audit
			results = append(results, fanoutResult{Machine: machine, Error: out.Message, Code: out.Code})
		}
		h.record(entry)
	}
	writeJSON(w, http.StatusOK, fanoutResponse{Results: results})
}

// fanoutUse handles POST /api/v1/fanout/use {tags, profile, variable,
// value}: the same set job the single-machine write builds, per machine.
func (h *apiHandlers) fanoutUse(w http.ResponseWriter, r *http.Request) {
	var req fanoutRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Variable == "" || !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing variable name")
		return
	}
	value := req.Value
	h.runFanout(w, req, "fanout.set", req.Variable, func(string) remote.Job {
		return remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: req.Profile, Var: req.Variable, Value: &value}}
	})
}

// fanoutUnset handles POST /api/v1/fanout/unset {tags, profile, variable}.
func (h *apiHandlers) fanoutUnset(w http.ResponseWriter, r *http.Request) {
	var req fanoutRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Variable == "" || !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing variable name")
		return
	}
	h.runFanout(w, req, "fanout.unset", req.Variable, func(string) remote.Job {
		return remote.Job{Op: remote.OpUnset, Args: remote.JobArgs{Profile: req.Profile, Var: req.Variable}}
	})
}

// fanoutDelete handles POST /api/v1/fanout/delete {tags, profile}.
func (h *apiHandlers) fanoutDelete(w http.ResponseWriter, r *http.Request) {
	var req fanoutRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	h.runFanout(w, req, "fanout.delete", "", func(string) remote.Job {
		return remote.Job{Op: remote.OpDelete, Args: remote.JobArgs{Profile: req.Profile}}
	})
}

// Machine tags (phase C5): panel-side metadata on the hub; the child never
// sees them. Stored by HubState.SetTags in <parent>/tags.json.

// setMachineTags handles POST /api/v1/tags {machine, tags}: replaces the
// machine's tag set.
type setTagsRequest struct {
	Machine string   `json:"machine"`
	Tags    []string `json:"tags"`
}

func (h *apiHandlers) setMachineTags(w http.ResponseWriter, r *http.Request) {
	var req setTagsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Machine == "" {
		writeJSONError(w, http.StatusBadRequest, "machine is required")
		return
	}
	if err := h.hub.State().SetTags(req.Machine, req.Tags); err != nil {
		if errors.Is(err, remote.ErrAgentNotFound) {
			writeJSONError(w, http.StatusNotFound, "machine not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

// listTags handles GET /api/v1/tags -> {"tags": {machine: [...]}}.
type tagsResponse struct {
	Tags map[string][]string `json:"tags"`
}

func (h *apiHandlers) listTags(w http.ResponseWriter, r *http.Request) {
	tags, err := h.hub.State().Tags()
	if err != nil {
		h.log.Printf("tags read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if tags == nil {
		tags = map[string][]string{}
	}
	writeJSON(w, http.StatusOK, tagsResponse{Tags: tags})
}
