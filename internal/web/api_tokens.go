package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// API token REST endpoints (phase D2). Session+CSRF only: the route-scope
// table marks these routes never-for-tokens, so a bearer request can never
// create, list or revoke tokens (owner decision: no admin actions for
// tokens), and every handler refuses a token request itself as well.
// Creating a token re-asks TOTP (D10); create and revoke are audited (D12).

func registerTokenRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/tokens", h.createToken)
	api.HandleFunc("GET /api/v1/tokens", h.listTokensRest)
	api.HandleFunc("DELETE /api/v1/tokens/{name}", h.revokeTokenRest)
}

// tokenInfoView is a token as the API serves it: no hash, no plaintext.
// LastUsedAt is left out until the token is first used.
type tokenInfoView struct {
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"createdAt"`
	ExpiresAt  string   `json:"expiresAt"`
	LastUsedAt string   `json:"lastUsedAt,omitempty"`
}

func tokenView(t admin.TokenRecord) tokenInfoView {
	v := tokenInfoView{
		Name: t.Name, Prefix: t.Prefix, Scopes: t.Scopes,
		CreatedAt: t.CreatedAt.Format(time3339),
		ExpiresAt: t.ExpiresAt.Format(time3339),
	}
	if v.Scopes == nil {
		v.Scopes = []string{}
	}
	if t.LastUsedAt != nil {
		v.LastUsedAt = t.LastUsedAt.Format(time3339)
	}
	return v
}

const time3339 = "2006-01-02T15:04:05Z07:00"

// createTokenRequest is the body of POST /api/v1/tokens. TOTP is the admin's
// current code, re-checked like reveal (D10).
type createTokenRequest struct {
	Name    string   `json:"name"`
	Scopes  []string `json:"scopes"`
	Expires string   `json:"expires"`
	TOTP    string   `json:"totp"`
}

type createTokenResponse struct {
	Token string        `json:"token"`
	Info  tokenInfoView `json:"info"`
}

type listTokensResponse struct {
	Tokens []tokenInfoView `json:"tokens"`
}

// hdlTokenCreateError maps an admin.CreateToken error onto the HTTP answer:
// the invalid-input sentinels answer 400 and a duplicate or a full token
// list 409, both with the error's own text (the admin package keeps it free
// of paths, hashes and tokens); anything else is a server fault whose text
// stays in the hub log (logged reports whether the caller must log it).
func hdlTokenCreateError(err error) (status int, msg string, logged bool) {
	switch {
	case errors.Is(err, admin.ErrInvalidTokenName), errors.Is(err, admin.ErrInvalidScopes), errors.Is(err, admin.ErrInvalidExpiry):
		return http.StatusBadRequest, hdlAuditText(err.Error()), false
	case errors.Is(err, admin.ErrTokenExists), errors.Is(err, admin.ErrTooManyTokens):
		return http.StatusConflict, hdlAuditText(err.Error()), false
	default:
		return http.StatusInternalServerError, "internal error", true
	}
}

// createToken handles POST /api/v1/tokens {name, scopes, expires, totp}.
// Expiry is required (D9: 1d to 366d, or an ISO date valid through that UTC
// day, at most 366 days ahead). The input is checked
// before the TOTP re-check, so a typo never burns the admin's TOTP step;
// the plaintext is shown once and never stored or served again.
func (h *apiHandlers) createToken(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	var req createTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := admin.ValidateTokenName(req.Name); err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAuditText(err.Error()))
		return
	}
	if len(req.Scopes) == 0 {
		writeJSONError(w, http.StatusBadRequest, "at least one scope is required")
		return
	}
	// Checked before the TOTP re-check, like every other field, so a typo
	// in a scope never uses up the admin's TOTP step.
	if !admin.ValidTokenScopes(req.Scopes) {
		writeJSONError(w, http.StatusBadRequest, "invalid scopes: use read, profiles:write, hosts:write, dotfiles:write, packages:request or webhooks:admin")
		return
	}
	if req.Expires == "" {
		writeJSONError(w, http.StatusBadRequest, "expires is required: a day count from 1d to 366d, or a date YYYY-MM-DD (valid through that day, UTC); tokens always expire")
		return
	}
	expires, err := admin.ParseExpiry(req.Expires)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, hdlAuditText(err.Error()))
		return
	}
	if !time.Now().Before(expires) {
		writeJSONError(w, http.StatusBadRequest, "invalid expiry: the date has already passed")
		return
	}
	if !h.hdlTOTPGate(w, r, req.TOTP, "totp") {
		return
	}
	ae := &auditEntry{Op: "tokens.create", Target: req.Name}
	plain, rec, err := admin.CreateToken(h.parentDir, req.Name, req.Scopes, expires)
	if err != nil {
		status, msg, logged := hdlTokenCreateError(err)
		if logged {
			h.log.Printf("token create %q: %v", req.Name, err)
		}
		h.hdlAuditResult(r, ae, false, msg)
		writeJSONError(w, status, msg)
		return
	}
	h.log.Printf("token created name=%q prefix=%s scopes=%v", rec.Name, rec.Prefix, rec.Scopes)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusCreated, createTokenResponse{Token: plain, Info: tokenView(rec)})
}

// listTokensRest handles GET /api/v1/tokens: active tokens, hash-free.
func (h *apiHandlers) listTokensRest(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	list, err := admin.ListTokens(h.parentDir)
	if err != nil {
		h.log.Printf("token list: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]tokenInfoView, 0, len(list))
	for _, t := range list {
		out = append(out, tokenView(t))
	}
	writeJSON(w, http.StatusOK, listTokensResponse{Tokens: out})
}

// revokeTokenRest handles DELETE /api/v1/tokens/{name}: immediate
// revocation. The name is checked with the token-name rule first, so an
// invalid one answers 400 and never reaches the store, a log line or the
// audit log.
func (h *apiHandlers) revokeTokenRest(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := admin.ValidateTokenName(name); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid token name")
		return
	}
	ae := &auditEntry{Op: "tokens.revoke", Target: name}
	if err := admin.RevokeToken(h.parentDir, name); err != nil {
		if errors.Is(err, admin.ErrTokenNotFound) {
			h.hdlAuditResult(r, ae, false, "token not found")
			writeJSONError(w, http.StatusNotFound, "unknown token")
			return
		}
		h.log.Printf("token revoke %q: %v", name, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("token revoked name=%q", name)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}
