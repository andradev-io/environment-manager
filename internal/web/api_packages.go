package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Package request endpoints (admin panel phase F, section 6 of the design
// note). A parent asks one machine for package installs by name only: groups
// of the machine's own package file or built-in catalog names, never a
// command, a manager, a package file, a catalog, a repository, a path or a
// URL (strict decoding refuses every other body key). Nothing installs
// without a person at the machine approving it in a terminal (`envmgr
// packages pending approve`).
//
// Who may do what (the route table rows are in handler.go, apiRouteRules):
//   - options (packages:request, session or token, no TOTP): relayed; the
//     hub checks the machine's answer (checkHubPackagesAnswer) before it is
//     answered here;
//   - create (packages:request): a session's request is sent at once after
//     a TOTP re-check; a token's is stored held on the hub and reaches no
//     machine (it never takes a TOTP code);
//   - send (session only, TOTP): a held draft is sent, counted once in the
//     machine's daily rate at that moment;
//   - cancel (packages:request, session or token, no TOTP);
//   - list and get (read): the hub's mirror.
//
// The hub's mirror is written only through remote.Hub's package methods
// (hub_packages.go): they check the grant mirror, the role, the one open
// request, the rates and the drafts again under the hub's state lock.
//
// What leaves these handlers: the hub's fixed text per code (never a
// machine's text), the request objects the hub builds (remote.PackagesRequest:
// hub times, fixed messages, the checked plan and result summaries), and the
// options the hub checked.
//
// TOTP (C10 #16, as dotfiles link and hosts apply): the code must be given
// first (400), then the hub's cheap refusals of the machine (unknown 404, no
// packages mirror 403 not_granted, read-only 403, an open request 409, the
// daily rate 429, offline 409; for a send also the draft's own state) are
// answered and audited, and only then is the code verified and its step
// claimed. A request the hub refuses anyway does not spend the admin's code.
//
// Audit (section 8): packages.request (a session's create or a token's held
// create), packages.send and packages.cancel, as the request's caller, with
// the request id and the group or package names as the target; a failed
// TOTP re-check on create and send is audited too. Options, the reads and a
// malformed request are never audited.

func registerPackagesRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/options", h.packagesOptions)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests", h.packagesCreate)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests/{id}/send", h.packagesSend)
	api.HandleFunc("POST /api/v1/machines/{machine}/packages/requests/{id}/cancel", h.packagesCancel)
	api.HandleFunc("GET /api/v1/machines/{machine}/packages/requests", h.packagesList)
	api.HandleFunc("GET /api/v1/machines/{machine}/packages/requests/{id}", h.packagesGet)
}

// The audit ops of the package routes. They are written out here, not taken
// from the jobs, so the audit-op guard (audit_ops_panel_test.go), which reads
// this package's source alone, can follow every op to its text.
const (
	auditOpPackagesRequest = "packages.request"
	auditOpPackagesSend    = "packages.send"
	auditOpPackagesCancel  = "packages.cancel"
)

// Texts and codes the web layer answers besides the hub's and the
// machine's (section 6).
const (
	// packagesTOTPFailed is the audit text of a failed TOTP re-check on
	// create and send.
	packagesTOTPFailed = "TOTP re-check failed"
	// packagesTokenTOTP answers an API token that sends a TOTP code: a
	// token's create only drafts, and a token never reaches a TOTP check.
	packagesTokenTOTP = "API tokens cannot send a TOTP code"
	// packagesCodeNotDelivered: no poll took the job in its queue wait; the
	// machine never saw it.
	packagesCodeNotDelivered = "not_delivered"
	// packagesCodeTimeout: the machine took the job and did not answer in
	// time (hdlRelayErr's code).
	packagesCodeTimeout = "timeout"
	// packagesCodeNotFound: an unknown machine or request.
	packagesCodeNotFound = "not_found"
	// packagesRequestNotFound answers an unknown request of a known machine.
	packagesRequestNotFound = "package request not found"
	// packagesCodeHubUnavailable: the hub cannot check the request now (its
	// state or token list could not be read); 503, section 6.
	packagesCodeHubUnavailable = "hub_unavailable"
	// packagesHubUnavailableText answers packagesCodeHubUnavailable and is
	// its audit text: fixed, never the error's own (it may name a file).
	packagesHubUnavailableText = "the parent cannot check this request right now; try again later"
)

