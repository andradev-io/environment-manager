package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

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

// hdlMaxFanoutTags bounds the tags of one fan-out request. A machine holds
// at most 8 tags, but a fleet may use more, so a request may name a few
// more than one machine can hold; every tag is a validated name, so an
// audit line stays small.
const hdlMaxFanoutTags = 16

// hdlMaxMachineTags is the hub's limit on the distinct tags of one machine
// (remote.HubState.SetTags refuses more); the tags endpoint checks it first
// so the answer is a safe 400, never the store's error text.
const hdlMaxMachineTags = 8

// Each fan-out route decodes its own body (push-template's is
// fanoutPushRequest in api_templates.go), so the strict decoder refuses a
// field of another fan-out op with 400 "invalid request body": a body meant
// for unset sent to delete must not delete the whole profile on every
// tagged machine.

// fanoutUseRequest is the body of POST /api/v1/fanout/use. Value is a
// pointer so that a missing or null value is refused, instead of writing an
// empty value on every tagged machine.
type fanoutUseRequest struct {
	Tags     []string `json:"tags"`
	Profile  string   `json:"profile"`
	Variable string   `json:"variable"`
	Value    *string  `json:"value"`
}

// fanoutUnsetRequest is the body of POST /api/v1/fanout/unset.
type fanoutUnsetRequest struct {
	Tags     []string `json:"tags"`
	Profile  string   `json:"profile"`
	Variable string   `json:"variable"`
}

// fanoutDeleteRequest is the body of POST /api/v1/fanout/delete.
type fanoutDeleteRequest struct {
	Tags    []string `json:"tags"`
	Profile string   `json:"profile"`
}

type fanoutResult struct {
	Machine string `json:"machine"`
	OK      bool   `json:"ok"`
	// Skipped/Reason are set for a machine nothing was relayed to: offline,
	// not_found (revoked since the tags were read) or re-enrolled (its name
	// now belongs to a machine enrolled since). Error/Code for a relay or
	// child refusal, or a hub-side failure (internal_error).
	Skipped bool   `json:"skipped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`
}

type fanoutResponse struct {
	Results []fanoutResult `json:"results"`
}

// hdlCheckTags validates a tag list against the tag-name rule (the profile
// name rule SetTags applies) and a count limit; the error text is safe to
// answer with (it never echoes the input).
func hdlCheckTags(tags []string, maxTags int) error {
	if len(tags) > maxTags {
		return fmt.Errorf("at most %d tags", maxTags)
	}
	for _, tag := range tags {
		if !profile.ValidName(tag) {
			return errors.New("invalid tag name (use letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters)")
		}
	}
	return nil
}

