package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// --- helpers shared by the tokens_*_test.go files ---

// useCheapTokenHash swaps the token hash for bcrypt's minimum cost for one
// test, so timing assertions measure the lock rather than the hash (cost 10
// takes over half a second under the race detector).
func useCheapTokenHash(t *testing.T) {
	t.Helper()
	prev := hashTokenSecret
	hashTokenSecret = func(plain []byte) ([]byte, error) {
		return bcrypt.GenerateFromPassword(plain, bcrypt.MinCost)
	}
	t.Cleanup(func() { hashTokenSecret = prev })
}

// onTokenCompare counts the bcrypt compares Authenticate makes and runs fn
// (when not nil) before each one. A compare happens after Authenticate's
// lock-free read and before its lastUsedAt write, so fn lands in exactly
// that window.
func onTokenCompare(t *testing.T, fn func()) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	prev := compareTokenHash
	compareTokenHash = func(hash, plain []byte) error {
		n.Add(1)
		if fn != nil {
			fn()
		}
		return prev(hash, plain)
	}
	t.Cleanup(func() { compareTokenHash = prev })
	return &n
}

// shortenTokensLockWait makes create and revoke give up on a held lock fast.
func shortenTokensLockWait(t *testing.T, d time.Duration) {
	t.Helper()
	prev := tokensLockWait
	tokensLockWait = d
	t.Cleanup(func() { tokensLockWait = prev })
}

func mustCreateToken(t *testing.T, dir, name string) string {
	t.Helper()
	plain, _, err := CreateToken(dir, name, []string{"read"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateToken(%q): %v", name, err)
	}
	return plain
}

func readTokensBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, tokensFile))
	if err != nil {
		t.Fatalf("read tokens.json: %v", err)
	}
	return b
}

// storedTokens returns the records in tokens.json by name.
func storedTokens(t *testing.T, dir string) map[string]TokenRecord {
	t.Helper()
	var list []TokenRecord
	if err := json.Unmarshal(readTokensBytes(t, dir), &list); err != nil {
		t.Fatalf("parse tokens.json: %v", err)
	}
	out := map[string]TokenRecord{}
	for _, r := range list {
		out[r.Name] = r
	}
	return out
}

// expireStoredToken rewrites name's record on disk so it expired a minute
// ago, as if its date had passed.
func expireStoredToken(t *testing.T, dir, name string) {
	t.Helper()
	var list []TokenRecord
	if err := json.Unmarshal(readTokensBytes(t, dir), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range list {
		if list[i].Name == name {
			list[i].ExpiresAt = time.Now().Add(-time.Minute).UTC()
			found = true
		}
	}
	if !found {
		t.Fatalf("no stored token %q", name)
	}
	b, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, tokensFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeAgedFile writes path dated age in the past, like a lock left behind
// by a holder that died.
func writeAgedFile(t *testing.T, path, content string, age time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func assertGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s left behind (stat: %v)", filepath.Base(path), err)
	}
}

func assertFileHolds(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s holds %q (%v), want %q", filepath.Base(path), b, err, want)
	}
}

// --- TOK-2: one critical section ---

// CreateToken used to drop expired records through a second acquire of the
// lock it already held: with an expired record on disk it waited 10 s on
// itself and failed. Both a new name and the expired record's own name must
// go through at once, and the expired record leaves the file in that write.
func TestCreateTokenWithExpiredRecordReturnsPromptly(t *testing.T) {
	useCheapTokenHash(t)
	for _, name := range []string{"fresh", "old"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mustCreateToken(t, dir, "old")
			mustCreateToken(t, dir, "live")
			expireStoredToken(t, dir, "old")

			start := time.Now()
			_, rec, err := CreateToken(dir, name, []string{"read"}, time.Now().Add(time.Hour))
			if err != nil {
				t.Fatalf("CreateToken(%q) with an expired record on disk: %v", name, err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("CreateToken(%q) took %v with an expired record on disk", name, d)
			}
			stored := storedTokens(t, dir)
			if _, ok := stored["live"]; !ok {
				t.Fatal("the active token was lost")
			}
			if got, ok := stored[name]; !ok || got.Hash != rec.Hash {
				t.Fatalf("new token %q not stored", name)
			}
			if old, ok := stored["old"]; ok && old.Expired(time.Now()) {
				t.Fatal("the expired record was not dropped by the write")
			}
			assertGone(t, filepath.Join(dir, tokensLockFile))
		})
	}
}

