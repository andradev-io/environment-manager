package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Hosts write endpoints (phase C3). Every handler builds the same Job the
// `envmgr parent hosts` CLI builds and relays it through Hub.Relay; the
// child re-checks the hosts grant and its own guards. Apply/unapply change
// DNS resolution machine-wide, so they re-ask TOTP like reveal and are
// session-only (D11). Every real write is audited (D12); dry runs change
// nothing and are not.

// hdlNotForTokens is the answer an API-token request gets on a session-only
// action (D11).
const hdlNotForTokens = "not available to API tokens"

// hdlSessionOf returns the admin session behind r, or nil for an API-token
// request. The token check comes first, so getSession is never asked on the
// token path.
func hdlSessionOf(r *http.Request) *admin.Session {
	if getToken(r) != nil {
		return nil
	}
	if s := getSession(r); s != nil && s.ID != "" {
		return s
	}
	return nil
}

// hdlSessionOnly answers 403 {"error":"not available to API tokens"} for a
// request without an admin session and reports whether r may go on. The
// route-scope table already keeps tokens off these routes; this is the
// handler's own guard (defence in depth).
func hdlSessionOnly(w http.ResponseWriter, r *http.Request) bool {
	if hdlSessionOf(r) != nil {
		return true
	}
	writeJSONError(w, http.StatusForbidden, hdlNotForTokens)
	return false
}

// hdlTOTPCodeGiven is the part of the TOTP re-check that verifies nothing: a
// request without an admin session (an API token) is refused with 403, and
// one without a code with 400 "<field> is required". It reports whether r
// may go on. The hosts and grant handlers run it before their cheap hub-side
// refusals, which come before the code is verified (hdlTOTPGate).
func hdlTOTPCodeGiven(w http.ResponseWriter, r *http.Request, code, field string) bool {
	if hdlSessionOf(r) == nil {
		writeJSONError(w, http.StatusForbidden, hdlNotForTokens)
		return false
	}
	if code == "" {
		writeJSONError(w, http.StatusBadRequest, field+" is required")
		return false
	}
	return true
}

// totpNow is the clock TOTP codes are verified against, at login and in
// every re-check (hdlTOTPGate). Tests move it ahead to verify a code of a
// later step without waiting: the admin account accepts each step once.
var totpNow = time.Now

// hdlTOTPGate is the TOTP re-check behind every dangerous session action
// (reveal, hosts apply/unapply, grant removal, token create): session-only,
// rate-limited per session and client IP, verified with admin.VerifyCodeAt
// and replay-protected by ClaimTOTPStep BEFORE any work: a step already
// accepted for the admin account, by a login or a re-check in any session,
// is refused like a wrong code (401). field names the body field in the
// "is required" answer. On failure the response is already written and it
// returns false.
//
// A request without a session (an API token) is refused before the limiter
// is consulted or charged: a token can never lock the admin out of these
// actions, and its attempts never count as TOTP failures (D11).
func (h *apiHandlers) hdlTOTPGate(w http.ResponseWriter, r *http.Request, code, field string) bool {
	if !hdlTOTPCodeGiven(w, r, code, field) {
		return false
	}
	sess := hdlSessionOf(r)
	ip := clientIP(r)
	if retry := max(h.revealLimiter.check(sess.ID), h.revealLimiter.check(ip)); retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeJSONError(w, http.StatusTooManyRequests, revealFailureMessage)
		return false
	}
	creds, err := h.credsLoader()
	if err != nil {
		h.log.Printf("totp re-check: could not load admin creds: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return false
	}
	step, err := admin.VerifyCodeAt(creds.TOTPSecret, code, totpNow())
	if err != nil || !h.sessMgr.ClaimTOTPStep(sess.ID, step) {
		failReveal(h, sess, ip, w)
		return false
	}
	h.revealLimiter.success(sess.ID)
	h.revealLimiter.success(ip)
	return true
}