// packagesHubUnavailable is the 503 of a hub that cannot check a request.
func packagesHubUnavailable() packagesFailure {
	return packagesFailure{status: http.StatusServiceUnavailable, code: packagesCodeHubUnavailable, msg: packagesHubUnavailableText}
}

// packagesNotDeliveredText answers ErrNotDelivered, per op: the hub withdrew
// the job before any poll took it. For a request or a send the request's
// record was deleted; for a cancel only the cancel was withdrawn, so the
// request is unchanged and can still be approved at the machine.
func packagesNotDeliveredText(op string) string {
	if op == remote.OpPackagesCancel {
		return "the machine did not take the cancel in time; the request is unchanged there and can still be approved"
	}
	return "the machine did not take the request in time; nothing was stored there"
}

// packagesTimeoutText is the fixed text of a delivered packages job that got
// no answer in time, per op.
func packagesTimeoutText(op string) string {
	switch op {
	case remote.OpPackagesRequest:
		return "the machine did not answer in time; the request may have reached it, and its state shows here when it reports"
	case remote.OpPackagesCancel:
		return "the machine did not answer in time; the request may have been cancelled there, and its state shows here when it reports"
	}
	return "the machine did not answer in time"
}

// packagesCodeStatus is the HTTP status of every code a package route may
// answer with, the machine's (after the hub checked them) and the hub's own
// (section 6). A code outside it never reaches a client as itself: it is
// answered as invalid_answer (502).
var packagesCodeStatus = map[string]int{
	remote.CodeNotGranted:          http.StatusForbidden,
	remote.CodeReadOnly:            http.StatusForbidden,
	remote.CodePrivileged:          http.StatusConflict,
	remote.CodeRequestOpen:         http.StatusConflict,
	remote.CodePlannerBusy:         http.StatusConflict,
	remote.CodeUnknownGroup:        http.StatusConflict,
	remote.CodeUnknownPackage:      http.StatusConflict,
	remote.CodeNoPackageFile:       http.StatusConflict,
	remote.CodeFileInvalid:         http.StatusConflict,
	remote.CodeNeedsReview:         http.StatusConflict,
	remote.CodePlanTooLarge:        http.StatusConflict,
	remote.CodeUnknownRequest:      http.StatusConflict,
	remote.CodeRequestFinal:        http.StatusConflict,
	remote.CodeRunning:             http.StatusConflict,
	remote.CodePackagesUnavailable: http.StatusConflict,
	remote.CodeUnknownOperation:    http.StatusConflict,
	pkgrequest.CodeDraftsFull:      http.StatusConflict,
	pkgrequest.CodeNotHeld:         http.StatusConflict,
	remote.CodeRateLimited:         http.StatusTooManyRequests,
	remote.CodeInvalidAnswer:       http.StatusBadGateway,
}

// packagesFailure is a refused or failed package call: the HTTP status, the
// code, the fixed text (also the audit error unless audit is set), and for
// unknown_package the name the hub kept.
type packagesFailure struct {
	status int
	code   string
	msg    string
	name   string
	audit  string
}

// auditText is the audit error of f.
func (f packagesFailure) auditText() string {
	if f.audit != "" {
		return f.audit
	}
	return f.msg
}

// packagesCodeFailure maps a code with its fixed text (pkgrequest.ErrorText).
func packagesCodeFailure(code string) packagesFailure {
	status, ok := packagesCodeStatus[code]
	if !ok {
		return packagesFailure{status: http.StatusBadGateway, code: remote.CodeInvalidAnswer, msg: remote.ErrPackagesInvalidAnswer.Error()}
	}
	if code == remote.CodeInvalidAnswer {
		return packagesFailure{status: status, code: code, msg: remote.ErrPackagesInvalidAnswer.Error()}
	}
	return packagesFailure{status: status, code: code, msg: pkgrequest.ErrorText(code)}
}

