package profile

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	helperDirEnv    = "ENVMGR_TEST_LOCK_HELPER_DIR"
	helperPrefixEnv = "ENVMGR_TEST_LOCK_HELPER_PREFIX"
	helperCount     = 25
)

// TestLockHelperProcess is the body of the child processes started by
// TestStoreLockAcrossProcesses; it does nothing in a normal run.
func TestLockHelperProcess(t *testing.T) {
	dir := os.Getenv(helperDirEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	s := &Store{Dir: dir}
	prefix := os.Getenv(helperPrefixEnv)
	for i := 0; i < helperCount; i++ {
		if err := s.SetVar("dev", fmt.Sprintf("%s_%d", prefix, i), "v"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStoreLockAcrossProcesses(t *testing.T) {
	s := newStore(t)
	var cmds []*exec.Cmd
	for _, prefix := range []string{"P1", "P2"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(), helperDirEnv+"="+s.Dir, helperPrefixEnv+"="+prefix)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for i := 0; i < helperCount; i++ {
		if err := s.SetSecret("dev", "S_"+strconv.Itoa(i), gopassRef); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("helper: %v", err)
		}
	}
	p, err := s.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Vars) != 2*helperCount || len(p.Secrets) != helperCount {
		t.Fatalf("lost updates: %d vars, %d secrets", len(p.Vars), len(p.Secrets))
	}
	if _, err := os.Stat(s.lockPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock left behind: %v", err)
	}
}

func TestStoreLockConcurrentWriters(t *testing.T) {
	s := newStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 60)
	for i := 0; i < 30; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			errs <- s.SetVar("dev", "V_"+strconv.Itoa(i), "v")
		}(i)
		go func(i int) {
			defer wg.Done()
			errs <- s.SetSecret("dev", "S_"+strconv.Itoa(i), gopassRef)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	p, _ := s.Get("dev")
	if len(p.Vars) != 30 || len(p.Secrets) != 30 {
		t.Fatalf("lost updates: %d vars, %d secrets", len(p.Vars), len(p.Secrets))
	}
}

func shortLockWait(t *testing.T) {
	t.Helper()
	old := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = old })
}

