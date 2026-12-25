package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Config-server sources in the panel (phase G, G3, section 4.10): attach
// (PUT, session only, TOTP) and detach (DELETE, profiles:write) of a
// profile's config-server source on one machine, relayed as config.attach
// and config.detach. Every refusal the hub can tell comes before the TOTP
// code is spent; the child checks everything again. No API text, audit
// reason or log line carries the child's own words.

// registerConfigRest registers the config-server source routes.
func registerConfigRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("PUT /api/v1/machines/{machine}/profiles/{profile}/source", h.attachSource)
	api.HandleFunc("DELETE /api/v1/machines/{machine}/profiles/{profile}/source", h.detachSource)
}

// The audit ops of the two routes (4.9).
const (
	auditOpSourceAttach = "profiles.source-attach"
	auditOpSourceDetach = "profiles.source-detach"
)

// The attach body's fixed texts, in check order (section 7).
const (
	attachTextRequired    = "server, app and env are required"
	attachTextLength      = "server must be at most 256 characters"
	attachTextASCII       = "server must use only printable ASCII characters (write an international host name in punycode)"
	attachTextURL         = "server must be an https URL without user info, query or fragment (plain http only for 127.x.x.x or [::1])"
	attachTextGrammar     = "server must be https://<host>[:<port>][/<path>] with a lower-case host of letters, digits, '-' and '.', or http://127.x.x.x[:<port>] or http://[::1][:<port>]; a path may hold only letters, digits, '.', '_', '-' and '/'"
	attachTextSegment     = "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit"
	attachTextRules       = "the source breaks the attach rules"
	attachTextTOTPFailed  = "TOTP re-check failed"
	attachServerMaxLength = 256
)

// attachRequest is the attach body (strict: unknown keys answer 400).
type attachRequest struct {
	Server   string `json:"server"`
	App      string `json:"app"`
	Env      string `json:"env"`
	TOTPCode string `json:"totpCode"`
}

// attachSourceView is the source as the attach answer shows it.
type attachSourceView struct {
	Type   string `json:"type"`
	Server string `json:"server"`
	App    string `json:"app"`
	Env    string `json:"env"`
	SetBy  string `json:"setBy"`
}

// attachResponse is the 200 answer of an attach: the child's ConfigResult,
// after remote's checkConfigAnswer, and the request's target.
type attachResponse struct {
	Changed     bool             `json:"changed"`
	KeyState    string           `json:"keyState"`
	NeedsAccept bool             `json:"needsAccept"`
	Source      attachSourceView `json:"source"`
}

// detachResponse is the 200 answer of a detach.
type detachResponse struct {
	Changed bool `json:"changed"`
}

// attachBodyError returns the fixed 400 text for the first rule req breaks,
// or "" when it passes them all, ending with the very Job.Validate that
// Hub.Relay runs, so no input that passes here fails inside the relay
// after a TOTP code was spent.
//
// The server is checked as typed: it is neither trimmed nor normalized
// (integrator decision on 4.10: a trailing slash, an upper-case scheme or a
// surrounding space is refused, not repaired), so the URL that travels is
// byte for byte the one the admin typed and saw.
func attachBodyError(profileName string, req attachRequest) string {
	if req.Server == "" || req.App == "" || req.Env == "" {
		return attachTextRequired
	}
	if text := attachServerError(req.Server); text != "" {
		return text
	}
	if !configsrc.ValidSegment(req.App) || !configsrc.ValidSegment(req.Env) {
		return attachTextSegment
	}
	if attachJob(profileName, req).Validate() != nil {
		return attachTextRules
	}
	return ""
}

// attachServerError returns the fixed 400 text for the first attach rule the
// server URL s breaks, or "". The servers saved in the panel follow it too.
func attachServerError(s string) string {
	switch {
	case len(s) > attachServerMaxLength:
		return attachTextLength
	case !printableASCII(s):
		return attachTextASCII
	}
	if _, err := configsrc.NormalizeServer(s); err != nil {
		return attachTextURL
	}
	if configsrc.ValidAttachServer(s) != nil {
		return attachTextGrammar
	}
	return ""
}

// printableASCII reports whether every byte of s is in 0x21-0x7e.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// attachJob is the config.attach job of a checked request.
func attachJob(profileName string, req attachRequest) remote.Job {
	return remote.Job{Op: remote.OpConfigAttach, Args: remote.JobArgs{
		Profile: profileName,
		Config:  &remote.ConfigTarget{Server: req.Server, App: req.App, Env: req.Env},
	}}
}

