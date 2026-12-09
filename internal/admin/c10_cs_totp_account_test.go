package admin

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// C10 #12: the last accepted TOTP step is kept for the admin account (the
// SessionManager), shared by every session and the login: a step is
// accepted once, whatever session claims it.
func TestC10csTOTPStepIsPerAccount(t *testing.T) {
	sm := NewSessionManager()
	a, err := sm.Create()
	if err != nil {
		t.Fatal(err)
	}
	b, err := sm.Create()
	if err != nil {
		t.Fatal(err)
	}
	if !sm.ClaimTOTPStep(a.ID, 100) {
		t.Fatal("first claim of step 100 refused")
	}
	if sm.ClaimTOTPStep(b.ID, 100) {
		t.Fatal("step 100 accepted again in another session")
	}
	if sm.ClaimTOTPStep(b.ID, 99) {
		t.Fatal("an older step accepted in another session")
	}
	if sm.ClaimTOTPStep("no-such-session", 101) {
		t.Fatal("an unknown session claimed a step")
	}
	if !sm.ClaimTOTPStep(b.ID, 101) {
		t.Fatal("a newer step refused in session B (the unknown session must not have taken it)")
	}
	if sm.ClaimTOTPStep(a.ID, 101) {
		t.Fatal("step 101 accepted again in session A")
	}
	if a.LastTOTPStep != 100 || b.LastTOTPStep != 101 {
		t.Fatalf("session steps %d and %d, want 100 and 101", a.LastTOTPStep, b.LastTOTPStep)
	}

	// A login claims its step for the account as it makes the session.
	before := len(sm.sessions)
	if _, err := sm.CreateWithTOTPStep(101); !errors.Is(err, ErrTOTPStepUsed) {
		t.Fatalf("login with a used step: %v, want ErrTOTPStepUsed", err)
	}
	for _, step := range []int64{0, -1} {
		if _, err := sm.CreateWithTOTPStep(step); !errors.Is(err, ErrTOTPStepUsed) {
			t.Fatalf("login with step %d: %v, want ErrTOTPStepUsed", step, err)
		}
	}
	if len(sm.sessions) != before {
		t.Fatalf("refused logins made %d sessions", len(sm.sessions)-before)
	}
	l, err := sm.CreateWithTOTPStep(102)
	if err != nil {
		t.Fatal(err)
	}
	if l.LastTOTPStep != 102 {
		t.Fatalf("login session step %d, want 102", l.LastTOTPStep)
	}
	for _, s := range []*Session{a, b, l} {
		if sm.ClaimTOTPStep(s.ID, 102) {
			t.Fatalf("the login's step accepted again in session %s", s.ID[:8])
		}
	}
	// A recovery-code login claims nothing.
	r, err := sm.Create()
	if err != nil {
		t.Fatal(err)
	}
	if r.LastTOTPStep != 0 {
		t.Fatalf("a plain session starts at step %d", r.LastTOTPStep)
	}
	if !sm.ClaimTOTPStep(r.ID, 103) {
		t.Fatal("a newer step refused in a plain session")
	}
}

// C10 #12: claims of one step from many sessions and logins at once: exactly
// one wins.
func TestC10csTOTPStepConcurrentAcrossSessions(t *testing.T) {
	sm := NewSessionManager()
	ids := make([]string, 16)
	for i := range ids {
		s, err := sm.Create()
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = s.ID
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(2)
		go func(id string) {
			defer wg.Done()
			if sm.ClaimTOTPStep(id, 7) {
				wins.Add(1)
			}
		}(id)
		go func() {
			defer wg.Done()
			if _, err := sm.CreateWithTOTPStep(7); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Fatalf("%d claims of one step won, want 1", n)
	}
}