// packagesRefusal maps the checked refusal res of a machine: its code and
// the code's fixed text, never the machine's own words; unknown_package
// carries the name the hub kept (one of the request's names).
func packagesRefusal(res remote.Result) packagesFailure {
	f := packagesCodeFailure(res.Code)
	if f.code == remote.CodeUnknownPackage && res.Packages != nil {
		f.name = res.Packages.Name
	}
	return f
}

// packagesRelayErr maps an error of the hub's package methods or of
// Hub.Relay for a packages job. The packages outcomes come first
// (ErrNotDelivered, the invalid answer, an unknown request, the hub's own
// package refusals, ErrAgentNoPackages, the role, a timeout); unknown,
// offline and busy machines go through hdlRelayErr. Anything else (a state
// file the hub cannot read) is a 503 hub_unavailable (section 6: the hub
// cannot check) whose detail stays out of the log and the answer: its
// text may name a file of the hub's state.
func (h *apiHandlers) packagesRelayErr(machine string, job remote.Job, err error) packagesFailure {
	audit := relayAuditMessage(err)
	switch {
	case errors.Is(err, remote.ErrNotDelivered):
		return packagesFailure{status: http.StatusGatewayTimeout, code: packagesCodeNotDelivered, msg: packagesNotDeliveredText(job.Op), audit: audit}
	case errors.Is(err, remote.ErrPackagesRequestNotFound):
		return packagesFailure{status: http.StatusNotFound, code: packagesCodeNotFound, msg: packagesRequestNotFound, audit: audit}
	case remote.PackagesErrorCode(err) != "":
		f := packagesCodeFailure(remote.PackagesErrorCode(err))
		f.audit = audit
		return f
	case errors.Is(err, remote.ErrAgentNoPackages):
		f := packagesCodeFailure(remote.CodeNotGranted)
		f.audit = audit
		return f
	case errors.Is(err, remote.ErrAgentReadOnly):
		f := packagesCodeFailure(remote.CodeReadOnly)
		f.audit = audit
		return f
	case errors.Is(err, remote.ErrRelayTimeout):
		return packagesFailure{status: http.StatusGatewayTimeout, code: packagesCodeTimeout, msg: packagesTimeoutText(job.Op), audit: audit}
	case errors.Is(err, remote.ErrAgentNotFound), errors.Is(err, remote.ErrAgentOffline), errors.Is(err, remote.ErrAgentBusy):
		out := h.hdlRelayErr(machine, job, err)
		return packagesFailure{status: out.Status, code: out.Code, msg: out.Message, audit: out.Audit}
	}
	h.log.Printf("packages: machine=%q op=%s: the hub could not check the request", machine, job.Op)
	return packagesHubUnavailable()
}

// writePackagesFailure answers f: {"error", "code"}, plus "name" for an
// unknown_package the hub named.
func writePackagesFailure(w http.ResponseWriter, f packagesFailure) {
	if f.name == "" {
		writeJSONErrorCode(w, f.status, f.msg, f.code)
		return
	}
	writeJSON(w, f.status, struct {
		Error string `json:"error"`
		Code  string `json:"code"`
		Name  string `json:"name"`
	}{Error: f.msg, Code: f.code, Name: f.name})
}

// packagesAudit records one packages.* entry as the request's caller.
func (h *apiHandlers) packagesAudit(r *http.Request, machine, op, target string, ok bool, errText string) {
	h.hdlAuditResult(r, &auditEntry{Machine: machine, Op: op, Target: target}, ok, errText)
}

// packagesAuditTarget is the audit target of a request: its id (when it has
// one) and its group or package names, never anything a machine wrote.
// hdlBoundEntry caps it at 256 bytes.
func packagesAuditTarget(id string, spec pkgrequest.Spec) string {
	var parts []string
	if id != "" {
		parts = append(parts, "request="+id)
	}
	switch {
	case len(spec.Groups) > 0:
		parts = append(parts, "groups="+strings.Join(spec.Groups, ","))
	case len(spec.Names) > 0:
		parts = append(parts, "names="+strings.Join(spec.Names, ","))
	}
	return strings.Join(parts, " ")
}

