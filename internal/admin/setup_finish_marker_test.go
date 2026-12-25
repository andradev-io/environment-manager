package admin

import (
	"errors"
	"testing"
	"time"
)

// gSetupAtCodes makes a Setup on dir with one session at the codes stage.
func gSetupAtCodes(t *testing.T, dir string) (*Setup, *SetupSession) {
	t.Helper()
	now := time.Now()
	s, err := NewSetup(SetupOptions{Dir: dir, Enabled: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := s.TakeCode()
	ss, err := s.Start("10.0.0.1", code)
	if err != nil {
		t.Fatal(err)
	}
	s.hashPassword = func(string) (string, error) { return "h", nil }
	if _, err := s.Account(ss, "owner", "testpassword123"); err != nil {
		t.Fatal(err)
	}
	ss.mu.Lock()
	ss.stage = StageCodes
	ss.mu.Unlock()
	return s, ss
}

// gFinishedByAsync runs FinishedBy on another goroutine (as the gate does
// for a repeated finish) and fails when it answers within wait: it must wait
// for the running Finish.
type finishedByResult struct {
	user string
	ok   bool
}

func gFinishedByAsync(t *testing.T, s *Setup, id string, wait time.Duration) <-chan finishedByResult {
	t.Helper()
	out := make(chan finishedByResult, 1)
	go func() {
		u, ok := s.FinishedBy(id)
		out <- finishedByResult{u, ok}
	}()
	select {
	case r := <-out:
		t.Errorf("FinishedBy answered %+v while the session's finish was still writing", r)
		out <- r
	case <-time.After(wait):
	}
	return out
}

// Review finding (gate review, finding 3): the finished marker used to be
// set before create. When another creator won while create waited, a
// repeated finish of this session reaching the gate (admin present) got 200
// signInRequired for this session's username, hiding that someone else
// finished the setup first. The marker is now set only after create
// succeeded, and the gate's FinishedBy waits for the running finish.
func TestSetupFinishMarkerOnlyAfterTheCreate(t *testing.T) {
	dir := t.TempDir()
	s, ss := gSetupAtCodes(t, dir)
	var during <-chan finishedByResult
	var present bool
	_, _, _, err := s.Finish(ss, func(c *AdminCreds) error {
		// Another creator (admin init, a second hub) publishes first.
		if _, _, err := InitCreds(dir, "intruder", "testpassword123"); err != nil {
			t.Fatal(err)
		}
		present = s.AdminPresent()
		// What the gate asks for a repeated finish of this session now.
		during = gFinishedByAsync(t, s, ss.ID, 100*time.Millisecond)
		return CreateCreds(dir, c)
	})
	if !errors.Is(err, ErrAdminExists) {
		t.Fatalf("finish: %v", err)
	}
	if !present {
		t.Fatal("the intruder's admin was not seen")
	}
	if r := <-during; r.ok {
		t.Fatalf("the gate would answer 200 {username:%q, signInRequired:true} although the admin on disk is someone else's", r.user)
	}
	if _, ok := s.FinishedBy(ss.ID); ok {
		t.Fatal("the losing session holds the finished marker")
	}
}

// A repeated finish that reaches the gate while this session's winning
// create runs waits and then gets the marker.
func TestSetupFinishMarkerAfterAWinningCreate(t *testing.T) {
	dir := t.TempDir()
	s, ss := gSetupAtCodes(t, dir)
	var during <-chan finishedByResult
	user, _, _, err := s.Finish(ss, func(c *AdminCreds) error {
		if _, ok := s.FinishedBy("another"); ok {
			t.Error("the marker answered another id")
		}
		during = gFinishedByAsync(t, s, ss.ID, 100*time.Millisecond)
		return CreateCreds(dir, c)
	})
	if err != nil || user != "owner" {
		t.Fatalf("finish: %q %v", user, err)
	}
	if r := <-during; !r.ok || r.user != "owner" {
		t.Fatalf("FinishedBy after the winning create: %+v", r)
	}
}
