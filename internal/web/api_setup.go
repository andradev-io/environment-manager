package web

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

// First-run admin setup routes (phase G, G4, section 15.4). They live on the
// setup mux behind the setup gate (setup_gate.go), outside withAuth and
// apiRouteRules: no token, no login session and no idempotency key reaches
// them. Every answer is no-store. The setup code, the password, the TOTP
// secret and the recovery codes never reach a log, the audit log, a webhook
// or an error text: every error here is a fixed text.

// eventAdminCreated is the webhook event a successful first-run setup emits
// (phase G, G4, section 15.9): payload keys event, ts, user and ip.
const eventAdminCreated = "admin.created"

// The setup cookies (decision G4-15): the session id, HttpOnly and sent only
// to the setup routes; the CSRF token, readable by the page.
const (
	setupCookieName     = "envmgr_setup"
	setupCSRFCookieName = "envmgr_setup_csrf"
	setupCookiePath     = "/api/v1/setup"
)

// Fixed texts and codes of the setup routes.
const (
	setupSessionText  = "this setup session ended; enter the setup code again"
	setupStageText    = "this setup step is not available now"
	setupLockedText   = "too many wrong setup codes; try again later, or create the admin with envmgr parent admin init on the hub's machine"
	setupExpiredText  = "the setup code expired; restart envmgr parent serve to get a new one, or create the admin with envmgr parent admin init"
	setupDisabledText = "the setup code was disabled after too many wrong attempts; restart envmgr parent serve to get a new one, or create the admin with envmgr parent admin init"
	setupOffText      = "the setup page is turned off on this hub; create the admin with envmgr parent admin init"
	setupBusyText     = "another setup step is running; try again shortly"
	setupExistsText   = "an admin already exists; sign in instead"
	setupCredsBusy    = "the admin credentials are being written by another envmgr; try again"
	setupSavedText    = "confirm that you saved the recovery codes"
	setupRequiredText = "admin setup required"
)

// setupLoginSession makes the login session of a finished setup, bound to
// the new admin id and claiming the TOTP step of the verify stage. A
// variable only so a test can make it fail after the publish.
var setupLoginSession = func(sm *admin.SessionManager, user, adminID string, step int64) (*admin.Session, error) {
	return sm.CreateWithTOTPStepFor(user, adminID, step)
}

// setupCreateCreds writes the first admin (admin.CreateCreds); a variable
// only so a test can make it answer each of its errors.
var setupCreateCreds = admin.CreateCreds

// registerSetupRest registers the first-run setup routes of section 15.4 on
// the setup mux (GET /api/v1/setup, POST start, account, verify, codes,
// finish, cancel and GET totp), outside withAuth and apiRouteRules. With a
// nil setup the gate never reaches them (every setup path answers 404).
func registerSetupRest(rr setupRouteRegistrar, h *apiHandlers) {
	rr.HandleFunc("GET /api/v1/setup", h.setupState)
	rr.HandleFunc("POST /api/v1/setup/start", h.setupStart)
	rr.HandleFunc("POST /api/v1/setup/account", h.setupAccount)
	rr.HandleFunc("GET /api/v1/setup/totp", h.setupTOTP)
	rr.HandleFunc("POST /api/v1/setup/verify", h.setupVerify)
	rr.HandleFunc("POST /api/v1/setup/codes", h.setupCodes)
	rr.HandleFunc("POST /api/v1/setup/finish", h.setupFinish)
	rr.HandleFunc("POST /api/v1/setup/cancel", h.setupCancel)
	_ = setupEvent()
}

// setupEvent names the event a finished setup emits.
func setupEvent() string { return eventAdminCreated }

// --- answers ---