// packagesMachine reads and checks the {machine} path segment; on failure it
// has answered 400.
func packagesMachine(w http.ResponseWriter, r *http.Request) (string, bool) {
	machine := r.PathValue("machine")
	return machine, hdlValidMachine(w, machine)
}

// packagesRequestID reads and checks the {id} path segment (32 lower-case
// hex digits); on failure it has answered 400.
func packagesRequestID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !pkgrequest.ValidRequestID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid request id")
		return "", false
	}
	return id, true
}

// tokenStoreID is the id the hub keeps for the API token that drafted a held
// request: derived from the token's stored hash (unique per token, salt
// included), so a token revoked and created again under the same name is
// another token. It is never shown and reveals nothing of the token.
func tokenStoreID(rec admin.TokenRecord) string {
	sum := sha256.Sum256([]byte("envmgr-packages-draft-token\x00" + rec.Hash))
	return hex.EncodeToString(sum[:16])
}

// packagesTokenAlive returns the hub's check of drafting tokens: a token id
// is alive while its token exists, has not expired (admin.ListTokens drops
// the expired ones) and belongs to the current admin (withAuth refuses the
// others, so their drafts must not be sent either). Both are read once, here, so the check
// the hub runs under its state lock reads no file.
func (h *apiHandlers) packagesTokenAlive() (remote.TokenAlive, error) {
	list, err := admin.ListTokens(h.parentDir)
	if err != nil {
		return nil, err
	}
	adminID, err := admin.CurrentAdminID(h.parentDir)
	if err != nil {
		return nil, err
	}
	alive := make(map[string]bool, len(list))
	for _, t := range list {
		if t.AdminID == adminID {
			alive[tokenStoreID(t)] = true
		}
	}
	return func(id string) bool { return alive[id] }, nil
}

// packagesAliveOrSkip is packagesTokenAlive for the routes where a token
// list that cannot be read only postpones the lazy closing of drafts: nil
// skips the check (logged without the error's text).
func (h *apiHandlers) packagesAliveOrSkip(machine string) remote.TokenAlive {
	alive, err := h.packagesTokenAlive()
	if err != nil {
		h.log.Printf("packages: machine=%q: the token list could not be read; drafts are not checked against it now", machine)
		return nil
	}
	return alive
}

// packagesOffline returns ErrAgentOffline when machine is not connected now
// (nil when it is), or the error of reading the hub's state.
func (h *apiHandlers) packagesOffline(machine string) (refused, err error) {
	statuses, err := h.hub.Status()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(statuses, func(s remote.AgentStatus) bool { return s.Name == machine })
	switch {
	case i < 0:
		return fmt.Errorf("%w: %q", remote.ErrAgentNotFound, machine), nil
	case !statuses[i].Online:
		return remote.ErrAgentOffline, nil
	}
	return nil, nil
}

// packagesHubRefused answers and audits (as op with target) the hub's cheap
// refusal of a send before the TOTP code is verified: check is the hub's
// own check (CheckPackagesSend or CheckPackagesDraftSend), then the machine
// must be online. It reports whether it refused.
func (h *apiHandlers) packagesHubRefused(w http.ResponseWriter, r *http.Request, machine, op, target string, job remote.Job, check func() error) bool {
	refused := check()
	if refused == nil {
		var err error
		refused, err = h.packagesOffline(machine)
		if err != nil {
			refused = err
		}
	}
	if refused == nil {
		return false
	}
	f := h.packagesRelayErr(machine, job, refused)
	h.packagesAudit(r, machine, op, target, false, f.auditText())
	writePackagesFailure(w, f)
	return true
}

// packagesCreateBody is the create body: exactly one of the two lists, and
// a session's TOTP code.
type packagesCreateBody struct {
	PackageGroups []string          `json:"packageGroups"`
	PackageNames  []string          `json:"packageNames"`
	TOTPCode      packagesCodeField `json:"totpCode"`
}