// checkTOTP is the TOTP re-check of the hosts and grant endpoints, whose
// bodies carry the code as "totpCode" (see hdlTOTPGate).
func (h *apiHandlers) checkTOTP(w http.ResponseWriter, r *http.Request, code string) bool {
	return h.hdlTOTPGate(w, r, code, "totpCode")
}

// hdlHostsChecks runs the hub's checks of a hosts apply or unapply before
// it is relayed, for the dry run and the real write alike, and reports
// whether the request may go on. For the real write the code must be given
// first (400). Then come the hub's own refusals of the machine (an unknown
// machine 404, no hosts grant 403, a read-only machine 403, an offline one
// 409) and, for an apply, a profile the cached inventory marks as holding
// secret references (400; writeRefused), answered and audited (as ae) like
// the relay's; the relay checks the machine again. Only then is the real
// write's code verified and its step claimed (hdlTOTPGate). So a request
// the hub refuses anyway does not spend the admin's code, and a dry run and
// the real write get the same refusal for the same machine state. A wrong
// code is refused (401, 429) and not audited.
func (h *apiHandlers) hdlHostsChecks(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry, code string) bool {
	if !job.Args.DryRun && !hdlTOTPCodeGiven(w, r, code, "totpCode") {
		return false
	}
	refused := false
	if job.Op == remote.OpHostsApplyProfile {
		refused = h.writeRefused(w, r, machine, job.Args.Profile, ae)
	} else {
		refused = h.hdlHubRefused(w, r, machine, job, ae)
	}
	if refused {
		return false
	}
	return job.Args.DryRun || h.checkTOTP(w, r, code)
}

// hdlHubRefused answers, and audits as ae, the refusal Hub.Relay would give
// job from the hub's own record of machine (hdlHubRefusal), and reports
// whether it refused. A failure to read the hub's state is a 500.
func (h *apiHandlers) hdlHubRefused(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) bool {
	out, err := h.hdlHubRefusal(machine, job)
	if err != nil {
		// The error text can name a file of the hub's state: it stays out
		// of the log, like every path.
		h.log.Printf("hosts: machine=%q op=%s: the hub's state could not be read", machine, job.Op)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	if out == nil {
		return false
	}
	h.hdlAuditResult(r, ae, false, out.Audit)
	writeJSONError(w, out.Status, out.Message)
	return true
}

// hdlCriticalNameRefusal is the hub's answer to a hosts add of a name the
// system relies on (hosts.IsCritical): the child refuses it in the same words
// (critical names are never set from a parent; there is no --force over the
// network).
func hdlCriticalNameRefusal(name string) string {
	return fmt.Sprintf("refusing to shadow the critical name %q: critical names (localhost, broadcasthost, ip6-*) cannot be set from a parent", name)
}

// hdlUserGroup answers 400 unless g names a user group of the managed block:
// "invalid group name" for a name no group can have, and hosts.CheckGroup's
// text for a profile group ("profile:<name>"), which only hosts apply and
// unapply (session-only, TOTP) may change. It reports whether r may go on.
// These answers are not audited and nothing is relayed.
func hdlUserGroup(w http.ResponseWriter, g string) bool {
	if !hosts.ValidGroup(g) {
		writeJSONError(w, http.StatusBadRequest, "invalid group name")
		return false
	}
	if _, err := hosts.CheckGroup(g); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return false
	}
	return true
}

// hostsWriteResponse carries the child's HostsResult (path, changed, diff,
// backup, warning, applied). A hosts diff comes from the child's own file;
// it never includes profile variable values.
type hostsWriteResponse struct {
	OK    bool                `json:"ok"`
	Hosts *remote.HostsResult `json:"hosts,omitempty"`
}