func ageFile(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-2 * lockStaleAfter)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestStoreLockHeldAndStale(t *testing.T) {
	shortLockWait(t)
	s := newStore(t)
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A live holder: writers give up with ErrLocked and change nothing.
	if err := os.WriteFile(s.lockPath(), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetVar("dev", "A", "1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("held lock: %v", err)
	}
	if _, err := s.Get("dev"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("written under a held lock: %v", err)
	}
	if b, _ := os.ReadFile(s.lockPath()); string(b) != "other" {
		t.Fatal("someone else's lock was removed")
	}
	// The holder died: its lock is old and is broken.
	ageFile(t, s.lockPath())
	if err := s.SetVar("dev", "A", "1"); err != nil {
		t.Fatalf("stale lock not broken: %v", err)
	}
	// A break guard left by a dead breaker is cleaned up too.
	if err := os.WriteFile(s.lockPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.lockPath()+breakSuffix, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ageFile(t, s.lockPath())
	ageFile(t, s.lockPath()+breakSuffix)
	if err := s.SetVar("dev", "B", "2"); err != nil {
		t.Fatalf("stale guard not cleaned: %v", err)
	}
	if p, _ := s.Get("dev"); p.Vars["A"] != "1" || p.Vars["B"] != "2" {
		t.Fatalf("%+v", p)
	}
}

func TestBreakStaleLockKeepsFreshLock(t *testing.T) {
	s := newStore(t)
	_ = os.MkdirAll(s.Dir, 0o700)
	// A fresh lock (a new holder that replaced a stale one) is never broken,
	// even by a waiter that saw the old one.
	if err := os.WriteFile(s.lockPath(), []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	if breakStaleLock(s.lockPath()) {
		t.Fatal("fresh lock broken")
	}
	// Another breaker holds the guard: do not break concurrently.
	ageFile(t, s.lockPath())
	if err := os.WriteFile(s.lockPath()+breakSuffix, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if breakStaleLock(s.lockPath()) {
		t.Fatal("broke the lock while another breaker held the guard")
	}
	// Releasing a lock that is no longer ours leaves the new holder's lock.
	_ = os.Remove(s.lockPath() + breakSuffix)
	if err := os.WriteFile(s.lockPath(), []byte("new holder"), 0o600); err != nil {
		t.Fatal(err)
	}
	releaseLockFile(s.lockPath(), "old holder")
	if b, err := os.ReadFile(s.lockPath()); err != nil || string(b) != "new holder" {
		t.Fatalf("release removed another holder's lock: %q %v", b, err)
	}
}

// A holder paused past lockStaleAfter has its lock broken; another writer
// adds a reference meanwhile. The paused holder's write must fail instead of
// landing over it.
func TestBrokenLockIsNeverWrittenThrough(t *testing.T) {
	s := newStore(t)
	if err := s.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	for _, write := range map[string]func(l Locked, p Profile) error{
		"save":   func(l Locked, p Profile) error { return l.SetVar(p.Name, "B", "2") },
		"delete": func(l Locked, p Profile) error { return l.Delete(p.Name) },
	} {
		err := s.WithLock(func(l Locked) error {
			p, err := l.Get("dev")
			if err != nil {
				return err
			}
			ageFile(t, s.lockPath())
			if err := (&Store{Dir: s.Dir}).SetSecret("dev", "API_KEY", gopassRef); err != nil {
				t.Fatalf("other writer: %v", err)
			}
			return write(l, p)
		})
		if !errors.Is(err, ErrLocked) {
			t.Fatalf("write through a broken lock: %v", err)
		}
		p, err := s.Get("dev")
		if err != nil || p.Secrets["API_KEY"] != gopassRef || p.Vars["B"] != "" {
			t.Fatalf("the other writer's change was lost: %+v %v", p, err)
		}
		if _, err := os.Stat(s.lockPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lock left behind: %v", err)
		}
		if _, err := os.Stat(filepath.Join(s.Dir, "profiles", "dev.json.tmp")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temp file left behind: %v", err)
		}
	}
}

// While held, the lock's mtime is kept fresh so it is never taken for stale.
func TestLockHeartbeatKeepsLockFresh(t *testing.T) {
	old := lockHeartbeat
	lockHeartbeat = 5 * time.Millisecond
	t.Cleanup(func() { lockHeartbeat = old })
	s := newStore(t)
	err := s.WithLock(func(l Locked) error {
		ageFile(t, s.lockPath())
		// Generous: under load the heartbeat goroutine may be scheduled late;
		// the check (the lock becomes fresh while held) is unchanged.
		deadline := time.Now().Add(30 * time.Second)
		for isStale(s.lockPath()) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if isStale(s.lockPath()) {
			t.Fatal("heartbeat did not refresh the lock")
		}
		return l.SetVar("dev", "A", "1")
	})
	if err != nil {
		t.Fatal(err)
	}
	// After release, a lock taken by someone else is not touched.
	if err := os.WriteFile(s.lockPath(), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	ageFile(t, s.lockPath())
	time.Sleep(50 * time.Millisecond)
	if !isStale(s.lockPath()) {
		t.Fatal("a released holder refreshed another holder's lock")
	}
}

// Windows: Go opens files without FILE_SHARE_DELETE, so a reader holding the
// profile open (a prompt hook running Get) makes Save's rename fail for a
// moment. Save retries it.
func TestSaveRetriesRenameWhileAReaderHoldsTheFile(t *testing.T) {
	s := newStore(t)
	if err := s.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(s.Dir, "profiles", "dev.json"))
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		time.Sleep(150 * time.Millisecond)
		f.Close()
	}()
	err = s.SetVar("dev", "A", "2")
	<-closed
	if err != nil {
		t.Fatalf("save while a reader held the file: %v", err)
	}
	if p, _ := s.Get("dev"); p.Vars["A"] != "2" {
		t.Fatalf("%+v", p)
	}
}

func TestWithLockIsOneReadModifyWrite(t *testing.T) {
	s := newStore(t)
	if err := s.SetVar("dev", "N", "0"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.WithLock(func(l Locked) error {
				p, err := l.Get("dev")
				if err != nil {
					return err
				}
				n, _ := strconv.Atoi(p.Vars["N"])
				return l.SetVar("dev", "N", strconv.Itoa(n+1))
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if p, _ := s.Get("dev"); p.Vars["N"] != "20" {
		t.Fatalf("lost increments: N=%s", p.Vars["N"])
	}
	// The lock lives in the store directory, outside profiles/ (List ignores it).
	if filepath.Dir(s.lockPath()) != s.Dir {
		t.Fatalf("lock path %s", s.lockPath())
	}
}
