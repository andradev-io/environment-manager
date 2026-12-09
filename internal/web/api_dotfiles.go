package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Dotfiles endpoints (admin panel phase E, section 5 of the design note).
// They relay the five dotfiles operations to one machine, which acts only on
// its registered repository: no body key can name a path, a URL, a
// repository, a branch or an entry (strict decoding refuses every other key).
// Status, plan, pull and unlink take the dotfiles:write scope; a real link
// needs a session and a TOTP re-check (never a token). The route table rows
// are in handler.go (apiRouteRules); every route registers through the
// routeRegistrar newWebStack passes, so the route-coverage test sees it.
//
// What leaves these handlers: the hub's fixed text per code (never the
// child's error text), and the dotfiles block the hub validated
// (remote.ValidateDotfilesResult), projected per route and with every count
// computed here from the validated entries. The dotfiles allowance, the role
// and the one-job-per-machine rule are checked by the hub and the child; the
// dotfiles.changed and operation.failed webhooks come from the hub.
//
// Audit (decision 26): one entry per real pull, link and unlink, including
// the refusals of the hub or the child, and one per failed TOTP re-check on
// link; none for status, plan, a dry-run unlink or a malformed request. The
// target is built here from validated ids and counts only.

func registerDotfilesRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/status", h.dotfilesStatus)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/plan", h.dotfilesPlan)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/pull", h.dotfilesPull)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/link", h.dotfilesLink)
	api.HandleFunc("POST /api/v1/machines/{machine}/dotfiles/unlink", h.dotfilesUnlink)
}

// writeJSONErrorCode answers status with {"error": msg, "code": code}: msg is
// the hub's fixed text, never a child's.
func writeJSONErrorCode(w http.ResponseWriter, status int, msg, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, err := json.Marshal(struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}{Error: msg, Code: code})
	if err != nil {
		b = []byte(`{"error":"internal error"}`)
	}
	_, _ = w.Write(append(b, '\n'))
}

// Codes the web layer answers besides the child's (section 9). The relay
// outcomes not_found, offline, busy and timeout come from hdlRelayErr.
const (
	// codeBusy: the machine cannot take the job now (remote.ErrAgentBusy): it
	// has a dotfiles job in hand (remote.ErrDotfilesBusy, the hub's dotfiles
	// text) or its job queue is full (hdlBusyText).
	codeBusy = "busy"
	// dotfilesCodeNotDelivered: no poll took the job in time; nothing ran.
	dotfilesCodeNotDelivered = "not_delivered"
	// dotfilesCodeFailed: the machine failed without a code the hub knows;
	// the hub answers with its generic text.
	dotfilesCodeFailed = "failed"
	// dotfilesTOTPFailed is the audit text of a failed TOTP re-check on link.
	dotfilesTOTPFailed = "TOTP re-check failed"
)

// The audit ops of the dotfiles routes. They are written out here, not taken
// from the job (remote.OpDotfilesPull...), so the audit-op guard
// (audit_ops_panel_test.go), which reads this package's source alone, can
// follow every op to its text; a test holds them equal to remote's op names.
const (
	auditOpDotfilesPull   = "dotfiles.pull"
	auditOpDotfilesLink   = "dotfiles.link"
	auditOpDotfilesUnlink = "dotfiles.unlink"
)

// dotfilesChildStatus is the HTTP status of each code a child may answer to a
// dotfiles job (after the hub checked it), plus the hub's invalid_answer. A
// code outside this table never reaches a client as itself: it is answered
// as dotfilesCodeFailed (502).
var dotfilesChildStatus = map[string]int{
	remote.CodeNotGranted:       http.StatusForbidden,
	remote.CodeReadOnly:         http.StatusForbidden,
	remote.CodePrivileged:       http.StatusConflict,
	remote.CodeNoRepository:     http.StatusConflict,
	remote.CodeRepoRefused:      http.StatusConflict,
	remote.CodeManifestInvalid:  http.StatusConflict,
	remote.CodePlanChanged:      http.StatusConflict,
	remote.CodePlanTooLarge:     http.StatusConflict,
	remote.CodeLocked:           http.StatusConflict,
	remote.CodeRepoDirty:        http.StatusConflict,
	remote.CodeNotGit:           http.StatusConflict,
	remote.CodeNoUpstream:       http.StatusConflict,
	remote.CodeGitMissing:       http.StatusConflict,
	remote.CodeRemoteRefused:    http.StatusConflict,
	remote.CodeHooksDirNotEmpty: http.StatusConflict,
	remote.CodeUnknownOperation: http.StatusConflict,
	remote.CodeGitFailed:        http.StatusBadGateway,
	remote.CodeGitTimeout:       http.StatusBadGateway,
	remote.CodeInvalidAnswer:    http.StatusBadGateway,
	remote.CodeStopped:          http.StatusGatewayTimeout,
}