// relayWriteHosts relays a hosts job and maps relay/child failures onto HTTP
// responses like relayWrite, but returns the child's HostsResult on success.
// The outcome is audited as the request's caller when ae is not nil.
func (h *apiHandlers) relayWriteHosts(w http.ResponseWriter, r *http.Request, machine string, job remote.Job, ae *auditEntry) {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		out := h.hdlRelayErr(machine, job, err)
		h.hdlAuditResult(r, ae, false, out.Audit)
		writeJSONError(w, out.Status, out.Message)
		return
	}
	if !res.OK {
		out := hdlChildRefusal(res)
		h.hdlAuditResult(r, ae, false, out.Audit)
		writeJSONError(w, out.Status, out.Message)
		return
	}
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, hostsWriteResponse{OK: true, Hosts: res.Hosts})
}

// hdlAuditUnlessDry returns e, or nil for a dry run (nothing changes, so
// nothing is audited).
func hdlAuditUnlessDry(dryRun bool, e auditEntry) *auditEntry {
	if dryRun {
		return nil
	}
	return &e
}

// hostsDryRunRequest is the body of the hosts mutation endpoints that support
// a dry run (a dry run returns the child's diff without writing; it still
// requires session+CSRF, and apply/unapply still re-ask TOTP only for the
// real write).
type hostsDryRunRequest struct {
	TOTPCode string `json:"totpCode"`
	DryRun   bool   `json:"dryRun"`
}

// applyProfileHosts handles POST /api/v1/machines/{machine}/profiles/{profile}/apply.
// Body: {"totpCode": "...", "dryRun": false}. The child applies the hosts
// entries of ITS OWN profile; only the name travels. Requires the hosts
// grant (hub and child), an admin session (D11) and, for the real write, a
// TOTP re-check (hdlHostsChecks: every refusal the hub can tell, including
// an offline machine and a profile the inventory marks as holding secret
// references, comes before the code is spent).
func (h *apiHandlers) applyProfileHosts(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	name := r.PathValue("profile")
	if !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid profile name")
		return
	}
	var req hostsDryRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ae := hdlAuditUnlessDry(req.DryRun, auditEntry{Machine: machine, Op: "hosts.apply-profile", Profile: name})
	job := remote.Job{Op: remote.OpHostsApplyProfile, Args: remote.JobArgs{Profile: name, DryRun: req.DryRun}}
	// Hub-side fast rejection, before the code is spent: a profile the
	// inventory marks as holding secret references is refused before
	// relaying (the child refuses again).
	if !h.hdlHostsChecks(w, r, machine, job, ae, req.TOTPCode) {
		return
	}
	h.log.Printf("hosts: machine=%q op=hosts.apply-profile profile=%q dryRun=%v", machine, name, req.DryRun)
	h.relayWriteHosts(w, r, machine, job, ae)
}

// hostsUnapply handles POST /api/v1/machines/{machine}/hosts/apply (the
// unapply operation: it removes the applied profile's group). Body:
// {"totpCode": "...", "dryRun": false}. Takes no profile: the child removes
// whatever its hosts-applied state records. Session-only (D11); the real
// write re-asks TOTP like apply (hdlHostsChecks).
func (h *apiHandlers) hostsUnapply(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	var req hostsDryRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ae := hdlAuditUnlessDry(req.DryRun, auditEntry{Machine: machine, Op: "hosts.unapply"})
	job := remote.Job{Op: remote.OpHostsUnapply, Args: remote.JobArgs{DryRun: req.DryRun}}
	if !h.hdlHostsChecks(w, r, machine, job, ae, req.TOTPCode) {
		return
	}
	h.log.Printf("hosts: machine=%q op=hosts.unapply dryRun=%v", machine, req.DryRun)
	h.relayWriteHosts(w, r, machine, job, ae)
}

