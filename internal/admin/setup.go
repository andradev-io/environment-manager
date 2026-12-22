package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// First-run admin setup (phase G, G4): while no admin exists, the hub holds a
// one-time setup code that parent serve prints, and the panel's /setup page
// creates the admin with it. Everything here lives in memory only: the code
// as its SHA-256 digest once serve took it, the one live setup session with
// the password hash, the TOTP secret and the recovery codes. Nothing of it
// is ever logged (the log lines name an IP, a count or a username only).

// SetupCodeTTL is how long a setup code can start a setup session.
const SetupCodeTTL = 30 * time.Minute

// Setup limits (sections 15.2 and 15.3).
const (
	setupCodeBytes      = 15 // 120 bits, 24 base32 characters
	setupMaxWrongCodes  = 20 // per code: then disabled until a restart
	setupIPMaxWrong     = 5  // per IP within setupIPWindow
	setupIPWindow       = 15 * time.Minute
	setupIPLock         = 15 * time.Minute
	setupIPMaxKeys      = 10000
	setupSessionIdle    = 15 * time.Minute
	setupSessionMax     = 30 * time.Minute
	setupMaxWrongTOTP   = 5
	setupSlotWait       = 2 * time.Second
	setupFinishedMarker = 5 * time.Minute
	setupRecoveryCodes  = 10
)

// The fixed close reasons of SetupStatus.Reason and the Closed channel.
const (
	reasonAdminExists = "an admin exists"
	reasonExpired     = "the setup code expired"
	reasonDisabled    = "the setup code was disabled"
)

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

	// mu guards the fields below and is held for the whole of each step
	// (Finish included), so one session runs one step at a time.
	mu    sync.Mutex
	stage SetupStage
	user  string

	ip        string
	pwHash    string
	secret    string
	step      int64
	wrongTOTP int
	codes     []string // formatted plaintexts of the current set
	hashes    []string // their bcrypt hashes

	// lastUsed is guarded by the Setup's mutex (the idle timer).
	lastUsed time.Time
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

// wipe drops the session's secrets (the caller holds ss.mu).
func (ss *SetupSession) wipe() {
	ss.pwHash, ss.secret, ss.codes, ss.hashes = "", "", nil, nil
}

// setupIPState counts the wrong codes of one client IP.
type setupIPState struct {
	failures []time.Time
	until    time.Time
}

// Setup is the hub's first-run setup state.
type Setup struct {
	opts   SetupOptions
	closed chan struct{}

	// Seams (tests replace them; production keeps the defaults).
	now          func() time.Time
	present      func(dir string) bool
	compare      func(a, b []byte) int
	hostname     func() (string, error)
	hashPassword func(string) (string, error)
	after        func(time.Duration) <-chan time.Time
	afterFunc    func(time.Duration, func()) *time.Timer

	// slot is the setup-wide argon2id slot of one (section 15.3).
	slot chan struct{}

	mu          sync.Mutex
	logger      *log.Logger
	code        string // plaintext until TakeCode
	digest      []byte // SHA-256 of the normalized code; nil without a code
	hadCode     bool
	expiresAt   time.Time
	wrong       int
	disabled    bool
	ips         map[string]*setupIPState
	session     *SetupSession
	sawAdmin    bool          // AdminPresent answered true once: setup never opens again
	finishing   *SetupSession // the session whose Finish is writing the file
	goneLogged  bool
	isClosed    bool
	closeReason string
	timer       *time.Timer

	finishedID   string
	finishedCSRF string
	finishedUser string
	finishedAt   time.Time
}

