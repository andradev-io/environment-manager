package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

type profileSummary struct {
	Machine         string   `json:"machine"`
	Name            string   `json:"name"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
	Locked          bool     `json:"locked"`
}

type profilesResponse struct {
	Profiles []profileSummary `json:"profiles"`
}

func (h *apiHandlers) listProfiles(w http.ResponseWriter, r *http.Request) {
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		// A missing inventory.json is the normal empty state on a fresh hub.
		invMap = nil
	}
	var out []profileSummary
	for machine, inv := range invMap {
		for _, p := range inv.Profiles {
			ps := profileSummary{
				Machine:         machine,
				Name:            p.Name,
				HostsEntryCount: p.HostsEntryCount,
				RemoteWritten:   p.RemoteWritten,
				HasReferences:   p.HasReferences,
				Locked:          p.HasReferences,
			}
			if !p.HasReferences {
				ps.VarNames = p.VarNames
			} else {
				ps.VarNames = []string{}
			}
			out = append(out, ps)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Machine != out[j].Machine {
			return out[i].Machine < out[j].Machine
		}
		return out[i].Name < out[j].Name
	})
	if out == nil {
		out = []profileSummary{}
	}
	writeJSON(w, http.StatusOK, profilesResponse{Profiles: out})
}

type profileInstance struct {
	Machine         string   `json:"machine"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
	Locked          bool     `json:"locked"`
}

type profileDetailResponse struct {
	Name      string            `json:"name"`
	Instances []profileInstance `json:"instances"`
}

func (h *apiHandlers) getProfile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing profile name")
		return
	}
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		// A missing inventory.json is the normal empty state on a fresh hub.
		invMap = nil
	}
	var instances []profileInstance
	for machine, inv := range invMap {
		for _, p := range inv.Profiles {
			if p.Name != name {
				continue
			}
			pi := profileInstance{
				Machine:         machine,
				HostsEntryCount: p.HostsEntryCount,
				RemoteWritten:   p.RemoteWritten,
				HasReferences:   p.HasReferences,
				Locked:          p.HasReferences,
			}
			if !p.HasReferences {
				pi.VarNames = p.VarNames
			} else {
				pi.VarNames = []string{}
			}
			instances = append(instances, pi)
		}
	}
	if len(instances) == 0 {
		writeJSONError(w, http.StatusNotFound, "profile not found")
		return
	}
	sort.Slice(instances, func(i, j int) bool {
		return instances[i].Machine < instances[j].Machine
	})
	writeJSON(w, http.StatusOK, profileDetailResponse{Name: name, Instances: instances})
}

type revealRequest struct {
	Machine  string `json:"machine"`
	Variable string `json:"variable"`
	TOTPCode string `json:"totpCode"`
}

type revealResponse struct {
	Value string `json:"value"`
}

func (h *apiHandlers) revealProfile(w http.ResponseWriter, r *http.Request) {
	profileName := r.PathValue("name")
	if profileName == "" {
		writeJSONError(w, http.StatusBadRequest, "missing profile name")
		return
	}
	var req revealRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Machine == "" || req.Variable == "" || req.TOTPCode == "" {
		writeJSONError(w, http.StatusBadRequest, "machine, variable and totpCode are required")
		return
	}
	// Rate-limit TOTP verification on reveal, keyed by session id and client IP.
	sess := getSession(r)
	ip := clientIP(r)
	if retry := h.revealLimiter.check(sess.ID); retry > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSONError(w, http.StatusTooManyRequests, "invalid TOTP code")
		return
	}
	if retry := h.revealLimiter.check(ip); retry > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSONError(w, http.StatusTooManyRequests, "invalid TOTP code")
		return
	}
	creds, err := h.credsLoader()
	if err != nil {
		h.log.Printf("reveal: could not load admin creds: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	step, err := admin.VerifyCode(creds.TOTPSecret, req.TOTPCode)
	if err != nil {
		failReveal(h, sess, ip, w)
		return
	}
	// Atomically claim the step BEFORE any work, so two concurrent requests
	// carrying the same code cannot both pass (replay prevention).
	if !h.sessMgr.ClaimTOTPStep(sess.ID, step) {
		failReveal(h, sess, ip, w)
		return
	}
	// Check profile is not locked (has references) from inventory cache.
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	machInv, ok := invMap[req.Machine]
	if !ok {
		writeJSONError(w, http.StatusNotFound, "machine not found")
		return
	}
	found := false
	for _, p := range machInv.Profiles {
		if p.Name == profileName {
			found = true
			if p.HasReferences {
				writeJSONError(w, http.StatusBadRequest, "profile has secret references; values cannot be revealed")
				return
			}
			break
		}
	}
	if !found {
		writeJSONError(w, http.StatusNotFound, "profile not found")
		return
	}
	// Relay OpReveal to the child. This fetches the value fresh from the
	// child's store rather than trusting cached inventory.
	job := remote.Job{
		Op: remote.OpReveal,
		Args: remote.JobArgs{
			Profile: profileName,
			Var:     req.Variable,
		},
	}
	res, err := h.hub.Relay(context.Background(), req.Machine, job)
	if err != nil {
		revealAudit(h, req, profileName, "error", relayAuditMessage(err))
		switch {
		case err == remote.ErrAgentOffline:
			writeJSONError(w, http.StatusConflict, "agent is offline")
		case err == remote.ErrRelayTimeout:
			writeJSONError(w, http.StatusGatewayTimeout, "agent did not answer in time")
		default:
			writeJSONError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if !res.OK {
		revealAudit(h, req, profileName, "error", res.Error)
		if res.Code == remote.CodeSecretProfile {
			writeJSONError(w, http.StatusBadRequest, "profile has secret references; values cannot be revealed")
			return
		}
		if res.NotFound {
			writeJSONError(w, http.StatusNotFound, res.Error)
			return
		}
		writeJSONError(w, http.StatusBadRequest, res.Error)
		return
	}
	// A successful reveal resets the reveal TOTP failure counters.
	h.revealLimiter.success(sess.ID)
	h.revealLimiter.success(ip)
	w.Header().Set("Cache-Control", "no-store, no-cache")
	w.Header().Set("Pragma", "no-cache")
	revealAudit(h, req, profileName, "ok", "")
	writeJSON(w, http.StatusOK, revealResponse{Value: res.Value})
}

// revealAudit records one profiles.reveal audit line (names and result
// only — the revealed value itself is never audited).
func revealAudit(h *apiHandlers, req revealRequest, profileName, result, errText string) {
	e := auditEntry{Op: "profiles.reveal", Machine: req.Machine, Profile: profileName, Variable: req.Variable, Result: result}
	if errText != "" {
		e.Error = errText
	}
	h.record(e)
}