// hostsAdd handles POST /api/v1/machines/{machine}/hosts.
// Body: {"ip": "...", "hostnames": ["..."], "group": "...", "dryRun": false}.
// The audit entry names the group and the hostnames; the IP stays out of it
// like every other value.
func (h *apiHandlers) hostsAdd(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	var req struct {
		IP        string   `json:"ip"`
		Hostnames []string `json:"hostnames"`
		Group     string   `json:"group"`
		DryRun    bool     `json:"dryRun"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// Validate with the rules the child applies, in its order, so input the
	// child always refuses answers 400 here instead of surfacing later as a
	// relay failure. These 400 answers are not audited, so their text gets
	// the answer bound (hdlAnswerText), not the audit bound.
	if _, err := hosts.ParseIP(req.IP); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	names, err := hosts.NormalizeHostnames(req.Hostnames)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	group, err := hosts.CheckGroup(req.Group)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	for _, n := range names {
		if hosts.IsCritical(n) {
			writeJSONError(w, http.StatusBadRequest, hdlAnswerText(hdlCriticalNameRefusal(n)))
			return
		}
	}
	job := remote.Job{Op: remote.OpHostsAdd, Args: remote.JobArgs{IP: req.IP, Hostnames: req.Hostnames, Group: req.Group, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%q op=hosts.add group=%q hostnames=%v dryRun=%v", machine, group, names, req.DryRun)
	ae := hdlAuditUnlessDry(req.DryRun, auditEntry{Machine: machine, Op: "hosts.add", Group: group, Target: strings.Join(names, ",")})
	h.relayWriteHosts(w, r, machine, job, ae)
}

// hostsRemove handles DELETE /api/v1/machines/{machine}/hosts/{hostname}.
// Body: {"group": "...", "dryRun": false}. Group "" removes the name from
// every user group; a profile group is refused (400, hdlUserGroup), as the
// child refuses it.
func (h *apiHandlers) hostsRemove(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	hostname := r.PathValue("hostname")
	if hostname == "" {
		writeJSONError(w, http.StatusBadRequest, "missing hostname")
		return
	}
	var req struct {
		Group  string `json:"group"`
		DryRun bool   `json:"dryRun"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if _, err := hosts.ValidHostname(hostname); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
		return
	}
	if req.Group != "" && !hdlUserGroup(w, req.Group) {
		return
	}
	job := remote.Job{Op: remote.OpHostsRemove, Args: remote.JobArgs{Hostnames: []string{hostname}, Group: req.Group, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%q op=hosts.remove hostname=%q group=%q dryRun=%v", machine, hostname, req.Group, req.DryRun)
	ae := hdlAuditUnlessDry(req.DryRun, auditEntry{Machine: machine, Op: "hosts.remove", Group: req.Group, Target: hostname})
	h.relayWriteHosts(w, r, machine, job, ae)
}

// hostsSetGroup handles POST /api/v1/machines/{machine}/hosts/{group}/enabled.
// Body: {"enable": true, "dryRun": false}. A disabled group's entries stay
// in the child's managed block, commented out. A profile group
// ("profile:<name>") is refused with 400 before anything is relayed
// (hdlUserGroup): switching it off or on has the effect of hosts unapply or
// apply, which are session-only and re-ask TOTP, and this route needs
// neither.
func (h *apiHandlers) hostsSetGroup(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if !hdlValidMachine(w, machine) {
		return
	}
	group := r.PathValue("group")
	if group == "" {
		writeJSONError(w, http.StatusBadRequest, "missing group")
		return
	}
	var req struct {
		Enable *bool `json:"enable"`
		DryRun bool  `json:"dryRun"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Enable == nil {
		writeJSONError(w, http.StatusBadRequest, "enable is required")
		return
	}
	if !hdlUserGroup(w, group) {
		return
	}
	job := remote.Job{Op: remote.OpHostsGroup, Args: remote.JobArgs{Group: group, Enable: req.Enable, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%q op=hosts.group group=%q enable=%v dryRun=%v", machine, group, *req.Enable, req.DryRun)
	op := "hosts.group.disable"
	if *req.Enable {
		op = "hosts.group.enable"
	}
	h.relayWriteHosts(w, r, machine, job, hdlAuditUnlessDry(req.DryRun, auditEntry{Machine: machine, Op: op, Group: group}))
}