// packagesCodeField is the create body's totpCode: its value, and whether
// the body has the key at all. An API token may not send the key, whatever
// its value ("" and null included), so its presence is what counts. The
// value is a JSON string or null (null reads as ""); anything else is an
// invalid body, as for any string field.
type packagesCodeField struct {
	Given bool
	Code  string
}

func (f *packagesCodeField) UnmarshalJSON(b []byte) error {
	f.Given = true
	if string(b) == "null" {
		f.Code = ""
		return nil
	}
	return json.Unmarshal(b, &f.Code)
}

// packagesSendBody is the send body.
type packagesSendBody struct {
	TOTPCode string `json:"totpCode"`
}

// packagesListResponse is the list answer: newest first, at most 50.
type packagesListResponse struct {
	Requests []remote.PackagesRequest `json:"requests"`
}

// packagesOptions handles POST /api/v1/machines/{machine}/packages/options.
// Body: {}. It relays packages.options and answers the options the hub
// checked: {"file": {...}, "catalog": {...}}. Never audited (it changes
// nothing).
func (h *apiHandlers) packagesOptions(w http.ResponseWriter, r *http.Request) {
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	var req struct{}
	if !decodeJSON(w, r, &req) {
		return
	}
	job := remote.Job{Op: remote.OpPackagesOptions}
	h.log.Printf("packages: machine=%q op=%s", machine, job.Op)
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		writePackagesFailure(w, h.packagesRelayErr(machine, job, err))
		return
	}
	if !res.OK {
		writePackagesFailure(w, packagesRefusal(res))
		return
	}
	if res.Packages == nil || res.Packages.Options == nil {
		// The hub refuses such an answer; never pass on an empty success.
		writePackagesFailure(w, packagesCodeFailure(remote.CodeInvalidAnswer))
		return
	}
	writeJSON(w, http.StatusOK, res.Packages.Options)
}