// NewSetup makes the setup state; it makes the code when Enabled and no
// admin exists (CredsPresent(Dir) false).
func NewSetup(o SetupOptions) (*Setup, error) {
	s := &Setup{
		opts:         o,
		closed:       make(chan struct{}),
		now:          o.Now,
		present:      CredsPresent,
		compare:      subtle.ConstantTimeCompare,
		hostname:     os.Hostname,
		hashPassword: HashPassword,
		after:        time.After,
		afterFunc:    time.AfterFunc,
		slot:         make(chan struct{}, 1),
		ips:          map[string]*setupIPState{},
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.present(o.Dir) {
		s.mu.Lock()
		s.sawAdmin = true
		s.closeLocked(reasonAdminExists)
		s.mu.Unlock()
		return s, nil
	}
	if !o.Enabled {
		return s, nil
	}
	rnd := o.Rand
	if rnd == nil {
		rnd = rand.Reader
	}
	b := make([]byte, setupCodeBytes)
	if _, err := io.ReadFull(rnd, b); err != nil {
		return nil, fmt.Errorf("making the setup code: %w", err)
	}
	raw := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	groups := make([]string, 0, len(raw)/4)
	for i := 0; i < len(raw); i += 4 {
		groups = append(groups, raw[i:i+4])
	}
	sum := sha256.Sum256([]byte(raw))
	s.code = strings.Join(groups, "-")
	s.digest = sum[:]
	s.hadCode = true
	s.expiresAt = s.now().Add(SetupCodeTTL)
	s.mu.Lock()
	s.armLocked(SetupCodeTTL)
	s.mu.Unlock()
	return s, nil
}

// SetLogger sets the logger of the "admin setup:" event lines (the web
// listener's logger). Nil drops them.
func (s *Setup) SetLogger(l *log.Logger) {
	s.mu.Lock()
	s.logger = l
	s.mu.Unlock()
}

func (s *Setup) logLocked(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}

// TakeCode returns the setup code and its expiry once, and clears the
// plaintext; "" afterwards and without a code.
func (s *Setup) TakeCode() (code string, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code, s.code = s.code, ""
	if code == "" {
		return "", time.Time{}
	}
	return code, s.expiresAt
}

// Status returns the setup state for a caller without a setup session.
func (s *Setup) Status() SetupStatus {
	return s.StatusFor("")
}

// StatusFor returns the setup state for the caller holding sessionID ("" for
// none): after the code expired only the caller's own live session still
// sees "open".
func (s *Setup) StatusFor(sessionID string) SetupStatus {
	if s.AdminPresent() {
		return SetupStatus{State: SetupNone, Reason: reasonAdminExists, Loopback: s.opts.Loopback}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.checkLocked(now)
	st := SetupStatus{Loopback: s.opts.Loopback}
	own := s.session != nil && sessionID != "" && subtle.ConstantTimeCompare([]byte(s.session.ID), []byte(sessionID)) == 1
	switch {
	case !s.opts.Enabled:
		st.State = SetupOff
	case !s.hadCode || s.sawAdmin:
		st.State, st.Reason = SetupExpired, reasonExpired
	case own:
		st.State = SetupOpen
		if now.Before(s.expiresAt) && !s.disabled {
			st.ExpiresAt = s.expiresAt
		}
	case s.disabled:
		st.State, st.Reason = SetupDisabled, reasonDisabled
	case !now.Before(s.expiresAt):
		st.State, st.Reason = SetupExpired, reasonExpired
	default:
		st.State, st.ExpiresAt = SetupOpen, s.expiresAt
	}
	return st
}

// Closed is closed once, when setup closes for good (any reason).
func (s *Setup) Closed() <-chan struct{} {
	return s.closed
}

// CloseReason is the fixed reason setup closed with ("" while not closed).
func (s *Setup) CloseReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeReason
}

// AdminPresent reports, per request, whether an admin exists, and runs the
// transitions of section 15.1 the first time it answers true: the session
// ends, the code is forgotten and setup closes for the rest of the process.
// "Removed" (an admin seen earlier is gone) is decided by a second reading
// under the lock, so a finish publishing between the first reading and the
// lock is never logged as a removal.
func (s *Setup) AdminPresent() bool {
	p := s.present(s.opts.Dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	if p {
		if !s.sawAdmin {
			s.sawAdmin = true
			// A finish publishing right now logs its own creation line.
			if s.finishing == nil {
				s.logLocked("admin setup: admin credentials found on disk")
			}
			s.endSessionLocked()
			s.closeLocked(reasonAdminExists)
		}
		return true
	}
	if s.sawAdmin && !s.goneLogged {
		// The reading above was taken before the lock: a finish (or another
		// request) may have published and marked the admin seen in between.
		// Removed only when a reading under the lock still says absent.
		if s.present(s.opts.Dir) {
			return true
		}
		s.goneLogged = true
		s.logLocked("admin setup: admin credentials removed; all panel sessions ended")
	}
	return false
}

// Start is the atomic start step of section 15.2: it checks the state, the
// code's expiry, the IP lock and the disabled state, compares and counts the
// code, and on success makes the one live setup session. Errors:
// ErrSetupCode, ErrSetupLocked (as *SetupLockedError), ErrSetupDisabled,
// ErrSetupExpired, ErrSetupOff.
func (s *Setup) Start(ip, code string) (*SetupSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.checkLocked(now)
	if !s.opts.Enabled {
		return nil, ErrSetupOff
	}
	if !s.hadCode || s.sawAdmin || !now.Before(s.expiresAt) {
		return nil, ErrSetupExpired
	}
	if wait := s.ipLockedLocked(ip, now); wait > 0 {
		return nil, &SetupLockedError{RetryAfter: wait}
	}
	if s.disabled {
		return nil, ErrSetupDisabled
	}
	if s.digest == nil {
		return nil, ErrSetupExpired
	}
	sum := sha256.Sum256([]byte(normalizeSetupCode(code)))
	if s.compare(sum[:], s.digest) != 1 {
		s.wrong++
		s.failIPLocked(ip, now)
		s.logLocked("admin setup: wrong setup code from %s (%d of %d)", ip, s.wrong, setupMaxWrongCodes)
		if s.wrong >= setupMaxWrongCodes {
			s.disabled = true
			s.logLocked("admin setup: setup code disabled after %d wrong attempts", setupMaxWrongCodes)
			s.maybeCloseLocked(now)
		}
		return nil, ErrSetupCode
	}
	id, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	csrf, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	ended := s.session != nil
	s.endSessionLocked()
	ss := &SetupSession{ID: id, CSRFToken: csrf, ExpiresAt: now.Add(setupSessionMax), stage: StageAccount, ip: ip, lastUsed: now}
	s.session = ss
	if ended {
		s.logLocked("admin setup: started from %s (an earlier setup session was ended)", ip)
	} else {
		s.logLocked("admin setup: started from %s", ip)
	}
	return ss, nil
}

// normalizeSetupCode lower-cases code and removes '-' and ASCII spaces;
// anything else stays and simply fails the comparison.
func normalizeSetupCode(code string) string {
	code = strings.ToLower(code)
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, code)
}

// ipLockedLocked returns how long ip stays locked out of Start (0 when not).
func (s *Setup) ipLockedLocked(ip string, now time.Time) time.Duration {
	st := s.ips[ip]
	if st == nil || !now.Before(st.until) {
		return 0
	}
	return st.until.Sub(now)
}

// failIPLocked counts one wrong code against ip; the 5th within 15 minutes
// locks it for 15 minutes.
func (s *Setup) failIPLocked(ip string, now time.Time) {
	st := s.ips[ip]
	if st == nil {
		if len(s.ips) >= setupIPMaxKeys {
			s.pruneIPsLocked(now)
		}
		st = &setupIPState{}
		s.ips[ip] = st
	}
	kept := st.failures[:0]
	for _, f := range st.failures {
		if now.Sub(f) < setupIPWindow {
			kept = append(kept, f)
		}
	}
	st.failures = append(kept, now)
	if len(st.failures) >= setupIPMaxWrong {
		st.until = now.Add(setupIPLock)
		st.failures = nil
	}
}

// pruneIPsLocked drops the IPs without a lock or a recent failure, and if
// the table is still full, unlocked ones, so it stays bounded.
func (s *Setup) pruneIPsLocked(now time.Time) {
	for ip, st := range s.ips {
		recent := len(st.failures) > 0 && now.Sub(st.failures[len(st.failures)-1]) < setupIPWindow
		if !now.Before(st.until) && !recent {
			delete(s.ips, ip)
		}
	}
	for ip, st := range s.ips {
		if len(s.ips) < setupIPMaxKeys {
			return
		}
		if !now.Before(st.until) {
			delete(s.ips, ip)
		}
	}
}

// Lookup returns the live session id; with write it also checks the CSRF
// header and cookie against the session's token. It refreshes the idle
// timer. Errors: ErrSetupSession, ErrSetupCSRF.
func (s *Setup) Lookup(id, csrfHeader, csrfCookie string, write bool) (*SetupSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.checkLocked(now)
	ss := s.session
	if ss == nil || id == "" || subtle.ConstantTimeCompare([]byte(ss.ID), []byte(id)) != 1 {
		return nil, ErrSetupSession
	}
	if write {
		tok := []byte(ss.CSRFToken)
		if csrfHeader == "" || csrfCookie == "" ||
			subtle.ConstantTimeCompare(tok, []byte(csrfHeader)) != 1 ||
			subtle.ConstantTimeCompare(tok, []byte(csrfCookie)) != 1 {
			return nil, ErrSetupCSRF
		}
	}
	ss.lastUsed = now
	return ss, nil
}

// live reports whether ss is still the live session (its limits checked).
func (s *Setup) live(ss *SetupSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkLocked(s.now())
	return ss != nil && s.session == ss
}

// Account sets the username and the password (hashed here; the plaintext
// is dropped) and makes a new TOTP secret. Errors: ErrSetupStage,
// ErrSetupBusy, and the username and password rule errors.
func (s *Setup) Account(ss *SetupSession, username, password string) (TOTPView, error) {
	if !s.live(ss) {
		return TOTPView{}, ErrSetupSession
	}
	if st := ss.Stage(); st != StageAccount && st != StageVerify {
		return TOTPView{}, ErrSetupStage
	}
	if err := ValidateUsername(username); err != nil {
		return TOTPView{}, err
	}
	if err := ValidatePassword(password); err != nil {
		return TOTPView{}, err
	}
	if !s.takeSlot() {
		return TOTPView{}, ErrSetupBusy
	}
	defer func() { <-s.slot }()
	hash, err := s.hashPassword(password)
	if err != nil {
		return TOTPView{}, fmt.Errorf("hashing the password: %w", err)
	}
	secret, err := GenerateSecret()
	if err != nil {
		return TOTPView{}, fmt.Errorf("making the TOTP secret: %w", err)
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !s.live(ss) {
		return TOTPView{}, ErrSetupSession
	}
	if ss.stage != StageAccount && ss.stage != StageVerify {
		return TOTPView{}, ErrSetupStage
	}
	ss.user, ss.pwHash, ss.secret = username, hash, secret
	ss.wrongTOTP = 0
	ss.stage = StageVerify
	return s.viewLocked(ss)
}

// takeSlot takes the hashing slot, waiting up to 2 s for it.
func (s *Setup) takeSlot() bool {
	select {
	case s.slot <- struct{}{}:
		return true
	default:
	}
	select {
	case s.slot <- struct{}{}:
		return true
	case <-s.after(setupSlotWait):
		return false
	}
}

// TOTP returns the verify stage's view again (a page reload).
func (s *Setup) TOTP(ss *SetupSession) (TOTPView, error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !s.live(ss) {
		return TOTPView{}, ErrSetupSession
	}
	if ss.stage != StageVerify {
		return TOTPView{}, ErrSetupStage
	}
	return s.viewLocked(ss)
}

// viewLocked builds the verify stage's view (the caller holds ss.mu).
func (s *Setup) viewLocked(ss *SetupSession) (TOTPView, error) {
	host, _ := s.hostname()
	uri := GenerateQRURI(TOTPLabel(ss.user, host), ss.secret)
	qr, err := EncodeQRMatrix(uri)
	if err != nil {
		return TOTPView{}, fmt.Errorf("encoding the QR code: %w", err)
	}
	return TOTPView{Username: ss.user, Secret: ss.secret, URI: uri, QR: qr}, nil
}

// Verify checks a TOTP code against the session's secret and, when it
// matches, makes the first set of recovery codes (formatted plaintexts).
// Errors: ErrSetupTOTP; the 5th wrong code ends the session
// (ErrSetupSession).
func (s *Setup) Verify(ss *SetupSession, code string) ([]string, error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !s.live(ss) {
		return nil, ErrSetupSession
	}
	if ss.stage != StageVerify {
		return nil, ErrSetupStage
	}
	step, err := VerifyCodeAt(ss.secret, code, s.now())
	if err != nil {
		ss.wrongTOTP++
		if ss.wrongTOTP >= setupMaxWrongTOTP {
			ss.wipe()
			s.mu.Lock()
			if s.session == ss {
				s.logLocked("admin setup: setup session ended after %d wrong TOTP codes (%s)", setupMaxWrongTOTP, ss.ip)
				s.endSessionLocked()
				s.maybeCloseLocked(s.now())
			}
			s.mu.Unlock()
			return nil, ErrSetupSession
		}
		return nil, ErrSetupTOTP
	}
	if err := s.newCodesLocked(ss); err != nil {
		return nil, err
	}
	ss.step = step
	ss.stage = StageCodes
	return append([]string(nil), ss.codes...), nil
}

// newCodesLocked replaces the session's recovery codes (the caller holds
// ss.mu).
func (s *Setup) newCodesLocked(ss *SetupSession) error {
	plain, hashes, err := GenerateRecoveryCodes(setupRecoveryCodes)
	if err != nil {
		return fmt.Errorf("making the recovery codes: %w", err)
	}
	codes := make([]string, len(plain))
	for i, p := range plain {
		codes[i] = FormatRecoveryCode(p)
	}
	ss.codes, ss.hashes = codes, hashes
	return nil
}

// NewCodes replaces the session's recovery codes with a new set.
func (s *Setup) NewCodes(ss *SetupSession) ([]string, error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !s.live(ss) {
		return nil, ErrSetupSession
	}
	if ss.stage != StageCodes {
		return nil, ErrSetupStage
	}
	if err := s.newCodesLocked(ss); err != nil {
		return nil, err
	}
	return append([]string(nil), ss.codes...), nil
}

// Finish writes the admin through create (admin.CreateCreds bound to Dir),
// holding the session's mutex for the whole step, and returns what the
// login session needs. create's ErrAdminExists ends the session and closes
// setup; any other error keeps the session. After a successful create
// nothing fails: the session ends, its id stays as the finished marker for
// 5 minutes, the code is forgotten and setup closes.
func (s *Setup) Finish(ss *SetupSession, create func(*AdminCreds) error) (username, adminID string, step int64, err error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !s.live(ss) {
		return "", "", 0, ErrSetupSession
	}
	if ss.stage != StageCodes {
		return "", "", 0, ErrSetupStage
	}
	c := &AdminCreds{
		Username:      ss.user,
		PasswordHash:  ss.pwHash,
		TOTPSecret:    ss.secret,
		RecoveryCodes: append([]string(nil), ss.hashes...),
		CreatedAt:     s.now().UTC(),
	}
	// finishing marks this session as writing the file. The finished marker
	// is set only once create succeeded (another creator may win while create
	// waits for the creds lock): a second finish of this session (a double
	// click) waits on ss.mu, in Finish or in FinishedBy, and then sees the
	// outcome.
	s.mu.Lock()
	s.finishing = ss
	s.mu.Unlock()
	if err := create(c); err != nil {
		s.mu.Lock()
		s.finishing = nil
		if errors.Is(err, ErrAdminExists) {
			s.sawAdmin = true
			if s.session == ss {
				s.endSessionLocked()
			}
			s.closeLocked(reasonAdminExists)
			ss.wipe()
		}
		s.mu.Unlock()
		return "", "", 0, err
	}
	username, step = ss.user, ss.step
	s.mu.Lock()
	s.finishing = nil
	s.finishedID, s.finishedCSRF, s.finishedUser, s.finishedAt = ss.ID, ss.CSRFToken, ss.user, s.now()
	s.sawAdmin = true
	if s.session == ss {
		s.endSessionLocked()
	}
	s.closeLocked(reasonAdminExists)
	s.mu.Unlock()
	ss.wipe()
	return username, c.AdminID, step, nil
}

// FinishedBy reports the username when id is the session that finished the
// setup within the last 5 minutes (the finished marker of route 7). While
// that session's Finish is still writing the file it waits for the outcome
// (Finish holds the session's mutex for the whole step), so a double click
// that reaches the gate once the file exists is answered by whether this
// session's create won. The caller must not hold that session's mutex.
func (s *Setup) FinishedBy(id string) (username string, ok bool) {
	s.mu.Lock()
	f := s.finishing
	if f == nil || id == "" || subtle.ConstantTimeCompare([]byte(f.ID), []byte(id)) != 1 {
		defer s.mu.Unlock()
		return s.finishedLocked(id)
	}
	s.mu.Unlock()
	// Wait for the running Finish to end (an empty critical section).
	f.mu.Lock()
	f.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishedLocked(id)
}

// FinishedWith is FinishedBy that also checks the CSRF header and cookie
// against the token kept with the marker (the finished session's).
func (s *Setup) FinishedWith(id, csrfHeader, csrfCookie string) (username string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.finishedLocked(id)
	if !ok {
		return "", false
	}
	tok := []byte(s.finishedCSRF)
	if csrfHeader == "" || csrfCookie == "" ||
		subtle.ConstantTimeCompare(tok, []byte(csrfHeader)) != 1 ||
		subtle.ConstantTimeCompare(tok, []byte(csrfCookie)) != 1 {
		return "", false
	}
	return user, true
}

func (s *Setup) finishedLocked(id string) (string, bool) {
	if s.finishedID == "" || id == "" {
		return "", false
	}
	if s.now().Sub(s.finishedAt) >= setupFinishedMarker {
		s.finishedID, s.finishedCSRF, s.finishedUser = "", "", ""
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(s.finishedID), []byte(id)) != 1 {
		return "", false
	}
	return s.finishedUser, true
}

// Cancel ends the session.
func (s *Setup) Cancel(ss *SetupSession) {
	if ss == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == ss {
		s.endSessionLocked()
		s.maybeCloseLocked(s.now())
	}
}

// checkLocked ends a session past its limits and closes setup when its code
// expired or was disabled and no session is live.
func (s *Setup) checkLocked(now time.Time) {
	if ss := s.session; ss != nil {
		if !now.Before(ss.ExpiresAt) || now.Sub(ss.lastUsed) >= setupSessionIdle {
			s.endSessionLocked()
		}
	}
	s.maybeCloseLocked(now)
}

// maybeCloseLocked closes setup for good when no session is live and the
// code was disabled or expired.
func (s *Setup) maybeCloseLocked(now time.Time) {
	if s.isClosed || !s.hadCode || s.session != nil {
		return
	}
	switch {
	case s.disabled:
		s.closeLocked(reasonDisabled)
	case !now.Before(s.expiresAt):
		s.closeLocked(reasonExpired)
	}
}

// endSessionLocked ends the live session and drops its secrets.
func (s *Setup) endSessionLocked() {
	ss := s.session
	if ss == nil {
		return
	}
	s.session = nil
	// The secrets are dropped by the session's own steps when they see it
	// ended; a step holding ss.mu now is the one ending it (Verify, Finish)
	// or will find it ended. TryLock keeps this from waiting on a running
	// step while the Setup's mutex is held.
	if ss.mu.TryLock() {
		ss.wipe()
		ss.mu.Unlock()
	}
	if !s.isClosed && s.hadCode {
		// Re-check the expiry once the last session ended.
		s.armLocked(s.expiresAt.Sub(s.now()))
	}
}

// closeLocked closes setup for good with reason (once): the code and its
// digest are forgotten, and Closed fires.
func (s *Setup) closeLocked(reason string) {
	if s.isClosed {
		return
	}
	s.isClosed = true
	s.closeReason = reason
	s.code = ""
	s.digest = nil
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	close(s.closed)
}

// armLocked (re)arms the timer that re-checks the expiry and the live
// session's limits after d.
func (s *Setup) armLocked(d time.Duration) {
	if s.isClosed {
		return
	}
	if d < 0 {
		d = 0
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = s.afterFunc(d, s.onTimer)
}

// onTimer re-checks the state; while a session is live it re-arms for the
// session's next limit.
func (s *Setup) onTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.checkLocked(now)
	if s.isClosed {
		return
	}
	if ss := s.session; ss != nil {
		next := ss.ExpiresAt
		if idle := ss.lastUsed.Add(setupSessionIdle); idle.Before(next) {
			next = idle
		}
		s.armLocked(next.Sub(now))
		return
	}
	if now.Before(s.expiresAt) {
		s.armLocked(s.expiresAt.Sub(now))
	}
}