type setupStateResponse struct {
	State     string `json:"state"`
	Stage     string `json:"stage,omitempty"`
	Username  string `json:"username,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Loopback  *bool  `json:"loopback,omitempty"`
}

type setupStartResponse struct {
	Stage            string `json:"stage"`
	CSRFToken        string `json:"csrfToken"`
	SessionExpiresAt string `json:"sessionExpiresAt"`
}

type setupQR struct {
	Size int      `json:"size"`
	Rows []string `json:"rows"`
}

type setupTOTPResponse struct {
	Stage      string  `json:"stage"`
	Username   string  `json:"username"`
	TOTPSecret string  `json:"totpSecret"`
	OTPAuthURI string  `json:"otpauthURI"`
	QR         setupQR `json:"qr"`
}

type setupCodesResponse struct {
	Stage         string   `json:"stage"`
	RecoveryCodes []string `json:"recoveryCodes"`
}

type setupFinishResponse struct {
	Username       string `json:"username"`
	CSRFToken      string `json:"csrfToken,omitempty"`
	SignInRequired bool   `json:"signInRequired,omitempty"`
}

type setupStageResponse struct {
	Stage string `json:"stage"`
}

// --- requests ---

type setupStartRequest struct {
	Code string `json:"code"`
}

type setupAccountRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type setupVerifyRequest struct {
	TOTPCode string `json:"totpCode"`
}

type setupFinishRequest struct {
	SavedRecoveryCodes bool `json:"savedRecoveryCodes"`
}

// --- routes ---

// setupState is GET /api/v1/setup: the state, and the stage of the caller's
// own live session. It refreshes that session's idle timer.
func (h *apiHandlers) setupState(w http.ResponseWriter, r *http.Request) {
	setup := h.setupOf(r)
	id := cookieValue(r, setupCookieName)
	st := setup.StatusFor(id)
	if st.State != admin.SetupOpen {
		writeJSON(w, http.StatusOK, setupStateResponse{State: string(st.State)})
		return
	}
	loopback := st.Loopback
	resp := setupStateResponse{State: string(admin.SetupOpen), Stage: string(admin.StageCode), Loopback: &loopback}
	if !st.ExpiresAt.IsZero() {
		resp.ExpiresAt = st.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if ss, err := setup.Lookup(id, "", "", false); err == nil {
		stage := ss.Stage()
		resp.Stage = string(stage)
		if stage == admin.StageVerify || stage == admin.StageCodes {
			resp.Username = ss.Username()
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// setupStart is POST /api/v1/setup/start: the setup code starts the one live
// setup session.
func (h *apiHandlers) setupStart(w http.ResponseWriter, r *http.Request) {
	var req setupStartRequest
	if !setupRequestChecks(w, r) || !decodeJSON(w, r, &req) {
		return
	}
	setup := h.setupOf(r)
	ss, err := setup.Start(clientIP(r), req.Code)
	var locked *admin.SetupLockedError
	switch {
	case err == nil:
	case errors.As(err, &locked):
		setRetryAfter(w, locked.RetryAfter)
		writeJSONError(w, http.StatusTooManyRequests, setupLockedText)
		return
	case errors.Is(err, admin.ErrSetupCode):
		writeJSONError(w, http.StatusUnauthorized, "invalid setup code")
		return
	case errors.Is(err, admin.ErrSetupOff):
		writeJSONErrorCode(w, http.StatusGone, setupOffText, "setup_off")
		return
	case errors.Is(err, admin.ErrSetupExpired):
		writeJSONErrorCode(w, http.StatusGone, setupExpiredText, "setup_expired")
		return
	case errors.Is(err, admin.ErrSetupDisabled):
		writeJSONErrorCode(w, http.StatusGone, setupDisabledText, "setup_disabled")
		return
	default:
		h.log.Printf("admin setup: start failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	setSetupCookies(w, ss.ID, ss.CSRFToken)
	writeJSON(w, http.StatusOK, setupStartResponse{
		Stage:            string(admin.StageAccount),
		CSRFToken:        ss.CSRFToken,
		SessionExpiresAt: ss.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// setupAccount is POST /api/v1/setup/account: the username and the
// password; the answer is the verify stage's TOTP view.
func (h *apiHandlers) setupAccount(w http.ResponseWriter, r *http.Request) {
	var req setupAccountRequest
	ss, ok := h.setupWriteSession(w, r, &req)
	if !ok {
		return
	}
	if st := ss.Stage(); st != admin.StageAccount && st != admin.StageVerify {
		writeSetupStage(w)
		return
	}
	if err := admin.ValidateUsername(req.Username); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := admin.ValidatePassword(req.Password); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := h.setupOf(r).Account(ss, req.Username, req.Password)
	req.Password = ""
	if !h.setupStepError(w, err) {
		return
	}
	writeSetupTOTP(w, view)
}

// setupTOTP is GET /api/v1/setup/totp: the verify stage's view again.
func (h *apiHandlers) setupTOTP(w http.ResponseWriter, r *http.Request) {
	setup := h.setupOf(r)
	ss, err := setup.Lookup(cookieValue(r, setupCookieName), "", "", false)
	if err != nil {
		// Section 15.1: only off answers a GET with 410; while expired or
		// disabled a GET without a session is a session that ended.
		if setup.Status().State == admin.SetupOff {
			writeJSONErrorCode(w, http.StatusGone, setupOffText, "setup_off")
			return
		}
		writeSetupSessionEnded(w)
		return
	}
	view, err := setup.TOTP(ss)
	if !h.setupStepError(w, err) {
		return
	}
	writeSetupTOTP(w, view)
}

// setupVerify is POST /api/v1/setup/verify: the TOTP code proves the
// authenticator; the answer is the first set of recovery codes.
func (h *apiHandlers) setupVerify(w http.ResponseWriter, r *http.Request) {
	var req setupVerifyRequest
	ss, ok := h.setupWriteSession(w, r, &req)
	if !ok {
		return
	}
	if ss.Stage() != admin.StageVerify {
		writeSetupStage(w)
		return
	}
	codes, err := h.setupOf(r).Verify(ss, req.TOTPCode)
	if errors.Is(err, admin.ErrSetupTOTP) {
		writeJSONError(w, http.StatusUnauthorized, "invalid TOTP code")
		return
	}
	if !h.setupStepError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, setupCodesResponse{Stage: string(admin.StageCodes), RecoveryCodes: codes})
}

// setupCodes is POST /api/v1/setup/codes: a new set of recovery codes; the
// previous set is dropped.
func (h *apiHandlers) setupCodes(w http.ResponseWriter, r *http.Request) {
	ss, ok := h.setupWriteSession(w, r, nil)
	if !ok {
		return
	}
	if ss.Stage() != admin.StageCodes {
		writeSetupStage(w)
		return
	}
	codes, err := h.setupOf(r).NewCodes(ss)
	if !h.setupStepError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, setupCodesResponse{Stage: string(admin.StageCodes), RecoveryCodes: codes})
}

// setupFinish is POST /api/v1/setup/finish: the admin is written (exactly
// one admin wins), the setup closes and the person is logged in.
func (h *apiHandlers) setupFinish(w http.ResponseWriter, r *http.Request) {
	var req setupFinishRequest
	setup := h.setupOf(r)
	if !setupRequestChecks(w, r) || !decodeJSON(w, r, &req) {
		return
	}
	id := cookieValue(r, setupCookieName)
	csrfHeader, csrfCookie := r.Header.Get("X-CSRF-Token"), cookieValue(r, setupCSRFCookieName)
	ss, err := setup.Lookup(id, csrfHeader, csrfCookie, true)
	if err != nil {
		// A finish that raced the first one of its session (a double click)
		// finds the session ended by that finish: the marker answers it.
		if user, ok := setup.FinishedWith(id, csrfHeader, csrfCookie); ok {
			writeSetupSignIn(w, user)
			return
		}
		writeSetupLookupError(w, setup, err)
		return
	}
	if ss.Stage() != admin.StageCodes {
		writeSetupStage(w)
		return
	}
	if !req.SavedRecoveryCodes {
		writeJSONError(w, http.StatusBadRequest, setupSavedText)
		return
	}
	username, adminID, step, err := setup.Finish(ss, func(c *admin.AdminCreds) error {
		return setupCreateCreds(h.parentDir, c)
	})
	switch {
	case err == nil:
	case errors.Is(err, admin.ErrAdminExists):
		clearSetupCookies(w)
		writeJSONErrorCode(w, http.StatusConflict, setupExistsText, "admin_exists")
		return
	case errors.Is(err, admin.ErrCredsBusy):
		writeJSONErrorCode(w, http.StatusServiceUnavailable, setupCredsBusy, "setup_busy")
		return
	case errors.Is(err, admin.ErrSetupSession):
		if user, ok := setup.FinishedWith(id, csrfHeader, csrfCookie); ok {
			writeSetupSignIn(w, user)
			return
		}
		writeSetupSessionEnded(w)
		return
	case errors.Is(err, admin.ErrSetupStage):
		writeSetupStage(w)
		return
	default:
		h.log.Printf("admin setup: writing the admin credentials failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The file is published: nothing below answers an error (decision
	// G4-9). The audit entry and the webhook log their own failures.
	ip := clientIP(r)
	h.log.Printf("admin setup: admin %s created from %s", username, ip)
	h.record(auditEntry{Who: username, Op: "admin.create", Result: "ok"})
	h.hub.Emit(eventAdminCreated, map[string]string{"user": username, "ip": ip})
	clearSetupCookies(w)
	sess, err := setupLoginSession(h.sessMgr, username, adminID, step)
	if err != nil {
		h.log.Printf("admin setup: the login session could not be made (%v); the admin signs in", err)
		writeSetupSignIn(w, username)
		return
	}
	setSessionCookie(w, sess.ID)
	setCSRFCookie(w, sess.CSRFToken)
	writeJSON(w, http.StatusOK, setupFinishResponse{Username: username, CSRFToken: sess.CSRFToken})
}

// setupCancel is POST /api/v1/setup/cancel: the session ends; the code
// stays valid until its expiry.
func (h *apiHandlers) setupCancel(w http.ResponseWriter, r *http.Request) {
	ss, ok := h.setupWriteSession(w, r, nil)
	if !ok {
		return
	}
	h.setupOf(r).Cancel(ss)
	clearSetupCookies(w)
	writeJSON(w, http.StatusOK, setupStageResponse{Stage: string(admin.StageCode)})
}

// --- helpers ---

// setupContextKey holds the request's *admin.Setup (set by the gate).
const setupContextKey contextKey = "setup"

// setupOf returns the Setup the gate put on the request.
func (h *apiHandlers) setupOf(r *http.Request) *admin.Setup {
	s, _ := r.Context().Value(setupContextKey).(*admin.Setup)
	return s
}

// setupWriteSession runs the checks of every setup POST but start, in the
// order of section 15.4: content type, Origin and body (dst nil: an empty
// body, whitespace or {}), then the session (401) and the CSRF token (403).
// On a refusal it has answered and returns false.
func (h *apiHandlers) setupWriteSession(w http.ResponseWriter, r *http.Request, dst any) (*admin.SetupSession, bool) {
	if !setupRequestChecks(w, r) {
		return nil, false
	}
	if dst == nil {
		if !decodeEmptyObject(w, r) {
			return nil, false
		}
	} else if !decodeJSON(w, r, dst) {
		return nil, false
	}
	setup := h.setupOf(r)
	ss, err := setup.Lookup(cookieValue(r, setupCookieName), r.Header.Get("X-CSRF-Token"), cookieValue(r, setupCSRFCookieName), true)
	if err != nil {
		writeSetupLookupError(w, setup, err)
		return nil, false
	}
	return ss, true
}

// setupRequestChecks are the content-type and Origin checks of every setup
// POST (section 15.3): 415 without application/json, 403 when an Origin
// header is not https:// plus the request's Host. None of them counts as a
// wrong code.
func setupRequestChecks(w http.ResponseWriter, r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	if origin, ok := r.Header["Origin"]; ok {
		if len(origin) != 1 || origin[0] != "https://"+r.Host {
			writeJSONError(w, http.StatusForbidden, "cross-origin request refused")
			return false
		}
	}
	return true
}

// decodeEmptyObject accepts an empty body, whitespace only or {} (the body
// of codes and cancel); anything else is 400, and over the cap 413.
func decodeEmptyObject(w http.ResponseWriter, r *http.Request) bool {
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		if isBodyTooLarge(err) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, bodyTooLargeMessage)
		} else {
			writeJSONError(w, http.StatusBadRequest, "invalid request body")
		}
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var empty struct{}
	return decodeJSON(w, r, &empty)
}

// setupStepError answers a session step's error; it returns true when err
// is nil.
func (h *apiHandlers) setupStepError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, admin.ErrSetupSession):
		writeSetupSessionEnded(w)
	case errors.Is(err, admin.ErrSetupStage):
		writeSetupStage(w)
	case errors.Is(err, admin.ErrSetupBusy):
		writeJSONError(w, http.StatusTooManyRequests, setupBusyText)
	default:
		h.log.Printf("admin setup: a setup step failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
	}
	return false
}

// writeSetupLookupError answers a request without a usable session: 403 for
// a CSRF mismatch; without a live session, 410 with the state's code when
// setup is off, expired or disabled (a live session would have gone on),
// else 401 setup_session.
func writeSetupLookupError(w http.ResponseWriter, setup *admin.Setup, err error) {
	if errors.Is(err, admin.ErrSetupCSRF) {
		writeJSONError(w, http.StatusForbidden, "invalid CSRF token")
		return
	}
	switch setup.Status().State {
	case admin.SetupOff:
		writeJSONErrorCode(w, http.StatusGone, setupOffText, "setup_off")
	case admin.SetupExpired:
		writeJSONErrorCode(w, http.StatusGone, setupExpiredText, "setup_expired")
	case admin.SetupDisabled:
		writeJSONErrorCode(w, http.StatusGone, setupDisabledText, "setup_disabled")
	default:
		writeSetupSessionEnded(w)
	}
}

func writeSetupSessionEnded(w http.ResponseWriter) {
	clearSetupCookies(w)
	writeJSONErrorCode(w, http.StatusUnauthorized, setupSessionText, "setup_session")
}

func writeSetupStage(w http.ResponseWriter) {
	writeJSONErrorCode(w, http.StatusConflict, setupStageText, "setup_stage")
}

func writeSetupSignIn(w http.ResponseWriter, username string) {
	writeJSON(w, http.StatusOK, setupFinishResponse{Username: username, SignInRequired: true})
}

// writeSetupTOTP answers the verify stage's view (routes 3 and 4).
func writeSetupTOTP(w http.ResponseWriter, v admin.TOTPView) {
	rows := make([]string, len(v.QR))
	for i, row := range v.QR {
		var b strings.Builder
		b.Grow(len(row))
		for _, dark := range row {
			if dark {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		rows[i] = b.String()
	}
	writeJSON(w, http.StatusOK, setupTOTPResponse{
		Stage:      string(admin.StageVerify),
		Username:   v.Username,
		TOTPSecret: v.Secret,
		OTPAuthURI: v.URI,
		QR:         setupQR{Size: len(v.QR), Rows: rows},
	})
}

// setSetupCookies sets the setup session cookie (HttpOnly, only sent to the
// setup routes, a browser-session cookie) and its CSRF cookie.
func setSetupCookies(w http.ResponseWriter, id, csrf string) {
	http.SetCookie(w, &http.Cookie{Name: setupCookieName, Value: id, Path: setupCookiePath, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: setupCSRFCookieName, Value: csrf, Path: "/", Secure: true, SameSite: http.SameSiteStrictMode})
}

// clearSetupCookies removes both setup cookies.
func clearSetupCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: setupCookieName, Value: "", Path: setupCookiePath, MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: setupCSRFCookieName, Value: "", Path: "/", MaxAge: -1, Secure: true, SameSite: http.SameSiteStrictMode})
}
