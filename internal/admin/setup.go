package admin

import (
	"errors"
	"io"
	"sync"
	"time"
)

// First-run admin setup (phase G, G4): while no admin exists, the hub holds a
// one-time setup code that parent serve prints, and the panel's /setup page
// creates the admin with it. Everything here lives in memory only.
//
// C0 contract: the types and signatures below are fixed; the bodies (the
// code, its digest, the states, the mutex, the sessions, the finished
// marker, the hashing slot, the expiry timer) are wp-setup's. The C0 stubs
// never open setup: Start answers ErrSetupOff and every session call
// ErrSetupSession.

// SetupCodeTTL is how long a setup code can start a setup session.
const SetupCodeTTL = 30 * time.Minute

// SetupState is the hub's setup state (GET /api/v1/setup "state").
type SetupState string

// The setup states of section 15.1.
const (
	SetupNone     SetupState = "none" // an admin exists
	SetupOpen     SetupState = "open"
	SetupExpired  SetupState = "expired"
	SetupDisabled SetupState = "disabled"
	SetupOff      SetupState = "off"
)

// SetupStage is the stage of a setup session (GET /api/v1/setup "stage").
type SetupStage string

// The setup stages of section 15.4.
const (
	StageCode    SetupStage = "code"
	StageAccount SetupStage = "account"
	StageVerify  SetupStage = "verify"
	StageCodes   SetupStage = "codes"
)

// Setup errors. ErrSetupLocked comes wrapped in *SetupLockedError, which
// carries the Retry-After.
var (
	ErrSetupCode     = errors.New("invalid setup code")
	ErrSetupLocked   = errors.New("too many wrong setup codes")
	ErrSetupDisabled = errors.New("the setup code was disabled")
	ErrSetupExpired  = errors.New("the setup code expired")
	ErrSetupOff      = errors.New("the setup page is turned off")
	ErrSetupSession  = errors.New("this setup session ended; enter the setup code again")
	ErrSetupCSRF     = errors.New("invalid CSRF token")
	ErrSetupStage    = errors.New("this setup step is not available now")
	ErrSetupBusy     = errors.New("another setup step is running; try again shortly")
	ErrSetupTOTP     = errors.New("invalid TOTP code")
)

// SetupLockedError is ErrSetupLocked with the time until the IP lock ends.
type SetupLockedError struct {
	RetryAfter time.Duration
}

func (e *SetupLockedError) Error() string { return ErrSetupLocked.Error() }

// Unwrap lets errors.Is match ErrSetupLocked.
func (e *SetupLockedError) Unwrap() error { return ErrSetupLocked }

// SetupOptions configures NewSetup.
type SetupOptions struct {
	Dir      string           // the hub's parent dir
	Enabled  bool             // false with --no-setup
	Loopback bool             // the web listener's address is loopback
	Now      func() time.Time // clock seam; nil = time.Now
	Rand     io.Reader        // nil = crypto/rand.Reader
}

// SetupStatus is the setup state as a request sees it.
type SetupStatus struct {
	State SetupState
	// Reason is the fixed text once closed: "an admin exists", "the setup
	// code expired", "the setup code was disabled"; "" while open.
	Reason    string
	ExpiresAt time.Time // the code's expiry; zero without a code
	Loopback  bool
}

// TOTPView is what the verify stage shows: the TOTP secret, its otpauth URI
// and the URI's QR module matrix (true = dark, no quiet zone).
type TOTPView struct {
	Username, Secret, URI string
	QR                    [][]bool
}

// SetupSession is one live setup session. Its secrets (the password hash,
// the TOTP secret, the recovery codes) never leave memory.
type SetupSession struct {
	// ID is the session id (the envmgr_setup cookie), made by the hub.
	ID string
	// CSRFToken is the double-submit token (the envmgr_setup_csrf cookie).
	CSRFToken string
	// ExpiresAt is the session's absolute end.
	ExpiresAt time.Time

	mu    sync.Mutex
	stage SetupStage
	user  string
}

// Stage returns the session's stage.
func (ss *SetupSession) Stage() SetupStage {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.stage
}

// Username returns the username chosen in the account stage, "" before it.
func (ss *SetupSession) Username() string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.user
}