// attachSource handles PUT /api/v1/machines/{machine}/profiles/{profile}/source.
// Body: {"server", "app", "env", "totpCode"}. Session only, never a token
// (the route is scopeNever too). Order (4.10): (1) session, machine and
// profile names; (2) the body rules (400, not audited); (3) the hub's record
// of the machine: known, the config mirror, read-write, online; (4) one
// stored-inventory read: references and a different source the person set
// on the machine; (5) the TOTP re-check; (6) the relay. Steps 3 to 6 are
// audited, a failed TOTP re-check included.
func (h *apiHandlers) attachSource(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
		return
	}
	var req attachRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if text := attachBodyError(name, req); text != "" {
		writeJSONError(w, http.StatusBadRequest, text)
		return
	}
	job := attachJob(name, req)
	ae := &auditEntry{Machine: machine, Op: auditOpSourceAttach, Profile: name, Target: req.Server, App: req.App, Env: req.Env}
	if h.configHubRefused(w, r, machine, job, ae) {
		return
	}
	inv, ok := h.configInventory(w, r, machine, job, ae)
	if !ok {
		return
	}
	if p := inventoryProfile(inv, name); p != nil {
		if p.HasReferences {
			h.configRefuse(w, r, ae, http.StatusConflict, remote.CodeSecretProfile)
			return
		}
		if c := p.Config; c != nil && c.SetBy == remote.ConfigSetByLocal && otherLocalSource(c, req) {
			h.configRefuse(w, r, ae, http.StatusConflict, remote.CodeSourceLocal)
			return
		}
	}
	if !h.hdlTOTPGate(w, r, req.TOTPCode, "totpCode") {
		h.hdlAuditResult(r, ae, false, attachTextTOTPFailed)
		return
	}
	h.log.Printf("config: machine=%q op=%s profile=%q", machine, job.Op, name)
	res, ok := h.relayConfig(w, r, machine, job, ae)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, attachResponse{
		Changed:     res.Config.Changed,
		KeyState:    res.Config.KeyState,
		NeedsAccept: res.Config.NeedsAccept,
		Source: attachSourceView{
			Type: profile.SourceConfigServer, Server: req.Server, App: req.App, Env: req.Env,
			SetBy: res.Config.SetBy,
		},
	})
}

// otherLocalSource reports whether the person-set source c differs from the
// requested one. With a hidden server the hub cannot see the person's
// server, so it compares app and env only and leaves the rest to the child.
func otherLocalSource(c *remote.InventoryConfig, req attachRequest) bool {
	if c.App != req.App || c.Env != req.Env {
		return true
	}
	return !c.ServerHidden && c.Server != req.Server
}

// detachSource handles DELETE /api/v1/machines/{machine}/profiles/{profile}/source.
// Body: none, whitespace or {} (anything else 400). A session or a
// profiles:write token; no TOTP. Order: the body, the names, the hub's record
// of the machine, references in the stored inventory, the relay; every step
// after the names is audited.
func (h *apiHandlers) detachSource(w http.ResponseWriter, r *http.Request) {
	if !decodeEmptyBody(w, r) {
		return
	}
	machine, name, ok := hdlWriteTarget(w, r)
	if !ok {
		return
	}
	job := remote.Job{Op: remote.OpConfigDetach, Args: remote.JobArgs{Profile: name}}
	ae := &auditEntry{Machine: machine, Op: auditOpSourceDetach, Profile: name}
	if h.configHubRefused(w, r, machine, job, ae) {
		return
	}
	inv, ok := h.configInventory(w, r, machine, job, ae)
	if !ok {
		return
	}
	if p := inventoryProfile(inv, name); p != nil && p.HasReferences {
		h.configRefuse(w, r, ae, http.StatusConflict, remote.CodeSecretProfile)
		return
	}
	h.log.Printf("config: machine=%q op=%s profile=%q", machine, job.Op, name)
	res, ok := h.relayConfig(w, r, machine, job, ae)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, detachResponse{Changed: res.Config.Changed})
}

