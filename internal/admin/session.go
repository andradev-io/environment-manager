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

// Session holds the server-side state for an authenticated admin session.
type Session struct {
	ID           string
	CreatedAt    time.Time
	LastAccessAt time.Time
	CSRFToken    string
	LastTOTPStep int64
}

// SessionManager manages in-memory sessions with automatic cleanup.
type SessionManager struct {
	mu       sync.RWMutex
	sessions map[string]*Session
	stopCh   chan struct{}
}

// NewSessionManager creates a new SessionManager.
func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions: make(map[string]*Session),
		stopCh:   make(chan struct{}),
	}
}

// Create generates a new session with a random ID and CSRF token.
func (sm *SessionManager) Create() (*Session, error) {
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
		CreatedAt:    now,
		LastAccessAt: now,
		CSRFToken:    csrf,
	}
	sm.mu.Lock()
	sm.sessions[id] = s
	sm.mu.Unlock()
	return s, nil
}

// ClaimTOTPStep atomically checks and sets the last consumed TOTP step for
// the session. It returns true exactly once per step value: a replayed code
// (same or older step) loses the race and is refused. Call this BEFORE any
// expensive work (relay, reveal) so a code cannot be used twice concurrently.
func (sm *SessionManager) ClaimTOTPStep(id string, step int64) bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s, ok := sm.sessions[id]
	if !ok {
		return false
	}
	if step <= s.LastTOTPStep {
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