// packagesCreate handles POST /api/v1/machines/{machine}/packages/requests.
// Body: {"packageGroups": [...]} or {"packageNames": [...]}, plus "totpCode"
// for a session. A session's request is sent to the machine at once (202
// with the request); a token's is stored held on the hub (202) and reaches
// no machine until a session sends it.
func (h *apiHandlers) packagesCreate(w http.ResponseWriter, r *http.Request) {
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	var req packagesCreateBody
	if !decodeJSON(w, r, &req) {
		return
	}
	spec := pkgrequest.Spec{Groups: req.PackageGroups, Names: req.PackageNames}
	if err := spec.Validate(); err != nil {
		// The text names the field and the position, never the value.
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	if tok := getToken(r); tok != nil {
		h.packagesDraft(w, r, machine, spec, *tok, req.TOTPCode.Given)
		return
	}
	target := packagesAuditTarget("", spec)
	job := remote.Job{Op: remote.OpPackagesRequest, Args: remote.JobArgs{PackageGroups: spec.Groups, PackageNames: spec.Names, RequestedBy: pkgrequest.RequestedByAdmin}}
	if !hdlTOTPCodeGiven(w, r, req.TOTPCode.Code, "totpCode") {
		h.packagesAudit(r, machine, auditOpPackagesRequest, target, false, packagesTOTPFailed)
		return
	}
	alive := h.packagesAliveOrSkip(machine)
	if h.packagesHubRefused(w, r, machine, auditOpPackagesRequest, target, job, func() error { return h.hub.CheckPackagesSend(machine, alive) }) {
		return
	}
	if !h.checkTOTP(w, r, req.TOTPCode.Code) {
		h.packagesAudit(r, machine, auditOpPackagesRequest, target, false, packagesTOTPFailed)
		return
	}
	h.log.Printf("packages: machine=%q op=%s groups=%d names=%d", machine, job.Op, len(spec.Groups), len(spec.Names))
	view, res, err := h.hub.SendPackagesRequest(context.Background(), machine, spec, alive)
	h.packagesSent(w, r, machine, auditOpPackagesRequest, "", job, spec, view, res, err)
}

// packagesDraft is a token's create: a held draft on the hub, drafted by
// the token (its name is shown, its store id never is). Nothing reaches the
// machine. A body with a totpCode key (codeGiven), whatever its value, is
// refused.
func (h *apiHandlers) packagesDraft(w http.ResponseWriter, r *http.Request, machine string, spec pkgrequest.Spec, tok admin.TokenRecord, codeGiven bool) {
	if codeGiven {
		writeJSONError(w, http.StatusBadRequest, packagesTokenTOTP)
		return
	}
	job := remote.Job{Op: remote.OpPackagesRequest}
	alive := h.packagesAliveOrSkip(machine)
	view, err := h.hub.CreatePackagesDraft(machine, spec, tok.Name, tokenStoreID(tok), alive)
	if err != nil {
		f := h.packagesRelayErr(machine, job, err)
		h.packagesAudit(r, machine, auditOpPackagesRequest, packagesAuditTarget("", spec), false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	h.log.Printf("packages: machine=%q op=draft request=%s groups=%d names=%d", machine, view.ID[:8], len(spec.Groups), len(spec.Names))
	h.packagesAudit(r, machine, auditOpPackagesRequest, packagesAuditTarget(view.ID, spec), true, "")
	writeJSON(w, http.StatusAccepted, view)
}

// packagesSent answers and audits (as op) the outcome of a send (a session's
// create, or a draft's send): 202 with the request when the machine took
// it, else the hub's or the machine's refusal with its fixed text. knownID
// is the request's id when the caller has it (a draft's send: its path id),
// "" for a session's create; a failed send returns no view and a refusal no
// id, so the audit target takes it from knownID.
func (h *apiHandlers) packagesSent(w http.ResponseWriter, r *http.Request, machine, op, knownID string, job remote.Job, spec pkgrequest.Spec, view remote.PackagesRequest, res remote.Result, err error) {
	id := view.ID
	if id == "" {
		id = knownID
	}
	if id == "" && res.Packages != nil {
		id = res.Packages.RequestID
	}
	target := packagesAuditTarget(id, spec)
	if err != nil {
		f := h.packagesRelayErr(machine, job, err)
		h.packagesAudit(r, machine, op, target, false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	if !res.OK {
		f := packagesRefusal(res)
		h.packagesAudit(r, machine, op, target, false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	if view.ID == "" {
		// The machine took it, but the mirror could not be read back: the
		// request object is built from what is known.
		view = remote.PackagesRequest{ID: id, Machine: machine, State: res.Packages.State, Spec: spec, RequestedBy: job.Args.RequestedBy, Message: pkgrequest.Message(res.Packages.State, "")}
	}
	h.packagesAudit(r, machine, op, target, true, "")
	writeJSON(w, http.StatusAccepted, view)
}

// packagesSend handles POST
// /api/v1/machines/{machine}/packages/requests/{id}/send. Body:
// {"totpCode"}. Session only: a held draft an API token made is sent to the
// machine (202 with the request), counted once in the machine's daily rate.
func (h *apiHandlers) packagesSend(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	id, ok := packagesRequestID(w, r)
	if !ok {
		return
	}
	var req packagesSendBody
	if !decodeJSON(w, r, &req) {
		return
	}
	job := remote.Job{Op: remote.OpPackagesRequest, Args: remote.JobArgs{RequestID: id}}
	if !hdlTOTPCodeGiven(w, r, req.TOTPCode, "totpCode") {
		h.packagesAudit(r, machine, auditOpPackagesSend, packagesAuditTarget(id, pkgrequest.Spec{}), false, packagesTOTPFailed)
		return
	}
	// A draft of a token that is gone must never be sent: a token list that
	// cannot be read refuses the send (503: the hub cannot check it).
	alive, err := h.packagesTokenAlive()
	if err != nil {
		h.log.Printf("packages: machine=%q op=send request=%s: the token list could not be read", machine, id[:8])
		f := packagesHubUnavailable()
		h.packagesAudit(r, machine, auditOpPackagesSend, packagesAuditTarget(id, pkgrequest.Spec{}), false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	// The draft's names for the audit target; an unknown machine or request
	// is refused here (404).
	view, err := h.hub.PackagesRequest(machine, id, alive)
	if err != nil {
		f := h.packagesRelayErr(machine, job, err)
		h.packagesAudit(r, machine, auditOpPackagesSend, packagesAuditTarget(id, pkgrequest.Spec{}), false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	spec := view.Spec
	target := packagesAuditTarget(id, spec)
	job.Args.PackageGroups, job.Args.PackageNames, job.Args.RequestedBy = spec.Groups, spec.Names, view.RequestedBy
	if h.packagesHubRefused(w, r, machine, auditOpPackagesSend, target, job, func() error { return h.hub.CheckPackagesDraftSend(machine, id, alive) }) {
		return
	}
	if !h.checkTOTP(w, r, req.TOTPCode) {
		h.packagesAudit(r, machine, auditOpPackagesSend, target, false, packagesTOTPFailed)
		return
	}
	h.log.Printf("packages: machine=%q op=send request=%s", machine, id[:8])
	view, res, err := h.hub.SendPackagesDraft(context.Background(), machine, id, alive)
	h.packagesSent(w, r, machine, auditOpPackagesSend, id, job, spec, view, res, err)
}

// packagesCancel handles POST
// /api/v1/machines/{machine}/packages/requests/{id}/cancel. Body: {}. A held
// draft becomes cancelled on the hub; a request on the machine that is not
// running is cancelled there (200 with the request in the state it has now:
// the machine's cancelled, or the hub's cancelled not_at_machine when the
// machine does not have it). A running request answers 409 running, an
// ended one 409 request_final.
func (h *apiHandlers) packagesCancel(w http.ResponseWriter, r *http.Request) {
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	id, ok := packagesRequestID(w, r)
	if !ok {
		return
	}
	var req struct{}
	if !decodeJSON(w, r, &req) {
		return
	}
	job := remote.Job{Op: remote.OpPackagesCancel, Args: remote.JobArgs{RequestID: id}}
	alive := h.packagesAliveOrSkip(machine)
	target := packagesAuditTarget(id, pkgrequest.Spec{})
	if v, err := h.hub.PackagesRequest(machine, id, alive); err == nil {
		target = packagesAuditTarget(id, v.Spec)
	}
	h.log.Printf("packages: machine=%q op=%s request=%s", machine, job.Op, id[:8])
	view, res, err := h.hub.CancelPackagesRequest(context.Background(), machine, id, alive)
	if err != nil {
		f := h.packagesRelayErr(machine, job, err)
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	switch {
	case res.OK && res.Packages != nil:
		// The machine cancelled it; its report brings the mirror there.
		view.State, view.Reason = res.Packages.State, pkgrequest.ReasonByParent
		view.Message = pkgrequest.Message(view.State, view.Reason)
	case !res.OK && res.Code == remote.CodeUnknownRequest:
		// The machine does not have it: the hub closed the record
		// (not_at_machine), which view shows.
	case !res.OK && res.Code != "":
		f := packagesRefusal(res)
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, f.auditText())
		writePackagesFailure(w, f)
		return
	}
	// A held draft was cancelled on the hub (nothing relayed), or the
	// machine answered.
	h.packagesAudit(r, machine, auditOpPackagesCancel, target, true, "")
	writeJSON(w, http.StatusOK, view)
}

// packagesList handles GET /api/v1/machines/{machine}/packages/requests: the
// hub's mirror of the machine's requests, newest first, at most 50.
func (h *apiHandlers) packagesList(w http.ResponseWriter, r *http.Request) {
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	list, err := h.hub.PackagesRequests(machine, h.packagesAliveOrSkip(machine))
	if err != nil {
		writePackagesFailure(w, h.packagesRelayErr(machine, remote.Job{Op: remote.OpPackagesRequest}, err))
		return
	}
	writeJSON(w, http.StatusOK, packagesListResponse{Requests: list})
}

// packagesGet handles GET /api/v1/machines/{machine}/packages/requests/{id}.
func (h *apiHandlers) packagesGet(w http.ResponseWriter, r *http.Request) {
	machine, ok := packagesMachine(w, r)
	if !ok {
		return
	}
	id, ok := packagesRequestID(w, r)
	if !ok {
		return
	}
	view, err := h.hub.PackagesRequest(machine, id, h.packagesAliveOrSkip(machine))
	if err != nil {
		writePackagesFailure(w, h.packagesRelayErr(machine, remote.Job{Op: remote.OpPackagesRequest}, err))
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// packagesGrantRemoved is the grant removal's work for the packages grant,
// after the hub dropped its mirror (RemoveAgentCap; the hub refuses new
// requests at once): every held draft of machine becomes hub-final
// cancelled (grant_removed), one packages.cancel audit line each; then an
// open request that is not running is cancelled on the machine, best
// effort (an offline machine cancels it at its next reconcile), audited the
// same way. It returns how many drafts it cancelled and what became of the
// open request.
func (h *apiHandlers) packagesGrantRemoved(r *http.Request, machine string) (int, string) {
	drafts, err := h.hub.CancelPackagesDrafts(machine, h.packagesAliveOrSkip(machine))
	if err != nil {
		// The drafts stay held, but no send passes the hub's grant check.
		h.log.Printf("grant removal: machine=%q: the held package drafts could not be cancelled", machine)
	}
	for _, d := range drafts {
		h.packagesAudit(r, machine, auditOpPackagesCancel, packagesGrantTarget(d.ID), true, "")
	}
	// The open request is looked up among every record the hub keeps for
	// the machine, not in the capped list the API shows.
	open, found, err := h.hub.OpenPackagesRequest(machine)
	switch {
	case err != nil:
		h.log.Printf("grant removal: machine=%q: the package requests could not be read", machine)
		return len(drafts), grantRequestUnknown
	case !found:
		return len(drafts), grantRequestNone
	case open.State == pkgrequest.StateRunning && !open.Overdue:
		return len(drafts), grantRequestRunning
	case open.State == pkgrequest.StateRunning:
		// overdue and running, with no other overdue open record: left to
		// the person at the machine, as nothing was heard of it
		return len(drafts), grantRequestNone
	}
	job := remote.Job{Op: remote.OpPackagesCancel, Args: remote.JobArgs{RequestID: open.ID}}
	target := packagesGrantTarget(open.ID)
	_, res, err := h.hub.CancelPackagesRequest(context.Background(), machine, open.ID, nil)
	switch {
	case err != nil:
		f := h.packagesRelayErr(machine, job, err)
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, f.auditText())
		return len(drafts), grantRequestNotReached
	case res.OK, res.Code == remote.CodeUnknownRequest:
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, true, "")
		return len(drafts), grantRequestCancelled
	case res.Code == remote.CodeRunning:
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, pkgrequest.ErrorText(remote.CodeRunning))
		return len(drafts), grantRequestRunning
	case res.Code == remote.CodeRequestFinal:
		h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, pkgrequest.ErrorText(remote.CodeRequestFinal))
		return len(drafts), grantRequestNone
	}
	f := packagesRefusal(res)
	h.packagesAudit(r, machine, auditOpPackagesCancel, target, false, f.auditText())
	return len(drafts), grantRequestNotReached
}

// packagesGrantTarget is the audit target of a cancel the grant removal
// made.
func packagesGrantTarget(id string) string {
	return "request=" + id + " reason=" + pkgrequest.ReasonGrantRemoved
}

// What a packages grant removal did with the machine's open request
// (grantRemoveResponse.OpenRequest).
const (
	grantRequestNone       = "none"        // no open request
	grantRequestCancelled  = "cancelled"   // the machine cancelled it, or does not have it
	grantRequestRunning    = "running"     // being installed: left to the person at the machine
	grantRequestNotReached = "not_reached" // the cancel did not reach the machine (offline, busy, no answer); it cancels at its next reconcile
	grantRequestUnknown    = "unknown"     // the hub could not read its requests
)
