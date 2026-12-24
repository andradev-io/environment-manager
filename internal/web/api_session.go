package web

import "net/http"

// sessionResponse is the answer of GET /api/v1/session. It holds no CSRF
// token: the panel reads the envmgr_csrf cookie the login set.
type sessionResponse struct {
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username"`
}

// sessionProbe answers GET /api/v1/session, which the panel calls once when
// it loads to learn whether the browser still holds a valid session, so a
// reload, a new tab or a bookmark does not ask for a new login (and spend a
// TOTP step) while the session lives.
//
// withSessionAndCSRF in front of it does the work: a missing, unknown,
// expired or idle-timed-out session never gets here and is answered 401
// "unauthenticated", and a valid one is touched (its idle timer restarts) as
// by any other authenticated read. A token never gets here either: the route
// is never-for-tokens in apiRouteRules, so withAuth answers 403. The answer
// is never stored by a browser or a proxy (no-store), and like every read it
// writes no audit line.
//
// The answer names the session's username (phase G), so the panel's header
// shows it after a reload.
func (h *apiHandlers) sessionProbe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, sessionResponse{Authenticated: true, Username: sessionUser(r)})
}