// --- TOK-1 (ListTokens half): reads never write ---

func TestListTokensNeverWrites(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	mustCreateToken(t, dir, "a")
	mustCreateToken(t, dir, "b")
	expireStoredToken(t, dir, "a")
	before := readTokensBytes(t, dir)

	list, err := ListTokens(dir)
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	if len(list) != 1 || list[0].Name != "b" {
		t.Fatalf("ListTokens = %+v, want only b", list)
	}
	if after := readTokensBytes(t, dir); !bytes.Equal(before, after) {
		t.Fatal("ListTokens rewrote tokens.json")
	}
	assertGone(t, filepath.Join(dir, tokensLockFile))
}

// --- TOK-4, TOK-7, CLI-08: the lock ---

// A lock (and a break guard) left by holders that died is broken, and the
// operation goes through at once.
func TestStaleTokensLockIsBroken(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	lock := filepath.Join(dir, tokensLockFile)
	writeAgedFile(t, lock, "4242 crashed-holder", time.Hour)
	writeAgedFile(t, lock+tokensLockBreak, "", time.Hour)

	start := time.Now()
	mustCreateToken(t, dir, "a")
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("CreateToken took %v behind a stale lock", d)
	}
	assertGone(t, lock)
	assertGone(t, lock+tokensLockBreak)
}

// Two waiters can see the same stale lock. The first breaks it and takes a
// fresh lock; the second, getting the break guard only after that, must check
// staleness again and leave the fresh lock alone: removing it would let the
// second waiter take the lock too, and one of the two saves would then be
// refused for a lock it never lost.
func TestStaleTokensLockBreakRechecksUnderTheGuard(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, tokensLockFile)
	writeAgedFile(t, lock, "4242 crashed-holder", time.Hour)
	ran := false
	prev := afterTokensBreakGuard
	afterTokensBreakGuard = func() {
		ran = true
		// The first waiter's lock: written now, so it is not stale.
		if err := os.WriteFile(lock, []byte("4243 first-waiter"), 0o600); err != nil {
			t.Errorf("put the first waiter's lock in place: %v", err)
		}
	}
	t.Cleanup(func() { afterTokensBreakGuard = prev })

	if breakStaleTokensLock(lock) {
		t.Error("breakStaleTokensLock removed a lock that was fresh when it held the guard")
	}
	if !ran {
		t.Fatal("breakStaleTokensLock never took its guard for a stale lock")
	}
	assertFileHolds(t, lock, "4243 first-waiter")
	assertGone(t, lock+tokensLockBreak)
}