// hdlFanoutTagsValid answers 400 and reports false unless tags pass the tag
// checks of every fan-out (runFanout, and a template push before its
// template is looked up): at least one, at most hdlMaxFanoutTags, each a
// valid tag name.
func hdlFanoutTagsValid(w http.ResponseWriter, tags []string) bool {
	if len(tags) == 0 {
		writeJSONError(w, http.StatusBadRequest, "at least one tag is required")
		return false
	}
	if err := hdlCheckTags(tags, hdlMaxFanoutTags); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// runFanout relays the job built by jobFor to every machine matching tags,
// auditing one line per machine as the request's caller (one line with no
// machine when no machine matched, or when the tags could not be read), and
// answers with the per-machine results. profileName is the profile the job
// changes; variable is the audit NAME only; the value never reaches this
// code path's output. The tags resolve to enrolled machines once, at the
// start; each machine is checked again just before its own relay
// (fanoutOne). An answer in which no machine took the change is not kept
// by the idempotency layer (idemDoNotKeep).
func (h *apiHandlers) runFanout(w http.ResponseWriter, r *http.Request, tags []string, profileName, op, variable string, jobFor func(machine string) remote.Job) {
	if !profile.ValidName(profileName) {
		writeJSONError(w, http.StatusBadRequest, "invalid profile name")
		return
	}
	if !hdlFanoutTagsValid(w, tags) {
		return
	}
	base := auditEntry{Op: op, Profile: profileName, Variable: variable, Tags: tags}
	machines, err := h.hub.State().TaggedAgents(tags)
	if err != nil {
		// The machine tags cannot be read (tags.json, or agents.json, read
		// to keep only enrolled machines): an attempt that failed, one line
		// without a machine. (A template push whose templates cannot be
		// read is answered and audited before it gets here.)
		h.log.Printf("fanout: tags read failed: %v", err)
		h.hdlAuditResult(r, &base, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(machines) == 0 {
		h.hdlAuditResult(r, &base, true, "")
	}
	// The stored inventory is read once, for the secret-reference check of
	// every machine. When it cannot be read nothing is relayed, and each
	// machine reports the hub-side failure as internal_error (relay_error
	// would send the operator after the children).
	var inventory map[string]remote.InventoryResult
	var invErr error
	if len(machines) > 0 {
		if inventory, invErr = h.hub.State().LoadInventory(); invErr != nil {
			h.log.Printf("fanout: inventory read failed: %v", invErr)
		}
	}
	results := make([]fanoutResult, 0, len(machines))
	changed := false
	for _, agent := range machines {
		res, auditText := h.fanoutOne(agent, profileName, inventory, invErr, jobFor)
		entry := base
		entry.Machine = agent.Name
		h.hdlAuditResult(r, &entry, res.OK, auditText)
		results = append(results, res)
		changed = changed || res.OK
	}
	if !changed {
		// The answer is 200 whatever happened on the machines. When none
		// took the change (none matched, or every one was skipped or
		// failed), it is not kept for an Idempotency-Key, so a retry with
		// the same key runs the fan-out again. With one change or more it
		// is kept like any other 2xx answer.
		idemDoNotKeep(r)
	}
	writeJSON(w, http.StatusOK, fanoutResponse{Results: results})
}

// fanoutOne runs one machine's turn of a fan-out: it returns the machine's
// result and, for a failure, the text of its audit line. agent is the
// machine's record as read when the tags were resolved, possibly minutes
// before. Just before the relay the machine must still be that enrollment:
// one revoked since is skipped with reason not_found, and a name enrolled
// again since by another machine, which carries none of the tags
// (enrolling drops them, D18), is skipped with reason re-enrolled. An
// offline machine is skipped with reason offline. inventory is the stored
// inventory, read once for the whole fan-out (invErr when it could not be).
func (h *apiHandlers) fanoutOne(agent remote.AgentRecord, profileName string, inventory map[string]remote.InventoryResult, invErr error, jobFor func(machine string) remote.Job) (fanoutResult, string) {
	machine := agent.Name
	cur, err := h.hub.State().Agent(machine)
	switch {
	case errors.Is(err, remote.ErrAgentNotFound):
		return fanoutResult{Machine: machine, Skipped: true, Reason: "not_found"}, "machine not found"
	case err != nil:
		h.log.Printf("fanout: machine=%q agents read failed: %v", machine, err)
		return fanoutResult{Machine: machine, Code: "internal_error", Error: "internal error"}, "internal error"
	case cur.CredentialHash != agent.CredentialHash:
		return fanoutResult{Machine: machine, Skipped: true, Reason: "re-enrolled"}, "machine enrolled again since its tags were read"
	}
	if invErr != nil {
		return fanoutResult{Machine: machine, Code: "internal_error", Error: "internal error"}, "internal error"
	}
	// Per-machine secret-reference check from the stored inventory BEFORE
	// its relay (mirror the single-machine write handlers; the child refuses
	// independently — defense in depth).
	if hdlHasReferences(inventory, machine, profileName) {
		msg := "profile has secret references; the panel cannot change it (manage it on the machine)"
		return fanoutResult{Machine: machine, Code: remote.CodeSecretProfile, Error: msg}, "profile has secret references"
	}
	out := h.relayOnce(machine, jobFor(machine))
	switch {
	case out.OK:
		return fanoutResult{Machine: machine, OK: true}, ""
	case out.Offline:
		// Offline, or not_found for a machine revoked in the instant since
		// the check above.
		return fanoutResult{Machine: machine, Skipped: true, Reason: out.Code}, out.Audit
	}
	return fanoutResult{Machine: machine, Error: out.Message, Code: out.Code}, out.Audit
}

// hdlHasReferences reports whether the stored inventory inv marks the
// profile of machine as holding secret references (profileHasReferences
// over an inventory read once). A profile absent from the inventory is
// allowed: a put may create it, and the child still guards.
func hdlHasReferences(inv map[string]remote.InventoryResult, machine, profileName string) bool {
	for _, p := range inv[machine].Profiles {
		if p.Name == profileName {
			return p.HasReferences
		}
	}
	return false
}

// fanoutUse handles POST /api/v1/fanout/use {tags, profile, variable,
// value}: the same set job the single-machine write builds, per machine.
// A missing or null value is refused (400 "value is required"); an empty
// string is a value. A variable no parent may write (remote.CheckVarWrite:
// the ENVMGR_ namespace, a NUL byte in the value) is refused with its text,
// which names the variable, never the value, before any relay: every child
// would refuse it.
func (h *apiHandlers) fanoutUse(w http.ResponseWriter, r *http.Request) {
	var req fanoutUseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing variable name")
		return
	}
	if req.Value == nil {
		writeJSONError(w, http.StatusBadRequest, "value is required")
		return
	}
	value := *req.Value
	if err := remote.CheckVarWrite(req.Variable, value); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	h.runFanout(w, r, req.Tags, req.Profile, "fanout.set", req.Variable, func(string) remote.Job {
		return remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: req.Profile, Var: req.Variable, Value: &value}}
	})
}