// Setup is the hub's first-run setup state.
type Setup struct {
	opts   SetupOptions
	closed chan struct{}
}

// NewSetup makes the setup state; it makes the code when Enabled and no
// admin exists (CredsPresent(Dir) false).
func NewSetup(o SetupOptions) (*Setup, error) {
	return &Setup{opts: o, closed: make(chan struct{})}, nil
}

// TakeCode returns the setup code and its expiry once, and clears the
// plaintext; "" afterwards and without a code.
func (s *Setup) TakeCode() (code string, expires time.Time) {
	return "", time.Time{}
}

// Status returns the setup state for a caller without a setup session.
func (s *Setup) Status() SetupStatus {
	return s.StatusFor("")
}

// StatusFor returns the setup state for the caller holding sessionID ("" for
// none): after the code expired only the caller's own live session still
// sees "open".
func (s *Setup) StatusFor(sessionID string) SetupStatus {
	_ = sessionID
	if CredsPresent(s.opts.Dir) {
		return SetupStatus{State: SetupNone, Reason: "an admin exists", Loopback: s.opts.Loopback}
	}
	return SetupStatus{State: SetupOff, Loopback: s.opts.Loopback}
}

// Closed is closed once, when setup closes for good (any reason).
func (s *Setup) Closed() <-chan struct{} {
	return s.closed
}

// AdminPresent reports, per request, whether an admin exists, and runs the
// transitions of section 15.1 the first time it answers true.
func (s *Setup) AdminPresent() bool {
	return CredsPresent(s.opts.Dir)
}

// Start is the atomic start step of section 15.2: it checks the state, the
// code's expiry, the IP lock and the disabled state, compares and counts the
// code, and on success makes the one live setup session. Errors:
// ErrSetupCode, ErrSetupLocked (as *SetupLockedError), ErrSetupDisabled,
// ErrSetupExpired, ErrSetupOff.
func (s *Setup) Start(ip, code string) (*SetupSession, error) {
	_, _ = ip, code
	return nil, ErrSetupOff
}

// Lookup returns the live session id; with write it also checks the CSRF
// header and cookie against the session's token. It refreshes the idle
// timer. Errors: ErrSetupSession, ErrSetupCSRF.
func (s *Setup) Lookup(id, csrfHeader, csrfCookie string, write bool) (*SetupSession, error) {
	_, _, _, _ = id, csrfHeader, csrfCookie, write
	return nil, ErrSetupSession
}

// Account sets the username and the password (hashed here; the plaintext
// is dropped) and makes a new TOTP secret. Errors: ErrSetupStage,
// ErrSetupBusy, and the username and password rule errors.
func (s *Setup) Account(ss *SetupSession, username, password string) (TOTPView, error) {
	_, _, _ = ss, username, password
	return TOTPView{}, ErrSetupSession
}

// TOTP returns the verify stage's view again (a page reload).
func (s *Setup) TOTP(ss *SetupSession) (TOTPView, error) {
	_ = ss
	return TOTPView{}, ErrSetupSession
}

// Verify checks a TOTP code against the session's secret and, when it
// matches, makes the first set of recovery codes (formatted plaintexts).
// Errors: ErrSetupTOTP; the 5th wrong code ends the session
// (ErrSetupSession).
func (s *Setup) Verify(ss *SetupSession, code string) ([]string, error) {
	_, _ = ss, code
	return nil, ErrSetupSession
}

// NewCodes replaces the session's recovery codes with a new set.
func (s *Setup) NewCodes(ss *SetupSession) ([]string, error) {
	_ = ss
	return nil, ErrSetupSession
}

// Finish writes the admin through create (admin.CreateCreds bound to Dir),
// holding the session's mutex for the whole step, and returns what the
// login session needs.
func (s *Setup) Finish(ss *SetupSession, create func(*AdminCreds) error) (username, adminID string, step int64, err error) {
	_, _ = ss, create
	return "", "", 0, ErrSetupSession
}

// FinishedBy reports the username when id is the session that finished the
// setup within the last 5 minutes (the finished marker of route 7).
func (s *Setup) FinishedBy(id string) (username string, ok bool) {
	_ = id
	return "", false
}

// Cancel ends the session.
func (s *Setup) Cancel(ss *SetupSession) {
	_ = ss
}