// dotfilesRelayTexts are the relay outcomes whose hdlRelayErr message is
// replaced by the hub's dotfiles text (remote.DotfilesErrorText). Busy is
// not one: hdlRelayErr already gives the dotfiles text to a machine with a
// dotfiles job in hand and the neutral one to a full queue.
var dotfilesRelayTexts = map[string]bool{
	"not_found":           true,
	"offline":             true,
	"timeout":             true,
	remote.CodeNotGranted: true,
	remote.CodeReadOnly:   true,
}

// dotfilesFailure is a refused or failed dotfiles request: the HTTP status,
// the code and the hub's fixed text, which is also the audit error.
type dotfilesFailure struct {
	status int
	code   string
	msg    string
}

// dotfilesChildFailure maps the code of a failed answer the hub checked.
func dotfilesChildFailure(code string) dotfilesFailure {
	status, ok := dotfilesChildStatus[code]
	if !ok {
		return dotfilesFailure{status: http.StatusBadGateway, code: dotfilesCodeFailed, msg: remote.DotfilesErrorText("")}
	}
	return dotfilesFailure{status: status, code: code, msg: remote.DotfilesErrorText(code)}
}

// dotfilesRelayFailure maps an error of Hub.Relay. ErrNotDelivered is the
// only relay error of dotfiles jobs alone; every other one goes through
// hdlRelayErr (which logs an unexpected error and answers it as a generic
// internal error), with the hub's dotfiles text in place of its message.
func (h *apiHandlers) dotfilesRelayFailure(machine string, job remote.Job, err error) dotfilesFailure {
	if errors.Is(err, remote.ErrNotDelivered) {
		return dotfilesFailure{status: http.StatusGatewayTimeout, code: dotfilesCodeNotDelivered, msg: remote.DotfilesErrorText(dotfilesCodeNotDelivered)}
	}
	out := h.hdlRelayErr(machine, job, err)
	msg := out.Message
	if dotfilesRelayTexts[out.Code] {
		msg = remote.DotfilesErrorText(out.Code)
	}
	return dotfilesFailure{status: out.Status, code: out.Code, msg: msg}
}

// dotfilesHubRefused answers, and audits as a failed dotfiles.link, the
// refusal Hub.Relay would give job from the hub's own record of machine
// (hdlHubRefusalErr: an unknown machine 404, no dotfiles mirror 403
// not_granted, a read-only machine 403 read_only, an offline one 409), with
// the dotfiles texts a relay error gets (dotfilesRelayFailure), and reports
// whether it refused. A failure to read the hub's state is a 500. The relay
// checks the machine again.
func (h *apiHandlers) dotfilesHubRefused(w http.ResponseWriter, r *http.Request, machine string, job remote.Job) bool {
	refused, err := h.hdlHubRefusalErr(machine, job)
	if err != nil {
		// The error text can name a file of the hub's state: it stays out
		// of the log, like every path.
		h.log.Printf("dotfiles: machine=%q op=%s: the hub's state could not be read", machine, job.Op)
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, nil), false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	if refused == nil {
		return false
	}
	f := h.dotfilesRelayFailure(machine, job, refused)
	h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, nil), false, f.msg)
	writeJSONErrorCode(w, f.status, f.msg, f.code)
	return true
}