// fanoutUnset handles POST /api/v1/fanout/unset {tags, profile, variable}.
func (h *apiHandlers) fanoutUnset(w http.ResponseWriter, r *http.Request) {
	var req fanoutUnsetRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing variable name")
		return
	}
	h.runFanout(w, r, req.Tags, req.Profile, "fanout.unset", req.Variable, func(string) remote.Job {
		return remote.Job{Op: remote.OpUnset, Args: remote.JobArgs{Profile: req.Profile, Var: req.Variable}}
	})
}

// fanoutDelete handles POST /api/v1/fanout/delete {tags, profile}.
func (h *apiHandlers) fanoutDelete(w http.ResponseWriter, r *http.Request) {
	var req fanoutDeleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	h.runFanout(w, r, req.Tags, req.Profile, "fanout.delete", "", func(string) remote.Job {
		return remote.Job{Op: remote.OpDelete, Args: remote.JobArgs{Profile: req.Profile}}
	})
}

// Machine tags (phase C5): panel-side metadata on the hub; the child never
// sees them. Stored by HubState.SetTags in <parent>/tags.json.

// setMachineTags handles POST /api/v1/tags {machine, tags}: replaces the
// machine's tag set, stored sorted and without repeats (only the distinct
// tags count toward the limit). Session-only (D11): tags decide where a
// fan-out lands, so a token cannot redirect one by retagging machines.
// Validation errors answer 400 with a fixed text; any other store error is
// logged and answered 500 without its text (it may hold the hub's paths).
type setTagsRequest struct {
	Machine string   `json:"machine"`
	Tags    []string `json:"tags"`
}

func (h *apiHandlers) setMachineTags(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	var req setTagsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Machine == "" {
		writeJSONError(w, http.StatusBadRequest, "machine is required")
		return
	}
	if !hdlValidMachine(w, req.Machine) {
		return
	}
	tags := slices.Compact(slices.Sorted(slices.Values(req.Tags)))
	if err := hdlCheckTags(tags, hdlMaxMachineTags); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ae := &auditEntry{Machine: req.Machine, Op: "tags.set", Tags: tags}
	if err := h.hub.State().SetTags(req.Machine, tags); err != nil {
		if errors.Is(err, remote.ErrAgentNotFound) {
			h.hdlAuditResult(r, ae, false, "machine not found")
			writeJSONError(w, http.StatusNotFound, "machine not found")
			return
		}
		h.log.Printf("tags: machine=%q set failed: %v", req.Machine, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.hdlAuditResult(r, ae, true, "")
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
