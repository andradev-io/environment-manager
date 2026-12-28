package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Invites from the panel: what `envmgr parent invite`, `invites` and `cancel`
// do. Session+CSRF only (scopeNever), and creating one re-asks TOTP. The join
// code is answered once, and is never stored, logged or audited; the address
// in it is the hub's own (`parent serve --addr-public`), never the request's.
// An invite only makes a new machine: a name that is enrolled is refused, so
// no grant reaches a machine that already exists.

func registerInvitesRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("GET /api/v1/invites", h.listInvites)
	api.HandleFunc("POST /api/v1/invites", h.createInvite)
	api.HandleFunc("DELETE /api/v1/invites/{name}", h.cancelInvite)
}

const (
	// minInviteTTL and maxInviteTTL bound how long a code from the panel works.
	minInviteTTL = time.Minute
	maxInviteTTL = 24 * time.Hour
	// maxPanelInvites is how many unused invites the panel lets exist.
	maxPanelInvites = 20
)

const (
	inviteTextName    = "invalid machine name (1-64 letters, digits, '_', '-' or '.', starting with a letter or digit)"
	inviteTextRole    = "role must be rw or ro"
	inviteTextCaps    = "caps may only hold inventory and hosts"
	inviteTextExpires = "expires must be between 1m and 24h, for example 15m or 1h"
	inviteTextTaken   = "a machine with this name is already enrolled; revoke it first or use another name"
	inviteTextPending = "an unused invite with this name already exists; cancel it first"
)

var inviteTextFull = fmt.Sprintf("at most %d unused invites can exist; cancel one or wait until one expires", maxPanelInvites)

// inviteView is an unused invite as the API serves it: never its code or the
// hash of its secret.
type inviteView struct {
	Name      string   `json:"name"`
	Role      string   `json:"role"`
	Caps      []string `json:"caps"`
	CreatedAt string   `json:"createdAt"`
	ExpiresAt string   `json:"expiresAt"`
}

func viewInvite(i remote.Invite) inviteView {
	caps := i.Caps
	if caps == nil {
		caps = []string{}
	}
	return inviteView{Name: i.Name, Role: string(i.Role), Caps: caps,
		CreatedAt: i.CreatedAt.Format(time3339), ExpiresAt: i.ExpiresAt.Format(time3339)}
}

// listInvitesResponse also says where new invites send a machine. Address is
// empty when the hub has none a machine could dial, and AddressError then
// says what to do; Loopback marks one only the hub's own machine can reach.
type listInvitesResponse struct {
	Invites      []inviteView `json:"invites"`
	Address      string       `json:"address"`
	AddressError string       `json:"addressError,omitempty"`
	Loopback     bool         `json:"loopback"`
}

// createInviteRequest is the body of POST /api/v1/invites. TOTP is the
// admin's current code, re-checked as for a token.
type createInviteRequest struct {
	Name    string   `json:"name"`
	Role    string   `json:"role"`
	Caps    []string `json:"caps"`
	Expires string   `json:"expires"`
	TOTP    string   `json:"totp"`
}

type createInviteResponse struct {
	Code   string     `json:"code"`
	Invite inviteView `json:"invite"`
}

