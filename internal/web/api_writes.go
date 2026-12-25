package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Profile write endpoints (phase C2). Every handler builds the same
// allow-listed Job the `envmgr parent` CLI builds and relays it through
// Hub.Relay; the child re-checks role, grants and secret references. Every
// write that passes input validation is audited (D12) as its caller, with
// names and the result only.

// hdlValidMachine answers 400 {"error":"invalid machine name"} unless name
// passes the hub's machine-name rule (profile.ValidName: the rule invites
// and enrollment apply, so no enrolled machine can fail it). Handlers check
// it before any other use, so an invalid name never reaches a log line, the
// audit log or the relay.
func hdlValidMachine(w http.ResponseWriter, name string) bool {
	if profile.ValidName(name) {
		return true
	}
	writeJSONError(w, http.StatusBadRequest, "invalid machine name")
	return false
}

// relayOutcome is one relay attempt's classified result, shared by the
// single-machine write handlers (relayWrite), the hosts handlers and the
// fan-out runner. Its strings carry names only, never a value.
type relayOutcome struct {
	OK      bool
	Offline bool   // machine not connected (or unknown): fan-out skips it
	Code    string // machine-readable failure code
	Status  int    // HTTP status for the single-machine response
	Message string // response body message (names only)
	Audit   string // audit error text (names only)
}

// hdlBusyText answers a relay refused because the machine's job queue is
// full (remote.ErrAgentBusy without a dotfiles job in hand).
const hdlBusyText = "the machine is busy; try again"

// hdlRelayErr classifies an error Hub.Relay returned. Hub errors arrive
// wrapped (ErrAgentNotFound carries the name), so they are matched with
// errors.Is; anything else is logged for the hub operator and answered as a
// generic internal error, never with its text.
//
// A machine with a dotfiles job in hand refuses every other relay at once
// (ErrDotfilesBusy, phase E decision 18): 409 "busy" with the dotfiles text
// for every caller (profile and hosts writes, reveal, fan-out, the dotfiles
// routes), never a 500. A machine whose queue is full (ErrAgentBusy alone)
// gets 409 "busy" too, with the neutral hdlBusyText: no dotfiles change may
// be running there. A busy machine is not offline, so a fan-out lists it as
// failed, not skipped.
func (h *apiHandlers) hdlRelayErr(machine string, job remote.Job, err error) relayOutcome {
	audit := relayAuditMessage(err)
	switch {
	case errors.Is(err, remote.ErrAgentNotFound):
		return relayOutcome{Offline: true, Code: "not_found", Status: http.StatusNotFound, Message: "machine not found", Audit: audit}
	case errors.Is(err, remote.ErrAgentOffline):
		return relayOutcome{Offline: true, Code: "offline", Status: http.StatusConflict, Message: "agent is offline", Audit: audit}
	case errors.Is(err, remote.ErrDotfilesBusy):
		return relayOutcome{Code: codeBusy, Status: http.StatusConflict, Message: remote.DotfilesErrorText(codeBusy), Audit: audit}
	case errors.Is(err, remote.ErrAgentBusy):
		return relayOutcome{Code: codeBusy, Status: http.StatusConflict, Message: hdlBusyText, Audit: audit}
	case errors.Is(err, remote.ErrAgentReadOnly):
		return relayOutcome{Code: "read_only", Status: http.StatusForbidden, Message: remote.ErrAgentReadOnly.Error(), Audit: audit}
	case errors.Is(err, remote.ErrAgentNoHosts):
		return relayOutcome{Code: remote.CodeNotGranted, Status: http.StatusForbidden, Message: remote.ErrAgentNoHosts.Error(), Audit: audit}
	case errors.Is(err, remote.ErrAgentNoDotfiles):
		return relayOutcome{Code: remote.CodeNotGranted, Status: http.StatusForbidden, Message: remote.DotfilesErrorText(remote.CodeNotGranted), Audit: audit}
	case errors.Is(err, remote.ErrAgentNoPackages):
		return relayOutcome{Code: remote.CodeNotGranted, Status: http.StatusForbidden, Message: pkgrequest.ErrorText(remote.CodeNotGranted), Audit: audit}
	case errors.Is(err, remote.ErrAgentNoConfig):
		return relayOutcome{Code: remote.CodeNotGranted, Status: http.StatusForbidden, Message: remote.ErrAgentNoConfig.Error(), Audit: audit}
	case errors.Is(err, remote.ErrRelayNoAnswer):
		// The child was handed the change and did not answer in time: it
		// may have been applied (C10 #7).
		return relayOutcome{Code: "timeout", Status: http.StatusGatewayTimeout, Message: "agent did not answer in time; the change may have been applied", Audit: audit}
	case errors.Is(err, remote.ErrRelayTimeout):
		return relayOutcome{Code: "timeout", Status: http.StatusGatewayTimeout, Message: "agent did not answer in time", Audit: audit}
	default:
		h.log.Printf("relay: machine=%q op=%s profile=%q error: %v", machine, job.Op, job.Args.Profile, err)
		return relayOutcome{Code: "relay_error", Status: http.StatusInternalServerError, Message: "internal error", Audit: audit}
	}
}