// decodeEmptyBody reads the detach body through the API body cap: empty or
// whitespace counts as {}; anything else must be exactly one JSON object
// with no key. A body over the cap is a 413, any other a 400.
func decodeEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		if isBodyTooLarge(err) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, bodyTooLargeMessage)
		} else {
			writeJSONError(w, http.StatusBadRequest, "invalid request body")
		}
		return false
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var empty struct{}
	err = dec.Decode(&empty)
	if err == nil {
		err = expectEOF(dec)
	}
	if err != nil || !strings.HasPrefix(string(bytes.TrimSpace(b)), "{") {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// configHubRefused answers, and audits as ae, the refusal Hub.Relay would
// give the config job from the hub's own record of machine, in Relay's
// order: unknown (404), no config mirror (403 not_granted), read-only (403),
// offline (409). A failure to read the hub's state is a 500. It reports
// whether it refused.
func (h *apiHandlers) configHubRefused(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) bool {
	statuses, err := h.hub.Status()
	if err != nil {
		h.log.Printf("config: machine=%q op=%s: the hub's state could not be read", machine, job.Op)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	var refused error
	i := slices.IndexFunc(statuses, func(s remote.AgentStatus) bool { return s.Name == machine })
	switch {
	case i < 0:
		refused = remote.ErrAgentNotFound
	case !remote.HasCap(statuses[i].Caps, remote.CapConfig):
		refused = remote.ErrAgentNoConfig
	case statuses[i].Role != remote.RoleReadWrite:
		refused = remote.ErrAgentReadOnly
	case !statuses[i].Online:
		refused = remote.ErrAgentOffline
	default:
		return false
	}
	out := h.hdlRelayErr(machine, job, refused)
	h.hdlAuditResult(r, ae, false, out.Audit)
	writeJSONErrorCode(w, out.Status, out.Message, out.Code)
	return true
}

// configInventory reads the stored inventory once and returns machine's;
// a read failure is answered 500 "internal error", logged and audited.
func (h *apiHandlers) configInventory(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) (remote.InventoryResult, bool) {
	all, err := h.hub.State().LoadInventory()
	if err != nil {
		h.log.Printf("config: machine=%q op=%s: inventory read: %v", machine, job.Op, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return remote.InventoryResult{}, false
	}
	return all[machine], true
}

// inventoryProfile returns the profile name of inv, or nil.
func inventoryProfile(inv remote.InventoryResult, name string) *remote.InventoryProfile {
	for i := range inv.Profiles {
		if inv.Profiles[i].Name == name {
			return &inv.Profiles[i]
		}
	}
	return nil
}

// configRefuse answers and audits a hub-side refusal with code's fixed text.
func (h *apiHandlers) configRefuse(w http.ResponseWriter, r *http.Request, ae *auditEntry, status int, code string) {
	text := remote.ConfigErrorText(code)
	h.hdlAuditResult(r, ae, false, text)
	writeJSONErrorCode(w, status, text, code)
}

// relayConfig relays job and audits the outcome as ae. A relay error is
// classified by hdlRelayErr, a child refusal by configChildRefusal; both
// are answered here. On success it returns the checked answer, whose Config
// block checkConfigAnswer guarantees.
func (h *apiHandlers) relayConfig(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) (remote.Result, bool) {
	res, err := h.hub.Relay(context.Background(), machine, job)
	var out relayOutcome
	switch {
	case err != nil:
		out = h.hdlRelayErr(machine, job, err)
	case !res.OK || res.Config == nil:
		out = configChildRefusal(res)
	default:
		h.hdlAuditResult(r, ae, true, "")
		return res, true
	}
	h.hdlAuditResult(r, ae, false, out.Audit)
	writeJSONErrorCode(w, out.Status, out.Message, out.Code)
	return remote.Result{}, false
}

// configChildRefusals maps a config.* refusal code, after checkConfigAnswer,
// to its HTTP status (the status contract of section 4.10).
var configChildRefusals = map[string]int{
	remote.CodeNotGranted:       http.StatusForbidden,
	remote.CodeReadOnly:         http.StatusForbidden,
	remote.CodeSecretProfile:    http.StatusConflict,
	remote.CodeSourceLocal:      http.StatusConflict,
	remote.CodeUnknownOperation: http.StatusConflict,
	remote.CodeInvalidRequest:   http.StatusConflict,
	remote.CodeConfigFailed:     http.StatusBadGateway,
	remote.CodeInvalidAnswer:    http.StatusBadGateway,
}

// configChildRefusal classifies a config.* answer with OK false, which has
// already passed remote's checkConfigAnswer: the config counterpart of the
// hosts-only hdlChildRefusal. The answer text and the audit reason are both
// remote.ConfigErrorText of the code, never the child's text; a detach
// answered NotFound is 404 "profile not found"; anything else (which cannot
// pass checkConfigAnswer) is 502 invalid_answer.
func configChildRefusal(res remote.Result) relayOutcome {
	if res.Code == "" && res.NotFound {
		text := remote.ConfigErrorText("not_found")
		return relayOutcome{Code: "not_found", Status: http.StatusNotFound, Message: text, Audit: text}
	}
	status, ok := configChildRefusals[res.Code]
	code := res.Code
	if !ok {
		status, code = http.StatusBadGateway, remote.CodeInvalidAnswer
	}
	text := remote.ConfigErrorText(code)
	return relayOutcome{Code: code, Status: status, Message: text, Audit: text}
}
