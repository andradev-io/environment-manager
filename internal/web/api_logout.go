package web

import "net/http"

// logout destroys the session server-side and clears both cookies. It requires
// a valid session (enforced by withSessionAndCSRF) and, being a POST, a valid
// CSRF token.
func (h *apiHandlers) logout(w http.ResponseWriter, r *http.Request) {
	sess := getSession(r)
	h.sessMgr.Destroy(sess.ID)
	clearSessionCookies(w)
	w.WriteHeader(http.StatusNoContent)
}