// hdlProfileRefusal classifies a result the child answered with OK false for
// a profile job (put, set, unset, delete, reveal). The child's text names
// what it refused (profile and variable names); it is bounded like an audit
// field so a misbehaving child cannot flood the response or the audit log,
// and is both answered and audited. A reference refusal keeps the child's
// words too: the child refuses a profile that exists but cannot be read
// with the same code, and the hub's own reference message would send the
// admin looking for references that do not exist. The child's role refusal
// (CodeReadOnly) is answered and audited like the hub's own (403 read_only,
// the hub's text), never with the child's words.
func hdlProfileRefusal(res remote.Result) relayOutcome {
	if res.Code == remote.CodeReadOnly {
		return relayOutcome{Code: remote.CodeReadOnly, Status: http.StatusForbidden, Message: remote.ErrAgentReadOnly.Error(), Audit: relayAuditMessage(remote.ErrAgentReadOnly)}
	}
	text := hdlAuditText(res.Error)
	o := relayOutcome{Code: "request_error", Status: http.StatusBadRequest, Message: text, Audit: text}
	switch {
	case res.Code == remote.CodeSecretProfile:
		o.Code = remote.CodeSecretProfile
	case res.Code == remote.CodeNotGranted:
		o.Code = remote.CodeNotGranted
		o.Status = http.StatusForbidden
	case res.NotFound:
		o.Code = "not_found"
		o.Status = http.StatusNotFound
	}
	return o
}

// hdlChildRefusal classifies a result the child answered with OK false for
// a hosts job (relayWriteHosts). It is answered like a profile job's
// refusal, with the child's bounded text (a role refusal with the hub's, as
// hdlProfileRefusal does), but audited with a fixed reason
// (hdlRefusalReason): the child's text can quote an entry's IP or a whole
// hosts line, and no audit line carries the IP of a hosts entry.
func hdlChildRefusal(res remote.Result) relayOutcome {
	o := hdlProfileRefusal(res)
	o.Audit = hdlRefusalReason(res)
	return o
}

// hdlRefusalReason is the audit text of a hosts job's refusal, chosen by
// its code alone.
func hdlRefusalReason(res remote.Result) string {
	switch {
	case res.Code == remote.CodeReadOnly:
		return relayAuditMessage(remote.ErrAgentReadOnly)
	case res.Code == remote.CodeSecretProfile:
		return "profile has secret references or cannot be read"
	case res.Code == remote.CodeNotGranted:
		return "hosts editing was not granted"
	case res.Code == remote.CodePermissionDenied:
		return "the machine cannot write its hosts file"
	case res.Code == remote.CodeUnknownOperation:
		return "the machine's envmgr does not support this operation"
	case res.NotFound:
		return "not found on the machine"
	}
	return "refused by the machine"
}

// relayOnce relays job to machine and classifies the outcome without writing
// HTTP, so the fan-out runner can continue past one machine's failure.
func (h *apiHandlers) relayOnce(machine string, job remote.Job) relayOutcome {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		return h.hdlRelayErr(machine, job, err)
	}
	if !res.OK {
		if job.IsHosts() {
			return hdlChildRefusal(res)
		}
		return hdlProfileRefusal(res)
	}
	return relayOutcome{OK: true}
}