// dotfilesRelay relays job to machine. It returns the checked answer, and a
// failure unless the machine answered OK with a dotfiles block. The answer
// is returned with a failure too: a plan_changed refusal carries the new
// plan, a stopped one the entries done before the deadline.
func (h *apiHandlers) dotfilesRelay(machine string, job remote.Job) (remote.Result, *dotfilesFailure) {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		f := h.dotfilesRelayFailure(machine, job, err)
		return remote.Result{}, &f
	}
	if !res.OK {
		f := dotfilesChildFailure(res.Code)
		return res, &f
	}
	if res.Dotfiles == nil {
		// The hub refuses such an answer; never pass on an empty success.
		f := dotfilesChildFailure(remote.CodeInvalidAnswer)
		return remote.Result{}, &f
	}
	return res, nil
}

// dotfilesErrorBody is the body of a failure: the hub's text and the code,
// with the new plan on plan_changed and the partial result on stopped.
type dotfilesErrorBody struct {
	Error  string                `json:"error"`
	Code   string                `json:"code"`
	Plan   *dotfilesPlanResponse `json:"plan,omitempty"`
	Result any                   `json:"result,omitempty"`
}

// writeDotfilesFailure answers f. res is the checked answer that came with
// it (zero for a relay error); out builds the route's response from a
// partial block.
func writeDotfilesFailure(w http.ResponseWriter, machine string, job remote.Job, f dotfilesFailure, res remote.Result, out func(*remote.DotfilesResult) any) {
	if res.Dotfiles == nil || (f.code != remote.CodePlanChanged && f.code != remote.CodeStopped) {
		writeJSONErrorCode(w, f.status, f.msg, f.code)
		return
	}
	body := dotfilesErrorBody{Error: f.msg, Code: f.code}
	if f.code == remote.CodePlanChanged {
		if job.Op != remote.OpDotfilesLink {
			// The hub accepts plan_changed on a link only.
			writeJSONErrorCode(w, f.status, f.msg, f.code)
			return
		}
		p := dotfilesPlanOut(machine, dotfilesModeOf(job), res.Dotfiles)
		body.Plan = &p
	} else {
		body.Result = out(res.Dotfiles)
	}
	writeJSON(w, f.status, body)
}

// Requests. decodeJSON refuses every key a struct does not name, so no path,
// URL, repository, branch or entry can be sent.

type dotfilesPlanRequest struct {
	Mode string `json:"mode"`
}

type dotfilesLinkRequest struct {
	PlanID   string `json:"planId"`
	Mode     string `json:"mode"`
	TOTPCode string `json:"totpCode"`
}

type dotfilesUnlinkRequest struct {
	// DryRun is required: a body that forgets it never unlinks for real.
	DryRun *bool `json:"dryRun"`
}

// dotfilesCopyMode reads a request's mode: "link" (also when absent) or
// "copy".
func dotfilesCopyMode(mode string) (copyMode, ok bool) {
	switch mode {
	case "", remote.DotfilesModeLink:
		return false, true
	case remote.DotfilesModeCopy:
		return true, true
	}
	return false, false
}

// dotfilesModeOf is the mode a plan or link job asked for.
func dotfilesModeOf(job remote.Job) string {
	if job.Args.Copy {
		return remote.DotfilesModeCopy
	}
	return remote.DotfilesModeLink
}

// dotfilesMachine reads and checks the {machine} path segment; on failure it
// has answered 400.
func dotfilesMachine(w http.ResponseWriter, r *http.Request) (string, bool) {
	machine := r.PathValue("machine")
	return machine, hdlValidMachine(w, machine)
}

// Responses (200). Every entry is projected to the fields its route
// documents; every count is computed from the validated entries.

type dotfilesStatusCounts struct {
	Total      int `json:"total"`
	InPlace    int `json:"inPlace"`
	NotInPlace int `json:"notInPlace"`
}

type dotfilesStatusResponse struct {
	Machine    string                 `json:"machine"`
	Registered bool                   `json:"registered"`
	Repo       *remote.DotfilesRepo   `json:"repo,omitempty"`
	Entries    []remote.DotfilesEntry `json:"entries"`
	Counts     dotfilesStatusCounts   `json:"counts"`
}

type dotfilesPlanCounts struct {
	Change  int `json:"change"`
	OK      int `json:"ok"`
	Skipped int `json:"skipped"`
	Refused int `json:"refused"`
}

