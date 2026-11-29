package profile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// The store lock is a lock file created with O_EXCL, like the hosts-file lock
// (internal/hosts) and the hub state lock (internal/remote). It serializes
// every write of every envmgr process on this store: a running agent and a
// local command are different processes.
const (
	lockFileName   = "profiles.lock"
	breakSuffix    = ".break"
	lockStaleAfter = 30 * time.Second
	lockPoll       = 10 * time.Millisecond
	releaseRetries = 50
)

// lockWait is how long a writer waits for another envmgr process (a variable
// so tests can shorten it).
var lockWait = 10 * time.Second

// lockHeartbeat is how often a holder refreshes the lock file's mtime, so a
// lock held longer than lockStaleAfter is not taken for a dead holder's (a
// variable so tests can shorten it).
var lockHeartbeat = lockStaleAfter / 3

// ErrLocked means another envmgr process holds the profile store lock.
var ErrLocked = errors.New("the profile store is locked by another envmgr process")

// Locked is the store seen from inside WithLock: the same operations, without
// taking the lock again. Calling the Store's own write methods from inside
// WithLock would wait for the lock it already holds, so use these instead.
type Locked struct {
	s     *Store
	token string
}

// WithLock runs fn while holding the store lock, so a read-modify-write in fn
// cannot interleave with any other envmgr write to this store.
func (s *Store) WithLock(fn func(l Locked) error) error {
	token, release, err := s.acquireLock()
	if err != nil {
		return err
	}
	defer release()
	return fn(Locked{s: s, token: token})
}

func (s *Store) lockPath() string { return filepath.Join(s.Dir, lockFileName) }

// owns returns an ErrLocked error unless the lock file still holds this
// holder's token. A holder paused past lockStaleAfter (sleep, VM pause,
// debugger) can have its lock broken and taken by another writer; every
// write checks this first so it never lands over that writer's changes.
func (l Locked) owns() error {
	path := l.s.lockPath()
	if b, err := os.ReadFile(path); err == nil && string(b) == l.token {
		return nil
	}
	return fmt.Errorf("%w: this command's lock %s was broken as stale (was the process paused?); nothing was written, run it again", ErrLocked, path)
}

func (s *Store) acquireLock() (string, func(), error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", nil, err
	}
	path := s.lockPath()
	token, err := newLockToken()
	if err != nil {
		return "", nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		created, err := createLockFile(path, token)
		if created {
			stop := startHeartbeat(path, token)
			return token, func() { stop(); releaseLockFile(path, token) }, nil
		}
		if err != nil && !transientLockError(err) {
			return "", nil, fmt.Errorf("profile store lock %s: %w", path, err)
		}
		if breakStaleLock(path) {
			continue
		}
		if time.Now().After(deadline) {
			return "", nil, lockTimeoutError(path, err)
		}
		time.Sleep(lockPoll)
	}
}

// startHeartbeat refreshes the lock's mtime every lockHeartbeat until the
// returned stop is called (stop waits for the refresher to end).
func startHeartbeat(path, token string) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	ticker := time.NewTicker(lockHeartbeat)
	go func() {
		defer close(finished)
		defer ticker.Stop()
		for nextBeat(done, ticker.C) {
			touchIfOwned(path, token)
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// nextBeat waits for the next tick and reports false once done is closed.
func nextBeat(done <-chan struct{}, tick <-chan time.Time) bool {
	select {
	case <-done:
		return false
	case <-tick:
		return true
	}
}

// touchIfOwned refreshes the lock's mtime while it holds token: a lock broken
// and taken by another holder is left alone.
func touchIfOwned(path, token string) {
	if b, err := os.ReadFile(path); err != nil || string(b) != token {
		return
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

func lockTimeoutError(path string, last error) error {
	if last != nil {
		return fmt.Errorf("profile store lock %s: %w", path, last)
	}
	return fmt.Errorf("%w (lock %s); if no envmgr command is running, delete the lock file", ErrLocked, path)
}

func newLockToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d %s", os.Getpid(), hex.EncodeToString(b)), nil
}

// transientLockError reports whether a failure to create the lock file may
// clear by itself: on Windows a lock file being deleted by its holder fails
// with "access denied" for a moment.
func transientLockError(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
}

// createLockFile reports whether it created path. A busy lock gives (false,
// nil); any other failure is returned.
func createLockFile(path, token string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, werr := f.WriteString(token)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(path)
		return false, errors.Join(werr, cerr)
	}
	return true, nil
}

// releaseLockFile removes the lock only while it still holds this holder's
// token: if it was broken as stale and taken by another process, that
// process's lock stays. Removal is retried because on Windows another process
// may have the file open for a moment.
func releaseLockFile(path, token string) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && string(b) != token) {
		return
	}
	for i := 0; i < releaseRetries; i++ {
		rerr := os.Remove(path)
		if rerr == nil || errors.Is(rerr, os.ErrNotExist) {
			return
		}
		time.Sleep(lockPoll)
	}
}

// breakStaleLock removes a lock whose holder died (older than
// lockStaleAfter) and reports whether it did. Breakers are serialized by a
// second lock file and re-check staleness while holding it, so two waiters
// that both saw the same stale lock cannot remove the fresh lock the first
// one's successor created.
func breakStaleLock(path string) bool {
	if !isStale(path) {
		return false
	}
	guard := path + breakSuffix
	created, _ := createLockFile(guard, "")
	if !created {
		removeStaleGuard(guard)
		return false
	}
	defer os.Remove(guard)
	if !isStale(path) {
		return false
	}
	return os.Remove(path) == nil
}

// removeStaleGuard clears a break guard left by a process that died between
// creating and removing it (a window of a few instructions).
func removeStaleGuard(guard string) {
	if isStale(guard) {
		_ = os.Remove(guard)
	}
}

func isStale(path string) bool {
	st, err := os.Stat(path)
	return err == nil && time.Since(st.ModTime()) > lockStaleAfter
}