// listInvites handles GET /api/v1/invites: the unused, unexpired invites.
func (h *apiHandlers) listInvites(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	list, err := remote.NewHubState(h.parentDir).Invites()
	if err != nil {
		h.log.Printf("invite list: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := listInvitesResponse{Invites: make([]inviteView, 0, len(list))}
	for _, i := range list {
		out.Invites = append(out.Invites, viewInvite(i))
	}
	if out.Address, err = h.hub.InviteAddr(); err != nil {
		out.AddressError = err.Error()
	}
	out.Loopback = remote.IsLoopbackAddr(out.Address)
	writeJSON(w, http.StatusOK, out)
}

// parse checks the request's fields and returns the invite they ask for, or
// the text of the first field that is wrong.
func (req *createInviteRequest) parse() (role remote.Role, caps []string, ttl time.Duration, problem string) {
	req.Name = strings.TrimSpace(req.Name)
	if !profile.ValidName(req.Name) {
		return "", nil, 0, inviteTextName
	}
	role = remote.Role(req.Role)
	if !role.Valid() {
		return "", nil, 0, inviteTextRole
	}
	if !remote.ValidCaps(req.Caps) {
		return "", nil, 0, inviteTextCaps
	}
	caps = slices.Compact(slices.Sorted(slices.Values(req.Caps)))
	ttl, err := time.ParseDuration(req.Expires)
	if err != nil || ttl < minInviteTTL || ttl > maxInviteTTL {
		return "", nil, 0, inviteTextExpires
	}
	return role, caps, ttl, ""
}

// inviteRefusal is the hub's reason not to make an invite for name now, ""
// when there is none.
func inviteRefusal(st *remote.HubState, name string) (string, error) {
	agents, err := st.Agents()
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(agents, func(a remote.AgentRecord) bool { return a.Name == name }) {
		return inviteTextTaken, nil
	}
	invites, err := st.Invites()
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(invites, func(i remote.Invite) bool { return i.Name == name }) {
		return inviteTextPending, nil
	}
	if len(invites) >= maxPanelInvites {
		return inviteTextFull, nil
	}
	return "", nil
}

// createInvite handles POST /api/v1/invites {name, role, caps, expires,
// totp}. Everything the hub can refuse on its own comes before the code is
// verified, so a typo or a taken name never uses up the admin's TOTP step.
func (h *apiHandlers) createInvite(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	var req createInviteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	role, caps, ttl, problem := req.parse()
	if problem != "" {
		writeJSONError(w, http.StatusBadRequest, problem)
		return
	}
	if !hdlTOTPCodeGiven(w, r, req.TOTP, "totp") {
		return
	}
	ae := &auditEntry{Op: "invites.create", Target: req.Name, Role: string(role), Grants: caps}
	refuse := func(status int, msg string) {
		h.hdlAuditResult(r, ae, false, msg)
		writeJSONError(w, status, msg)
	}
	fail := func(err error) {
		h.log.Printf("invite create %q: %v", req.Name, err)
		refuse(http.StatusInternalServerError, "internal error")
	}
	if _, err := h.hub.InviteAddr(); err != nil {
		refuse(http.StatusConflict, err.Error())
		return
	}
	if refusal, err := inviteRefusal(remote.NewHubState(h.parentDir), req.Name); err != nil {
		fail(err)
		return
	} else if refusal != "" {
		refuse(http.StatusConflict, refusal)
		return
	}
	if !h.hdlTOTPGate(w, r, req.TOTP, "totp") {
		return
	}
	code, inv, err := h.hub.CreateJoinCode(req.Name, role, ttl, caps...)
	switch {
	case errors.Is(err, remote.ErrNameTaken):
		refuse(http.StatusConflict, inviteTextTaken)
		return
	case errors.Is(err, remote.ErrInvitePending):
		refuse(http.StatusConflict, inviteTextPending)
		return
	case err != nil:
		fail(err)
		return
	}
	h.log.Printf("invite created name=%q role=%s caps=%v expires=%s", inv.Name, inv.Role, inv.Caps, inv.ExpiresAt.Format(time3339))
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusCreated, createInviteResponse{Code: code, Invite: viewInvite(inv)})
}

// cancelInvite handles DELETE /api/v1/invites/{name}: the code stops working
// at once. It only narrows, so it asks for no TOTP code.
func (h *apiHandlers) cancelInvite(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name := r.PathValue("name")
	if !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, inviteTextName)
		return
	}
	ae := &auditEntry{Op: "invites.cancel", Target: name}
	err := remote.NewHubState(h.parentDir).CancelInvite(name)
	if errors.Is(err, remote.ErrInviteNotFound) {
		h.hdlAuditResult(r, ae, false, "invite not found")
		writeJSONError(w, http.StatusNotFound, "this invite was already used, cancelled or has expired")
		return
	}
	if err != nil {
		h.log.Printf("invite cancel %q: %v", name, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("invite cancelled name=%q", name)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}