// A live holder's lock is never broken or removed: writers wait for it and
// then fail with nothing written.
func TestTokenWritersWaitForAHeldLock(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	mustCreateToken(t, dir, "a")
	before := readTokensBytes(t, dir)
	lock := filepath.Join(dir, tokensLockFile)
	if err := os.WriteFile(lock, []byte("4242 live-holder"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortenTokensLockWait(t, 200*time.Millisecond)

	if err := RevokeToken(dir, "a"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("RevokeToken behind a held lock: %v", err)
	}
	if _, _, err := CreateToken(dir, "b", []string{"read"}, time.Now().Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("CreateToken behind a held lock: %v", err)
	}
	if after := readTokensBytes(t, dir); !bytes.Equal(before, after) {
		t.Fatal("a write went through a held lock")
	}
	assertFileHolds(t, lock, "4242 live-holder")

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := RevokeToken(dir, "a"); err != nil {
		t.Fatalf("RevokeToken after the holder left: %v", err)
	}
}

// The lastUsedAt write is best effort on the request path: a busy lock costs
// the request at most about lastUsedLockWait, the request still succeeds and
// the holder's lock and the file stay untouched.
func TestLastUsedUpdateSkipsABusyLock(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	plain := mustCreateToken(t, dir, "a")
	before := readTokensBytes(t, dir)
	lock := filepath.Join(dir, tokensLockFile)
	if err := os.WriteFile(lock, []byte("4242 live-holder"), 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	rec, err := Authenticate(dir, plain)
	if err != nil || rec.Name != "a" {
		t.Fatalf("Authenticate behind a busy lock: %+v, %v", rec, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Authenticate waited %v for a busy lock (budget %v)", d, lastUsedLockWait)
	}
	if after := readTokensBytes(t, dir); !bytes.Equal(before, after) {
		t.Fatal("lastUsedAt written through a held lock")
	}
	assertFileHolds(t, lock, "4242 live-holder")

	// Once the lock is free, the use is recorded.
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if rec, err := Authenticate(dir, plain); err != nil || rec.LastUsedAt == nil {
		t.Fatalf("Authenticate with a free lock: %+v, %v", rec, err)
	}
	if storedTokens(t, dir)["a"].LastUsedAt == nil {
		t.Fatal("lastUsedAt not stored once the lock was free")
	}
}

// holdUnremovableStaleLock leaves at path a lock that looks stale but cannot
// be removed: on Windows a file another handle holds open, elsewhere a
// non-empty directory.
func holdUnremovableStaleLock(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if runtime.GOOS == "windows" {
		writeAgedFile(t, path, "4242 crashed-holder", time.Hour)
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "held"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// A stale lock that cannot be removed used to be retried with no sleep and
// no deadline: the writer spun forever. It must be waited on like a held
// lock and end in the locked error.
func TestUnremovableStaleTokensLockIsWaitedOn(t *testing.T) {
	dir := t.TempDir()
	holdUnremovableStaleLock(t, filepath.Join(dir, tokensLockFile))
	shortenTokensLockWait(t, 300*time.Millisecond)

	done := make(chan error, 1)
	go func() { done <- RevokeToken(dir, "a") }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "lock") {
			t.Fatalf("RevokeToken behind an unremovable stale lock: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RevokeToken never returned: it spins on a stale lock it cannot remove")
	}
}

// A holder whose lock was broken and taken over (it was paused past the
// stale age) must not write over the new holder's changes, and its release
// must leave the new holder's lock in place.
func TestTokenWriteRefusedAfterLockWasTakenOver(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	mustCreateToken(t, dir, "a")
	before := readTokensBytes(t, dir)

	err := withTokensLock(dir, tokensLockWait, func(tx tokensTx) error {
		list, err := tx.load()
		if err != nil {
			return err
		}
		if err := os.WriteFile(tx.lock, []byte("4242 next-holder"), 0o600); err != nil {
			return err
		}
		return tx.save(list[:0])
	})
	if err == nil || !strings.Contains(err.Error(), "broken as stale") {
		t.Fatalf("save after a takeover: %v", err)
	}
	if after := readTokensBytes(t, dir); !bytes.Equal(before, after) {
		t.Fatal("a holder that lost its lock wrote tokens.json")
	}
	assertFileHolds(t, filepath.Join(dir, tokensLockFile), "4242 next-holder")
}

// Windows refuses to rename over a file another process has open, such as a
// hub reading tokens.json to authenticate a request; the write retries
// instead of failing (on other systems the rename never conflicts).
func TestTokenWriteRetriesWhileTheFileIsOpen(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	mustCreateToken(t, dir, "a")
	mustCreateToken(t, dir, "b")
	reader, err := os.Open(filepath.Join(dir, tokensFile))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- RevokeToken(dir, "a") }()
	time.Sleep(150 * time.Millisecond)
	reader.Close()

	if err := <-done; err != nil {
		t.Fatalf("RevokeToken while a reader had tokens.json open: %v", err)
	}
	stored := storedTokens(t, dir)
	if _, ok := stored["a"]; ok {
		t.Fatal("token a not revoked")
	}
	if _, ok := stored["b"]; !ok {
		t.Fatal("token b lost")
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, tokensFile+".*.tmp")); len(tmp) != 0 {
		t.Fatalf("temp files left behind: %v", tmp)
	}
}

// Windows refuses to open tokens.json at the instant a writer renames over
// it, the failure commit 1935ec7 fixed for agents.json: a request checking a
// valid token while another request, the panel or `envmgr parent token`
// rewrites the file must not get a 401, so the lock-free read retries.
func TestAuthenticateWhileTokensAreRewritten(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	plain := mustCreateToken(t, dir, "a")
	// A first use records lastUsedAt, so the checks below never write: the
	// rewrites are the only writer.
	if _, err := Authenticate(dir, plain); err != nil {
		t.Fatal(err)
	}
	stop, started, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			rec, err := Authenticate(dir, plain)
			if err == nil && rec.Name != "a" {
				err = fmt.Errorf("authenticated as %q", rec.Name)
			}
			if err != nil {
				done <- err
				return
			}
			if i == 0 {
				close(started)
			}
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
		}
	}()
	// The rewrites start once a check has run, so the two always overlap.
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("Authenticate before the rewrites: %v", err)
	}
	for i := 0; i < 200; i++ {
		err := withTokensLock(dir, tokensLockWait, func(tx tokensTx) error {
			list, err := tx.load()
			if err != nil {
				return err
			}
			return tx.save(list)
		})
		if err != nil {
			t.Errorf("rewrite %d: %v", i, err)
			break
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("Authenticate while tokens.json was rewritten: %v", err)
	}
}

// On Windows, creating tokens.lock while the previous holder's file is still
// being deleted answers "access denied": that means busy, not broken, so
// writers contending for the lock all get it in turn.
func TestTokensLockUnderContention(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Go(func() {
			for i := 0; i < 100; i++ {
				if err := withTokensLock(dir, tokensLockWait, func(tokensTx) error { return nil }); err != nil {
					t.Errorf("writer %d, lock %d: %v", g, i, err)
					return
				}
			}
		})
	}
	wg.Wait()
	assertGone(t, filepath.Join(dir, tokensLockFile))
}

