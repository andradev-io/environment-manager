package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// API token REST endpoints (phase D2). Session+CSRF only: the route-scope
// table marks these routes never-for-tokens, so a bearer request can never
// create, list or revoke tokens (owner decision: no admin actions for tokens).

func registerTokenRest(api *http.ServeMux, h *apiHandlers) {
	api.HandleFunc("POST /api/v1/tokens", h.createToken)
	api.HandleFunc("GET /api/v1/tokens", h.listTokensRest)
	api.HandleFunc("DELETE /api/v1/tokens/{name}", h.revokeTokenRest)
}

// tokenInfoView is a token as the API serves it: no hash, no plaintext.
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
	if t.LastUsedAt != nil {
		v.LastUsedAt = t.LastUsedAt.Format(time3339)
	}
	return v
}

const time3339 = "2006-01-02T15:04:05Z07:00"

type createTokenRequest struct {
	Name    string   `json:"name"`
	Scopes  []string `json:"scopes"`
	Expires string   `json:"expires"`
}

type createTokenResponse struct {
	Token string        `json:"token"`
	Info  tokenInfoView `json:"info"`
}

type listTokensResponse struct {
	Tokens []tokenInfoView `json:"tokens"`
}

// createToken handles POST /api/v1/tokens {name, scopes, expires}. Expiry is
// required (30d/90d/365d or an ISO date); the plaintext is shown once and
// never stored or served again.
func (h *apiHandlers) createToken(w http.ResponseWriter, r *http.Request) {
	getSession(r) // programming guard: never reached without the session middleware
	var req createTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeJSONError(w, http.StatusBadRequest, "token name is required")
		return
	}
	if req.Expires == "" {
		writeJSONError(w, http.StatusBadRequest, "expires is required (30d, 90d, 365d or an ISO date); tokens never expire-less")
		return
	}
	expires, err := admin.ParseExpiry(req.Expires)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	plain, rec, err := admin.CreateToken(h.parentDir, req.Name, req.Scopes, expires)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
		if strings.Contains(err.Error(), "invalid scopes") || strings.Contains(err.Error(), "too many active tokens") {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		h.log.Printf("token create: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("token created name=%q prefix=%s scopes=%v", rec.Name, rec.Prefix, rec.Scopes)
	writeJSON(w, http.StatusCreated, createTokenResponse{Token: plain, Info: tokenView(rec)})
}

// listTokensRest handles GET /api/v1/tokens: active tokens, hash-free.
func (h *apiHandlers) listTokensRest(w http.ResponseWriter, r *http.Request) {
	getSession(r)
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

// revokeTokenRest handles DELETE /api/v1/tokens/{name}: immediate revocation.
func (h *apiHandlers) revokeTokenRest(w http.ResponseWriter, r *http.Request) {
	getSession(r)
	name := r.PathValue("name")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing token name")
		return
	}
	if err := admin.RevokeToken(h.parentDir, name); err != nil {
		if errors.Is(err, admin.ErrTokenNotFound) {
			writeJSONError(w, http.StatusNotFound, "unknown token")
			return
		}
		h.log.Printf("token revoke %s: %v", name, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("token revoked name=%q", name)
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}