type dotfilesPlanResponse struct {
	Machine string                 `json:"machine"`
	Mode    string                 `json:"mode"`
	PlanID  string                 `json:"planId"`
	Repo    *remote.DotfilesRepo   `json:"repo,omitempty"`
	Entries []remote.DotfilesEntry `json:"entries"`
	Counts  dotfilesPlanCounts     `json:"counts"`
}

type dotfilesPulled struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type dotfilesPullResponse struct {
	Machine string               `json:"machine"`
	Repo    *remote.DotfilesRepo `json:"repo,omitempty"`
	Pulled  dotfilesPulled       `json:"pulled"`
	Changed bool                 `json:"changed"`
}

type dotfilesLinkCounts struct {
	Changed int `json:"changed"`
	OK      int `json:"ok"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
}

type dotfilesLinkResponse struct {
	Machine string                 `json:"machine"`
	Mode    string                 `json:"mode"`
	PlanID  string                 `json:"planId"`
	Entries []remote.DotfilesEntry `json:"entries"`
	Counts  dotfilesLinkCounts     `json:"counts"`
}

type dotfilesUnlinkCounts struct {
	Unlinked int `json:"unlinked"`
	Restored int `json:"restored"`
	Kept     int `json:"kept"`
	Gone     int `json:"gone"`
	Failed   int `json:"failed"`
}

type dotfilesUnlinkResponse struct {
	Machine  string                 `json:"machine"`
	DryRun   bool                   `json:"dryRun"`
	Recorded int                    `json:"recorded"`
	Entries  []remote.DotfilesEntry `json:"entries"`
	Counts   dotfilesUnlinkCounts   `json:"counts"`
}

// dotfilesProject copies each entry through keep (which drops the fields its
// route does not carry); the result is never nil.
func dotfilesProject(in []remote.DotfilesEntry, keep func(remote.DotfilesEntry) remote.DotfilesEntry) []remote.DotfilesEntry {
	out := make([]remote.DotfilesEntry, 0, len(in))
	for _, e := range in {
		out = append(out, keep(e))
	}
	return out
}

func dotfilesStatusOut(machine string, d *remote.DotfilesResult) dotfilesStatusResponse {
	resp := dotfilesStatusResponse{Machine: machine, Registered: d.Registered, Repo: d.Repo}
	resp.Entries = dotfilesProject(d.Entries, func(e remote.DotfilesEntry) remote.DotfilesEntry {
		return remote.DotfilesEntry{Src: e.Src, Dest: e.Dest, Target: e.Target, Name: e.Name, State: e.State}
	})
	for _, e := range d.Entries {
		if e.InPlace() {
			resp.Counts.InPlace++
		}
	}
	resp.Counts.Total = len(d.Entries)
	resp.Counts.NotInPlace = resp.Counts.Total - resp.Counts.InPlace
	return resp
}

func dotfilesPlanOut(machine, mode string, d *remote.DotfilesResult) dotfilesPlanResponse {
	if d.Mode != "" {
		mode = d.Mode // the hub checked it is the mode the job asked for
	}
	resp := dotfilesPlanResponse{Machine: machine, Mode: mode, PlanID: d.PlanID, Repo: d.Repo}
	resp.Entries = dotfilesProject(d.Entries, func(e remote.DotfilesEntry) remote.DotfilesEntry {
		return remote.DotfilesEntry{Src: e.Src, Dest: e.Dest, Target: e.Target, Name: e.Name, State: e.State, Op: e.Op, Backup: e.Backup, Reason: e.Reason, Failed: e.Failed}
	})
	for _, e := range d.Entries {
		switch {
		case strings.HasPrefix(e.Op, "would-"):
			resp.Counts.Change++
		case e.Op == "ok":
			resp.Counts.OK++
		case e.Op == "skipped":
			resp.Counts.Skipped++
		case e.Op == "failed":
			resp.Counts.Refused++ // a dry run fails a refused entry or a missing source
		}
	}
	return resp
}

func dotfilesPullOut(machine string, d *remote.DotfilesResult) dotfilesPullResponse {
	resp := dotfilesPullResponse{Machine: machine, Repo: d.Repo}
	if d.Pulled != nil {
		resp.Pulled = dotfilesPulled{From: d.Pulled.From, To: d.Pulled.To}
		resp.Changed = d.Pulled.From != d.Pulled.To
	}
	return resp
}

// dotfilesLinkChangeOps are the ops of a real link that changed the machine.
var dotfilesLinkChangeOps = map[string]bool{"linked": true, "copied": true, "completed": true}

func dotfilesLinkOut(machine string, job remote.Job, d *remote.DotfilesResult) dotfilesLinkResponse {
	mode, planID := d.Mode, d.PlanID
	if mode == "" {
		mode = dotfilesModeOf(job) // a stopped run may leave it out
	}
	if planID == "" {
		planID = job.Args.PlanID
	}
	resp := dotfilesLinkResponse{Machine: machine, Mode: mode, PlanID: planID}
	resp.Entries = dotfilesProject(d.Entries, func(e remote.DotfilesEntry) remote.DotfilesEntry {
		return remote.DotfilesEntry{Src: e.Src, Dest: e.Dest, Target: e.Target, Name: e.Name, Op: e.Op, Backup: e.Backup, Reason: e.Reason, Failed: e.Failed}
	})
	for _, e := range d.Entries {
		switch {
		case dotfilesLinkChangeOps[e.Op]:
			resp.Counts.Changed++
		case e.Op == "ok":
			resp.Counts.OK++
		case e.Op == "skipped":
			resp.Counts.Skipped++
		}
		if e.Failed || e.Op == "failed" {
			resp.Counts.Failed++
		}
	}
	return resp
}

func dotfilesUnlinkOut(machine string, dryRun bool, d *remote.DotfilesResult) dotfilesUnlinkResponse {
	resp := dotfilesUnlinkResponse{Machine: machine, DryRun: dryRun, Recorded: d.Recorded}
	resp.Entries = dotfilesProject(d.Entries, func(e remote.DotfilesEntry) remote.DotfilesEntry {
		return remote.DotfilesEntry{Src: e.Src, Target: e.Target, Name: e.Name, Op: e.Op, Backup: e.Backup, Reason: e.Reason, Failed: e.Failed, NewerBackups: e.NewerBackups}
	})
	for _, e := range d.Entries {
		switch {
		case strings.HasPrefix(e.Op, "unlinked"):
			resp.Counts.Unlinked++
		case strings.HasPrefix(e.Op, "gone"):
			resp.Counts.Gone++
		case e.Op == "kept":
			resp.Counts.Kept++
		}
		if strings.HasSuffix(e.Op, "+restored") || strings.HasSuffix(e.Op, "+would-restore") {
			resp.Counts.Restored++
		}
		if e.Failed {
			resp.Counts.Failed++
		}
	}
	return resp
}

// Audit targets: validated ids and counts only, never an entry, a path or
// text from the machine (hdlBoundEntry caps them at 256 bytes).

func dotfilesLinkTarget(job remote.Job, d *remote.DotfilesResult) string {
	t := fmt.Sprintf("plan=%s mode=%s", job.Args.PlanID, dotfilesModeOf(job))
	if d == nil {
		return t
	}
	c := dotfilesLinkOut("", job, d).Counts
	backups := 0
	for _, e := range d.Entries {
		if e.Backup != "" {
			backups++
		}
	}
	return t + fmt.Sprintf(" changed=%d backups=%d failed=%d", c.Changed, backups, c.Failed)
}

func dotfilesPullTarget(d *remote.DotfilesResult) string {
	if d == nil || d.Pulled == nil {
		return ""
	}
	from := d.Pulled.From
	if from == "" {
		from = "-" // an unborn branch had no commit
	}
	return fmt.Sprintf("from=%s to=%s", from, d.Pulled.To)
}

func dotfilesUnlinkTarget(d *remote.DotfilesResult) string {
	if d == nil {
		return ""
	}
	c := dotfilesUnlinkOut("", false, d).Counts
	return fmt.Sprintf("unlinked=%d restored=%d kept=%d gone=%d failed=%d", c.Unlinked, c.Restored, c.Kept, c.Gone, c.Failed)
}

// dotfilesEntriesFailed is the audit error of an answer whose entries failed.
func dotfilesEntriesFailed(n int) string {
	if n == 1 {
		return "1 entry failed"
	}
	return fmt.Sprintf("%d entries failed", n)
}

// dotfilesAudit records one dotfiles.* entry as the request's caller.
func (h *apiHandlers) dotfilesAudit(r *http.Request, machine, op, target string, ok bool, errText string) {
	h.hdlAuditResult(r, &auditEntry{Machine: machine, Op: op, Target: target}, ok, errText)
}

// dotfilesStatus handles POST /api/v1/machines/{machine}/dotfiles/status.
// Body: {}. Not audited (it changes nothing).
func (h *apiHandlers) dotfilesStatus(w http.ResponseWriter, r *http.Request) {
	machine, ok := dotfilesMachine(w, r)
	if !ok {
		return
	}
	var req struct{}
	if !decodeJSON(w, r, &req) {
		return
	}
	job := remote.Job{Op: remote.OpDotfilesStatus}
	h.log.Printf("dotfiles: machine=%q op=%s", machine, job.Op)
	res, f := h.dotfilesRelay(machine, job)
	if f != nil {
		writeDotfilesFailure(w, machine, job, *f, res, func(d *remote.DotfilesResult) any { return dotfilesStatusOut(machine, d) })
		return
	}
	writeJSON(w, http.StatusOK, dotfilesStatusOut(machine, res.Dotfiles))
}

// dotfilesPlan handles POST /api/v1/machines/{machine}/dotfiles/plan.
// Body: {"mode": "link"|"copy"} (absent: link). Not audited (it writes
// nothing); the plan id it answers is what a link must name.
func (h *apiHandlers) dotfilesPlan(w http.ResponseWriter, r *http.Request) {
	machine, ok := dotfilesMachine(w, r)
	if !ok {
		return
	}
	var req dotfilesPlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	copyMode, ok := dotfilesCopyMode(req.Mode)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid mode (link or copy)")
		return
	}
	job := remote.Job{Op: remote.OpDotfilesPlan, Args: remote.JobArgs{Copy: copyMode}}
	h.log.Printf("dotfiles: machine=%q op=%s mode=%s", machine, job.Op, dotfilesModeOf(job))
	res, f := h.dotfilesRelay(machine, job)
	if f != nil {
		writeDotfilesFailure(w, machine, job, *f, res, func(d *remote.DotfilesResult) any { return dotfilesPlanOut(machine, dotfilesModeOf(job), d) })
		return
	}
	writeJSON(w, http.StatusOK, dotfilesPlanOut(machine, dotfilesModeOf(job), res.Dotfiles))
}

// dotfilesPull handles POST /api/v1/machines/{machine}/dotfiles/pull.
// Body: {}. A pull creates no link, but in link mode every linked file shows
// the pulled content at once (decision 13), so it is audited.
func (h *apiHandlers) dotfilesPull(w http.ResponseWriter, r *http.Request) {
	machine, ok := dotfilesMachine(w, r)
	if !ok {
		return
	}
	var req struct{}
	if !decodeJSON(w, r, &req) {
		return
	}
	job := remote.Job{Op: remote.OpDotfilesPull}
	h.log.Printf("dotfiles: machine=%q op=%s", machine, job.Op)
	res, f := h.dotfilesRelay(machine, job)
	if f != nil {
		h.dotfilesAudit(r, machine, auditOpDotfilesPull, dotfilesPullTarget(res.Dotfiles), false, f.msg)
		if res.Dotfiles != nil && res.Dotfiles.Pulled == nil {
			// A stopped pull whose state after git could not be read: its
			// outcome is not known, so no result (and no "changed": false).
			res.Dotfiles = nil
		}
		writeDotfilesFailure(w, machine, job, *f, res, func(d *remote.DotfilesResult) any { return dotfilesPullOut(machine, d) })
		return
	}
	h.dotfilesAudit(r, machine, auditOpDotfilesPull, dotfilesPullTarget(res.Dotfiles), true, "")
	writeJSON(w, http.StatusOK, dotfilesPullOut(machine, res.Dotfiles))
}

// dotfilesLink handles POST /api/v1/machines/{machine}/dotfiles/link.
// Body: {"planId", "mode", "totpCode"}. Session only, with a TOTP re-check:
// the child applies the plan only when its id is still planId, and answers
// plan_changed (409, with the new plan) otherwise.
func (h *apiHandlers) dotfilesLink(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine, ok := dotfilesMachine(w, r)
	if !ok {
		return
	}
	var req dotfilesLinkRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !dotfiles.ValidPlanID(req.PlanID) {
		writeJSONError(w, http.StatusBadRequest, "invalid plan id")
		return
	}
	copyMode, ok := dotfilesCopyMode(req.Mode)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid mode (link or copy)")
		return
	}
	job := remote.Job{Op: remote.OpDotfilesLink, Args: remote.JobArgs{PlanID: req.PlanID, Copy: copyMode}}
	// The code must be given (400), then the hub's own refusals of the
	// machine come (dotfilesHubRefused), and only then is the code verified
	// and its step claimed: a link the hub refuses anyway does not spend the
	// admin's code (C10 #16, as hosts apply and unapply), and a plan gets the
	// same refusal for the same machine state.
	if !hdlTOTPCodeGiven(w, r, req.TOTPCode, "totpCode") {
		// Its answer is out (400, or 403 for an API token), audited as the
		// re-check failing, as before.
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, nil), false, dotfilesTOTPFailed)
		return
	}
	if h.dotfilesHubRefused(w, r, machine, job) {
		return
	}
	if !h.checkTOTP(w, r, req.TOTPCode) {
		// Its answer is out (400, 401, 429); the attempt on the most
		// dangerous dotfiles action is traceable.
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, nil), false, dotfilesTOTPFailed)
		return
	}
	h.log.Printf("dotfiles: machine=%q op=%s plan=%s mode=%s", machine, job.Op, req.PlanID[:12], dotfilesModeOf(job))
	res, f := h.dotfilesRelay(machine, job)
	if f != nil {
		target := dotfilesLinkTarget(job, nil)
		if f.code == remote.CodeStopped {
			target = dotfilesLinkTarget(job, res.Dotfiles)
		}
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, target, false, f.msg)
		writeDotfilesFailure(w, machine, job, *f, res, func(d *remote.DotfilesResult) any { return dotfilesLinkOut(machine, job, d) })
		return
	}
	resp := dotfilesLinkOut(machine, job, res.Dotfiles)
	if n := resp.Counts.Failed; n > 0 {
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, res.Dotfiles), false, dotfilesEntriesFailed(n))
	} else {
		h.dotfilesAudit(r, machine, auditOpDotfilesLink, dotfilesLinkTarget(job, res.Dotfiles), true, "")
	}
	writeJSON(w, http.StatusOK, resp)
}

// dotfilesUnlink handles POST /api/v1/machines/{machine}/dotfiles/unlink.
// Body: {"dryRun": bool} (required). The child acts only on envmgr's own
// record, never forces and never skips restoring; copies are kept. A dry run
// writes nothing and is not audited.
func (h *apiHandlers) dotfilesUnlink(w http.ResponseWriter, r *http.Request) {
	machine, ok := dotfilesMachine(w, r)
	if !ok {
		return
	}
	var req dotfilesUnlinkRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.DryRun == nil {
		writeJSONError(w, http.StatusBadRequest, "dryRun is required")
		return
	}
	dryRun := *req.DryRun
	job := remote.Job{Op: remote.OpDotfilesUnlink, Args: remote.JobArgs{DryRun: dryRun}}
	h.log.Printf("dotfiles: machine=%q op=%s dryRun=%v", machine, job.Op, dryRun)
	res, f := h.dotfilesRelay(machine, job)
	if f != nil {
		if !dryRun {
			h.dotfilesAudit(r, machine, auditOpDotfilesUnlink, dotfilesUnlinkTarget(res.Dotfiles), false, f.msg)
		}
		writeDotfilesFailure(w, machine, job, *f, res, func(d *remote.DotfilesResult) any { return dotfilesUnlinkOut(machine, dryRun, d) })
		return
	}
	resp := dotfilesUnlinkOut(machine, dryRun, res.Dotfiles)
	if !dryRun {
		if n := resp.Counts.Failed; n > 0 {
			h.dotfilesAudit(r, machine, auditOpDotfilesUnlink, dotfilesUnlinkTarget(res.Dotfiles), false, dotfilesEntriesFailed(n))
		} else {
			h.dotfilesAudit(r, machine, auditOpDotfilesUnlink, dotfilesUnlinkTarget(res.Dotfiles), true, "")
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