// --- TOK-1: concurrent writers never lose each other's changes ---

// Authenticate (first use, so it writes lastUsedAt), RevokeToken and
// CreateToken run at once, several rounds: the revoked tokens stay revoked,
// the created ones stay, and every untouched token still authenticates.
func TestTokenStoreConcurrentAuthRevokeCreate(t *testing.T) {
	useCheapTokenHash(t)
	for round := 0; round < 5; round++ {
		dir := t.TempDir()
		users := map[string]string{}
		for i := 0; i < 4; i++ {
			name := fmt.Sprintf("user%d", i)
			users[name] = mustCreateToken(t, dir, name)
			mustCreateToken(t, dir, fmt.Sprintf("gone%d", i))
		}
		errs := make(chan error, 16)
		var wg sync.WaitGroup
		for name, plain := range users {
			wg.Go(func() {
				if _, err := Authenticate(dir, plain); err != nil {
					errs <- fmt.Errorf("Authenticate(%s): %w", name, err)
				}
			})
		}
		for i := 0; i < 4; i++ {
			wg.Go(func() {
				if err := RevokeToken(dir, fmt.Sprintf("gone%d", i)); err != nil {
					errs <- err
				}
			})
			wg.Go(func() {
				if _, _, err := CreateToken(dir, fmt.Sprintf("new%d", i), []string{"read"}, time.Now().Add(time.Hour)); err != nil {
					errs <- err
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Errorf("round %d: %v", round, err)
		}
		stored := storedTokens(t, dir)
		for i := 0; i < 4; i++ {
			for _, name := range []string{fmt.Sprintf("user%d", i), fmt.Sprintf("new%d", i)} {
				if _, ok := stored[name]; !ok {
					t.Errorf("round %d: %s vanished", round, name)
				}
			}
			if _, ok := stored[fmt.Sprintf("gone%d", i)]; ok {
				t.Errorf("round %d: revoked gone%d came back", round, i)
			}
		}
		assertGone(t, filepath.Join(dir, tokensLockFile))
	}
}
