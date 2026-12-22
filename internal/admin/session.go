package admin

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

const (
	sessionIdleTimeout     = 30 * time.Minute
	sessionAbsoluteTimeout = 12 * time.Hour
	defaultCleanupInterval = 5 * time.Minute
)

// ErrSessionExpired means the session has exceeded its idle or absolute timeout.
var ErrSessionExpired = errors.New("session expired")

// ErrSessionNotFound means no session exists with the given ID.
var ErrSessionNotFound = errors.New("session not found")

// ErrTOTPStepUsed means a TOTP code's time step is not newer than the last
// step accepted for the admin account, by a login or a re-check in any
// session: the code was used already (RFC 6238 section 5.2).
var ErrTOTPStepUsed = errors.New("TOTP code already used")

// Session holds the server-side state for an authenticated admin session.
type Session struct {
	ID string
	// User is the admin username the session was made for (phase G).
	User string
	// AdminID is the admin id of the creds the session was made under; the
	// hub refuses a session whose id differs from the current file's.
	AdminID      string
	CreatedAt    time.Time
	LastAccessAt time.Time
	CSRFToken    string
	// LastTOTPStep is the last TOTP step this session claimed (its login's
	// step, or a re-check's), 0 for none. The replay rule uses the account's
	// step (SessionManager), which is never older than this one.
	LastTOTPStep int64
}

// SessionManager manages in-memory sessions with automatic cleanup. It also
// keeps the last TOTP step accepted for the one admin account, which login
// and every TOTP re-check share: a code is accepted once, whatever session
// sends it. The step is kept per admin id (phase G): when a different admin
// id claims a step (a new admin made by the setup page or admin init beside
// a running hub), the earlier admin's step is forgotten, so the new admin's
// first code is never refused for the earlier one's. Sessions of the earlier
// admin are refused by the admin-id check before they can claim anything.
type SessionManager struct {
	mu           sync.RWMutex
	sessions     map[string]*Session
	lastTOTPStep int64
	// lastTOTPAdmin is the admin id lastTOTPStep belongs to.
	lastTOTPAdmin string
	stopCh        chan struct{}
}

// NewSessionManager creates a new SessionManager.
func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions: make(map[string]*Session),
		stopCh:   make(chan struct{}),
	}
}

// Create generates a new session with a random ID and CSRF token. It claims
// no TOTP step (a login with a recovery code). It is CreateFor with
// DefaultUsername and no admin id.
func (sm *SessionManager) Create() (*Session, error) {
	return sm.CreateFor(DefaultUsername, "")
}

// CreateFor is Create for the admin user, under the creds' admin id.
func (sm *SessionManager) CreateFor(user, adminID string) (*Session, error) {
	return sm.create(user, adminID, 0)
}

// CreateWithTOTPStep creates the session of a login whose TOTP code matched
// step, claiming step for the admin account in the same lock: it returns
// ErrTOTPStepUsed, and creates nothing, when step is not newer than the
// last step accepted by a login or a re-check in any session. The new
// session starts with step used, so its first re-check cannot take the
// code that was typed to log in.
func (sm *SessionManager) CreateWithTOTPStep(step int64) (*Session, error) {
	return sm.CreateWithTOTPStepFor(DefaultUsername, "", step)
}

// CreateWithTOTPStepFor is CreateWithTOTPStep for the admin user, under the
// creds' admin id.
func (sm *SessionManager) CreateWithTOTPStepFor(user, adminID string, step int64) (*Session, error) {
	if step <= 0 {
		return nil, ErrTOTPStepUsed
	}
	return sm.create(user, adminID, step)
}

func (sm *SessionManager) create(user, adminID string, step int64) (*Session, error) {
	id, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	csrf, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s := &Session{
		ID:           id,
		User:         user,
		AdminID:      adminID,
		CreatedAt:    now,
		LastAccessAt: now,
		CSRFToken:    csrf,
		LastTOTPStep: step,
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if step != 0 && !sm.claimLocked(adminID, step) {
		return nil, ErrTOTPStepUsed
	}
	sm.sessions[id] = s
	return s, nil
}

// claimLocked claims step for the one admin account under adminID: it
// reports false when step is not newer than the last step accepted for that
// admin. A step of another admin id is forgotten first; an empty id (the
// wrappers without an admin id) never forgets a step, so it can never be
// used to reopen one. sm.mu is held.
func (sm *SessionManager) claimLocked(adminID string, step int64) bool {
	if adminID != "" && sm.lastTOTPAdmin != "" && adminID != sm.lastTOTPAdmin {
		sm.lastTOTPStep = 0
	}
	if adminID != "" {
		sm.lastTOTPAdmin = adminID
	}
	if step <= sm.lastTOTPStep {
		return false
	}
	sm.lastTOTPStep = step
	return true
}

// ClaimTOTPStep atomically checks and sets the last TOTP step accepted for
// the admin account, for a TOTP re-check in session id. It returns true
// exactly once per step value across every session and login: a replayed
// code (same or older step), in this session or in another, is refused, as
// is an unknown session. Call this BEFORE any expensive work (relay, reveal)
// so a code cannot be used twice concurrently.
func (sm *SessionManager) ClaimTOTPStep(id string, step int64) bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s, ok := sm.sessions[id]
	if !ok {
		return false
	}
	if !sm.claimLocked(s.AdminID, step) {
		return false
	}
	s.LastTOTPStep = step
	return true
}

// Validate looks up a session by ID, checks timeouts, and updates LastAccessAt.
// Returns ErrSessionNotFound or ErrSessionExpired on failure.
func (sm *SessionManager) Validate(id string) (*Session, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s, ok := sm.sessions[id]
	if !ok {
		return nil, ErrSessionNotFound
	}
	now := time.Now()
	if now.Sub(s.CreatedAt) > sessionAbsoluteTimeout {
		delete(sm.sessions, id)
		return nil, ErrSessionExpired
	}
	if now.Sub(s.LastAccessAt) > sessionIdleTimeout {
		delete(sm.sessions, id)
		return nil, ErrSessionExpired
	}
	s.LastAccessAt = now
	return s, nil
}

// Destroy removes a session by ID.
func (sm *SessionManager) Destroy(id string) {
	sm.mu.Lock()
	delete(sm.sessions, id)
	sm.mu.Unlock()
}

// StartCleanup launches a background goroutine that evicts expired sessions
// at the given interval. Call StopCleanup to end it.
func (sm *SessionManager) StartCleanup(interval time.Duration) {
	if interval <= 0 {
		interval = defaultCleanupInterval
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				sm.cleanup()
			case <-sm.stopCh:
				return
			}
		}
	}()
}

// StopCleanup signals the cleanup goroutine to exit.
func (sm *SessionManager) StopCleanup() {
	close(sm.stopCh)
}

func (sm *SessionManager) cleanup() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	now := time.Now()
	for id, s := range sm.sessions {
		if now.Sub(s.CreatedAt) > sessionAbsoluteTimeout || now.Sub(s.LastAccessAt) > sessionIdleTimeout {
			delete(sm.sessions, id)
		}
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
