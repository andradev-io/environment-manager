package remote

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A credential check the hub cannot complete is not a revocation: the child
// must keep running and reconnect once the hub can read its state again.
func TestUnreadableAgentsFileDoesNotRevokeTheChild(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	c.run(t, e)

	path := filepath.Join(e.st.Dir(), agentsFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	// More attempts than the lockout allows: none of them counts as a failure.
	for i := 0; i < 8; i++ {
		_, err := a.Ping(t.Context())
		if StatusOf(err) != http.StatusServiceUnavailable {
			t.Fatalf("ping %d with an unreadable agents file: %v, want HTTP 503", i, err)
		}
	}
	select {
	case err := <-c.done:
		t.Fatalf("the child stopped: %v", err)
	case <-time.After(time.Second):
	}

	if err := writeFileAtomic(path, good); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ping(t.Context()); err != nil {
		t.Fatalf("ping after the file is readable again: %v", err)
	}
	// The child may still be backing off from the failures above.
	waitFor(t, func() bool {
		res, err := e.rh.Hub.Relay(t.Context(), "kid", Job{Op: OpList})
		return err == nil && res.OK
	})
}

// Windows refuses to open a file at the instant it is being replaced. Checking
// an agent while another command rewrites the state must not fail.
func TestAuthenticateWhileStateIsRewritten(t *testing.T) {
	st := NewHubState(t.TempDir())
	secret, _, err := st.CreateInvite("kid", RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, cred, err := st.Enroll(secret, "")
	if err != nil {
		t.Fatal(err)
	}
	agents, err := st.Agents()
	if err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			if _, err := st.AuthenticateAgent(cred); err != nil {
				done <- err
				return
			}
		}
	}()
	for i := 0; i < 200; i++ {
		if err := st.withLock(func() error { return st.writeAgents(agents) }); err != nil {
			t.Errorf("write %d: %v", i, err)
			break
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("authenticate: %v", err)
	}
}

// On Windows the lock file of the previous holder can still be on its way out,
// which answers "access denied": that means busy, not broken.
func TestStateLockUnderContention(t *testing.T) {
	st := NewHubState(t.TempDir())
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if err := st.withLock(func() error { return nil }); err != nil {
					t.Errorf("lock: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