// relayWrite relays job to machine, answers HTTP exactly like the C2
// handlers always have, and records the audit entry ae (as the request's
// caller) when it is not nil. It logs names only — never values.
func (h *apiHandlers) relayWrite(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) {
	out := h.relayOnce(machine, job)
	h.hdlAuditResult(r, ae, out.OK, out.Audit)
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

// hdlHubRefusal returns the refusal Hub.Relay would answer for job from the
// hub's own record of machine (hdlHubRefusalErr), classified as Relay's own
// error would be (hdlRelayErr). It returns nil when Relay would take the
// job; Relay checks all of these again. err is a failure to read the hub's
// state.
func (h *apiHandlers) hdlHubRefusal(machine string, job remote.Job) (*relayOutcome, error) {
	refused, err := h.hdlHubRefusalErr(machine, job)
	if err != nil || refused == nil {
		return nil, err
	}
	out := h.hdlRelayErr(machine, job, refused)
	return &out, nil
}

// hdlHubRefusalErr returns the error Hub.Relay would refuse job with from the
// hub's own record of machine, checked in Relay's order: unknown
// (ErrAgentNotFound), a hosts job without the hosts grant (ErrAgentNoHosts),
// a dotfiles job without the hub's mirror of the child's dotfiles allowance
// (ErrAgentNoDotfiles), a change to a read-only machine (ErrAgentReadOnly),
// offline (ErrAgentOffline); nil when Relay would take the job. err is a
// failure to read the hub's state.
func (h *apiHandlers) hdlHubRefusalErr(machine string, job remote.Job) (refused, err error) {
	statuses, err := h.hub.Status()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(statuses, func(s remote.AgentStatus) bool { return s.Name == machine })
	switch {
	case i < 0:
		return fmt.Errorf("%w: %q", remote.ErrAgentNotFound, machine), nil
	case job.IsHosts() && !remote.HasCap(statuses[i].Caps, remote.CapHosts):
		return remote.ErrAgentNoHosts, nil
	case job.IsDotfiles() && !remote.HasCap(statuses[i].Caps, remote.CapDotfiles):
		return remote.ErrAgentNoDotfiles, nil
	case job.Mutates() && statuses[i].Role != remote.RoleReadWrite:
		return remote.ErrAgentReadOnly, nil
	case !statuses[i].Online:
		return remote.ErrAgentOffline, nil
	}
	return nil, nil
}

// hdlWriteRefused is the hub-side fast rejection of a write before it is
// relayed: first the refusals of the hub's own record of the machine
// (hdlHubRefusal), then a profile the cached inventory marks as holding
// secret references (the child refuses independently: defense in depth).
// That order keeps the answer for an unknown, ungranted, read-only or
// offline machine independent of what the cache says about the profile. A
// refusal is answered and, when ae is not nil, audited.
func (h *apiHandlers) hdlWriteRefused(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) bool {
	refusal, err := h.hdlHubRefusal(machine, job)
	if err == nil && refusal == nil {
		var refs bool
		refs, err = h.profileHasReferences(machine, job.Args.Profile)
		if refs {
			refusal = &relayOutcome{Code: remote.CodeSecretProfile, Status: http.StatusBadRequest, Message: "profile has secret references; the panel cannot change it (manage it on the machine)", Audit: "profile has secret references"}
		}
	}
	if err != nil {
		h.log.Printf("write: machine=%q op=%s profile=%q state read error: %v", machine, job.Op, job.Args.Profile, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	if refusal == nil {
		return false
	}
	h.hdlAuditResult(r, ae, false, refusal.Audit)
	writeJSONError(w, refusal.Status, refusal.Message)
	return true
}

// writeRefused is hdlWriteRefused for a hosts apply of profileName, the
// job of its one caller (applyProfileHosts); a dry run needs the same
// rights, so it is the same job here.
func (h *apiHandlers) writeRefused(w http.ResponseWriter, r *http.Request, machine, profileName string, ae *auditEntry) bool {
	return h.hdlWriteRefused(w, r, machine, remote.Job{Op: remote.OpHostsApplyProfile, Args: remote.JobArgs{Profile: profileName}}, ae)
}

// hdlWriteTarget reads and validates the {machine} and {profile} path
// segments of a profile write; on failure it has answered 400.
func hdlWriteTarget(w http.ResponseWriter, r *http.Request) (machine, name string, ok bool) {
	machine = r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return "", "", false
	}
	name = r.PathValue("profile")
	if !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid profile name")
		return "", "", false
	}
	return machine, name, true
}

// hdlVarWriteOK answers 400 with remote.CheckVarWrite's text (it names the
// variable, never the value) and reports false when a parent may not write
// value to name on a child: a name in envmgr's own ENVMGR_ namespace, or a
// value with a NUL byte. The child refuses both again in Job.Validate;
// checking here answers 400 before anything is relayed or audited, like the
// handlers' other input checks.
func hdlVarWriteOK(w http.ResponseWriter, name, value string) bool {
	if err := remote.CheckVarWrite(name, value); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return false
	}
	return true
}

// putProfile handles PUT /api/v1/machines/{machine}/profiles/{profile}.
// Body: {"vars": {"K": "V", ...}}. Hosts entries cannot come from the
// panel: an existing profile keeps its own, a new one has none.
//
// putProfileRequest is the body as a client sends it. The handler decodes
// it as putProfileBody, whose pointer values tell a null from "": a null is
// refused (400 "variable \"K\" has no value"), never stored as "".
type putProfileRequest struct {
	Vars map[string]string `json:"vars"`
}

