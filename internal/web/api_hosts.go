package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Hosts write endpoints (phase C3). Every handler builds the same Job the
// `envmgr parent hosts` CLI builds and relays it through Hub.Relay; the
// child re-checks the hosts grant and its own guards. Apply/unapply change
// DNS resolution machine-wide, so they re-ask TOTP like reveal.

// checkTOTP is the shared TOTP re-check for dangerous panel actions (reveal,
// hosts apply/unapply, grant removal): rate-limited like reveal, verified
// with admin.VerifyCode and replay-protected by ClaimTOTPStep BEFORE any
// work. On failure the response is already written and it returns false.
func (h *apiHandlers) checkTOTP(w http.ResponseWriter, r *http.Request, code string) bool {
	if code == "" {
		writeJSONError(w, http.StatusBadRequest, "totpCode is required")
		return false
	}
	sess := getSession(r)
	ip := clientIP(r)
	if retry := h.revealLimiter.check(sess.ID); retry > 0 {
		writeJSONError(w, http.StatusTooManyRequests, revealFailureMessage)
		return false
	}
	if retry := h.revealLimiter.check(ip); retry > 0 {
		writeJSONError(w, http.StatusTooManyRequests, revealFailureMessage)
		return false
	}
	creds, err := h.credsLoader()
	if err != nil {
		h.log.Printf("totp re-check: could not load admin creds: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return false
	}
	step, err := admin.VerifyCode(creds.TOTPSecret, code)
	if err != nil {
		failReveal(h, sess, ip, w)
		return false
	}
	if !h.sessMgr.ClaimTOTPStep(sess.ID, step) {
		failReveal(h, sess, ip, w)
		return false
	}
	h.revealLimiter.success(sess.ID)
	h.revealLimiter.success(ip)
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
func (h *apiHandlers) relayWriteHosts(w http.ResponseWriter, machine string, job remote.Job) {
	res, err := h.hub.Relay(context.Background(), machine, job)
	if err != nil {
		h.mapRelayError(w, machine, job, err)
		return
	}
	if !res.OK {
		if res.Code == remote.CodeNotGranted {
			writeJSONError(w, http.StatusForbidden, res.Error)
			return
		}
		if res.NotFound {
			writeJSONError(w, http.StatusNotFound, res.Error)
			return
		}
		writeJSONError(w, http.StatusBadRequest, res.Error)
		return
	}
	writeJSON(w, http.StatusOK, hostsWriteResponse{OK: true, Hosts: res.Hosts})
}

// mapRelayError writes the HTTP response for a Relay error (mirrors
// relayWrite's mapping).
func (h *apiHandlers) mapRelayError(w http.ResponseWriter, machine string, job remote.Job, err error) {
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
		h.log.Printf("hosts relay: machine=%s op=%s error: %v", machine, job.Op, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
	}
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
// grant (hub and child) and, for the real write, a TOTP re-check.
func (h *apiHandlers) applyProfileHosts(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	name := r.PathValue("profile")
	if machine == "" || name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid machine or profile name")
		return
	}
	var req hostsDryRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.DryRun && !h.checkTOTP(w, r, req.TOTPCode) {
		return
	}
	// Hub-side fast rejection: a profile the inventory marks as holding
	// secret references is refused before relaying (the child refuses again).
	if h.writeRefused(w, machine, name) {
		return
	}
	job := remote.Job{Op: remote.OpHostsApplyProfile, Args: remote.JobArgs{Profile: name, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%s op=hosts.apply-profile profile=%q dryRun=%v", machine, name, req.DryRun)
	h.relayWriteHosts(w, machine, job)
}

// hostsUnapply handles POST /api/v1/machines/{machine}/hosts/apply (the
// unapply operation: it removes the applied profile's group). Body:
// {"totpCode": "...", "dryRun": false}. Takes no profile: the child removes
// whatever its hosts-applied state records.
func (h *apiHandlers) hostsUnapply(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if machine == "" {
		writeJSONError(w, http.StatusBadRequest, "missing machine")
		return
	}
	var req hostsDryRunRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !req.DryRun && !h.checkTOTP(w, r, req.TOTPCode) {
		return
	}
	job := remote.Job{Op: remote.OpHostsUnapply, Args: remote.JobArgs{DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%s op=hosts.unapply dryRun=%v", machine, req.DryRun)
	h.relayWriteHosts(w, machine, job)
}

// hostsAdd handles POST /api/v1/machines/{machine}/hosts.
// Body: {"ip": "...", "hostnames": ["..."], "group": "...", "dryRun": false}.
func (h *apiHandlers) hostsAdd(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	if machine == "" {
		writeJSONError(w, http.StatusBadRequest, "missing machine")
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
	// Validate with the same rules the job carries, so bad input answers 400
	// instead of surfacing later as a relay failure.
	if _, err := hosts.ParseIP(req.IP); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := hosts.NormalizeHostnames(req.Hostnames); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := hosts.CheckGroup(req.Group); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	job := remote.Job{Op: remote.OpHostsAdd, Args: remote.JobArgs{IP: req.IP, Hostnames: req.Hostnames, Group: req.Group, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%s op=hosts.add group=%q hostnames=%v dryRun=%v", machine, req.Group, req.Hostnames, req.DryRun)
	h.relayWriteHosts(w, machine, job)
}

// hostsRemove handles DELETE /api/v1/machines/{machine}/hosts/{hostname}.
// Body: {"group": "...", "dryRun": false}. Group "" removes the name from
// every user group.
func (h *apiHandlers) hostsRemove(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	hostname := r.PathValue("hostname")
	if machine == "" || hostname == "" {
		writeJSONError(w, http.StatusBadRequest, "missing machine or hostname")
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
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Group != "" && !hosts.ValidGroup(req.Group) {
		writeJSONError(w, http.StatusBadRequest, "invalid group name")
		return
	}
	job := remote.Job{Op: remote.OpHostsRemove, Args: remote.JobArgs{Hostnames: []string{hostname}, Group: req.Group, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%s op=hosts.remove hostname=%q group=%q dryRun=%v", machine, hostname, req.Group, req.DryRun)
	h.relayWriteHosts(w, machine, job)
}

// hostsSetGroup handles POST /api/v1/machines/{machine}/hosts/{group}/enabled.
// Body: {"enable": true, "dryRun": false}. A disabled group's entries stay
// in the child's managed block, commented out.
func (h *apiHandlers) hostsSetGroup(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	group := r.PathValue("group")
	if machine == "" || group == "" {
		writeJSONError(w, http.StatusBadRequest, "missing machine or group")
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
	if !hosts.ValidGroup(group) {
		writeJSONError(w, http.StatusBadRequest, "invalid group name")
		return
	}
	job := remote.Job{Op: remote.OpHostsGroup, Args: remote.JobArgs{Group: group, Enable: req.Enable, DryRun: req.DryRun}}
	h.log.Printf("hosts: machine=%s op=hosts.group group=%q enable=%v dryRun=%v", machine, group, *req.Enable, req.DryRun)
	h.relayWriteHosts(w, machine, job)
}
