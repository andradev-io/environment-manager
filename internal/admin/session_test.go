package admin

import (
	"testing"
	"time"
)

func TestSessionCreateAndValidate(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if s.ID == "" || s.CSRFToken == "" {
		t.Fatal("empty session fields")
	}

	got, err := sm.Validate(s.ID)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got.ID != s.ID {
		t.Fatalf("wrong session returned")
	}
}

func TestSessionNotFound(t *testing.T) {
	sm := NewSessionManager()
	_, err := sm.Validate("nonexistent")
	if err != ErrSessionNotFound {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

func TestSessionDestroy(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	sm.Destroy(s.ID)
	_, err = sm.Validate(s.ID)
	if err != ErrSessionNotFound {
		t.Fatalf("expected ErrSessionNotFound after destroy, got %v", err)
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Manually set LastAccessAt to exceed idle timeout.
	sm.mu.Lock()
	sm.sessions[s.ID].LastAccessAt = time.Now().Add(-sessionIdleTimeout - time.Second)
	sm.mu.Unlock()

	_, err = sm.Validate(s.ID)
	if err != ErrSessionExpired {
		t.Fatalf("expected ErrSessionExpired for idle timeout, got %v", err)
	}
}

func TestSessionAbsoluteTimeout(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	sm.mu.Lock()
	sm.sessions[s.ID].CreatedAt = time.Now().Add(-sessionAbsoluteTimeout - time.Second)
	sm.sessions[s.ID].LastAccessAt = time.Now() // recent access
	sm.mu.Unlock()

	_, err = sm.Validate(s.ID)
	if err != ErrSessionExpired {
		t.Fatalf("expected ErrSessionExpired for absolute timeout, got %v", err)
	}
}

func TestSessionCleanup(t *testing.T) {
	sm := NewSessionManager()
	s1, _ := sm.Create()
	s2, _ := sm.Create()

	sm.mu.Lock()
	sm.sessions[s1.ID].LastAccessAt = time.Now().Add(-sessionIdleTimeout - time.Second)
	sm.mu.Unlock()

	sm.cleanup()

	sm.mu.RLock()
	_, has1 := sm.sessions[s1.ID]
	_, has2 := sm.sessions[s2.ID]
	sm.mu.RUnlock()

	if has1 {
		t.Fatal("expired session not cleaned up")
	}
	if !has2 {
		t.Fatal("valid session was removed by cleanup")
	}
}