type putProfileBody struct {
	Vars map[string]*string `json:"vars"`
}

func (h *apiHandlers) putProfile(w http.ResponseWriter, r *http.Request) {
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
		return
	}
	var req putProfileBody
	if !decodeJSON(w, r, &req) {
		return
	}
	for k := range req.Vars {
		if !profile.ValidVar(k) {
			writeJSONError(w, http.StatusBadRequest, "invalid variable name")
			return
		}
	}
	names := make([]string, 0, len(req.Vars))
	for k := range req.Vars {
		names = append(names, k)
	}
	sort.Strings(names)
	vars := make(map[string]string, len(names))
	for _, k := range names {
		if req.Vars[k] == nil {
			writeJSONError(w, http.StatusBadRequest, hdlAnswerText(fmt.Sprintf("variable %q has no value", k)))
			return
		}
		vars[k] = *req.Vars[k]
	}
	for _, k := range names {
		if !hdlVarWriteOK(w, k, vars[k]) {
			return
		}
	}
	ae := &auditEntry{Machine: machine, Op: "profiles.put", Profile: name}
	job := remote.Job{Op: remote.OpPut, Args: remote.JobArgs{Profile: name, Vars: vars}}
	if h.hdlWriteRefused(w, r, machine, job, ae) {
		return
	}
	h.log.Printf("write: machine=%q op=put profile=%q vars=%d", machine, name, len(vars))
	h.relayWrite(w, r, machine, job, ae)
}

// setProfileVariable handles POST .../profiles/{profile}/set.
// Body: {"variable": "K", "value": "V"}. The value goes to the child only;
// it is never logged, audited or stored on the hub.
//
// setVarRequest is the body as a client sends it. The handler decodes it as
// setVarBody, whose pointer value tells a missing or null "value" from "":
// either is refused (400 "value is required"), never set as "".
type setVarRequest struct {
	Variable string `json:"variable"`
	Value    string `json:"value"`
}

type setVarBody struct {
	Variable string  `json:"variable"`
	Value    *string `json:"value"`
}

func (h *apiHandlers) setProfileVariable(w http.ResponseWriter, r *http.Request) {
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
		return
	}
	var req setVarBody
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidVar(req.Variable) {
		writeJSONError(w, http.StatusBadRequest, "invalid variable name")
		return
	}
	if req.Value == nil {
		writeJSONError(w, http.StatusBadRequest, "value is required")
		return
	}
	if !hdlVarWriteOK(w, req.Variable, *req.Value) {
		return
	}
	ae := &auditEntry{Machine: machine, Op: "profiles.set", Profile: name, Variable: req.Variable}
	value := *req.Value
	job := remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: name, Var: req.Variable, Value: &value}}
	if h.hdlWriteRefused(w, r, machine, job, ae) {
		return
	}
	h.log.Printf("write: machine=%q op=set profile=%q variable=%q", machine, name, hdlAuditText(req.Variable))
	h.relayWrite(w, r, machine, job, ae)
}

// unsetProfileVariable handles POST .../profiles/{profile}/unset.
type unsetVarRequest struct {
	Variable string `json:"variable"`
}

func (h *apiHandlers) unsetProfileVariable(w http.ResponseWriter, r *http.Request) {
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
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
	ae := &auditEntry{Machine: machine, Op: "profiles.unset", Profile: name, Variable: req.Variable}
	job := remote.Job{Op: remote.OpUnset, Args: remote.JobArgs{Profile: name, Var: req.Variable}}
	if h.hdlWriteRefused(w, r, machine, job, ae) {
		return
	}
	h.log.Printf("write: machine=%q op=unset profile=%q variable=%q", machine, name, hdlAuditText(req.Variable))
	h.relayWrite(w, r, machine, job, ae)
}

// deleteProfile handles DELETE /api/v1/machines/{machine}/profiles/{profile}.
// Deletion needs no reference check: the child's secret guard refuses a
// reference profile regardless (underSecretGuard runs before Delete).
func (h *apiHandlers) deleteProfile(w http.ResponseWriter, r *http.Request) {
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
		return
	}
	job := remote.Job{Op: remote.OpDelete, Args: remote.JobArgs{Profile: name}}
	h.log.Printf("write: machine=%q op=delete profile=%q", machine, name)
	h.relayWrite(w, r, machine, job, &auditEntry{Machine: machine, Op: "profiles.delete", Profile: name})
}
