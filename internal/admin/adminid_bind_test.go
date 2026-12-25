package admin

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// gHoldTokensLock holds the token store's lock until the returned function
// runs, with tokensLockWait shortened so a binding gives up quickly.
func gHoldTokensLock(t *testing.T, dir string) func() {
	t.Helper()
	prevWait := tokensLockWait
	tokensLockWait = 50 * time.Millisecond
	t.Cleanup(func() { tokensLockWait = prevWait })
	held := make(chan struct{})
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = withTokensLock(dir, time.Second, func(tokensTx) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	return func() {
		close(done)
		<-finished
	}
}

func gExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// Review finding (gate review, finding 1): a binding that failed after the
// id was written (the token store's lock busy) used to be lost for good,
// because the next call had not written the id itself. The pending marker
// makes the next call bind.
func TestEnsureAdminIDRetriesAFailedBinding(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t))
	gTokens(t, dir, map[string]string{"ci": ""})
	release := gHoldTokensLock(t, dir)
	if _, err := EnsureAdminID(dir); err == nil {
		release()
		t.Fatal("the first EnsureAdminID did not fail on the busy token lock")
	}
	release()
	first, err := CurrentAdminID(dir)
	if err != nil {
		t.Fatalf("the id was not written before the binding: %v", err)
	}
	if !gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("no pending marker after the failed binding")
	}
	id, err := EnsureAdminID(dir)
	if err != nil || id != first {
		t.Fatalf("second run: %q %v (first id %q)", id, err, first)
	}
	if got := gTokenIDs(t, dir); got["ci"] != id {
		t.Fatalf("the pre-G token was never bound after a failed first binding: %v (current %q)", got, id)
	}
	if !gExists(t, filepath.Join(dir, adminIDMarker)) {
		t.Fatal("no migrated marker")
	}
	if gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("the pending marker was left behind")
	}
}

// A crash between writing the id and binding leaves the pending marker
// naming the current id: the next start binds.
func TestEnsureAdminIDBindsAfterACrash(t *testing.T) {
	dir := t.TempDir()
	m := gPreG(t)
	m["adminId"] = "0123456789abcdef0123456789abcdef"
	gWriteRaw(t, dir, m)
	if err := writePending(dir, "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	gTokens(t, dir, map[string]string{"ci": "", "other": "ffffffffffffffffffffffffffffffff"})
	if id, err := EnsureAdminID(dir); err != nil || id != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("%q %v", id, err)
	}
	if got := gTokenIDs(t, dir); got["ci"] != "0123456789abcdef0123456789abcdef" || got["other"] != "ffffffffffffffffffffffffffffffff" {
		t.Fatalf("binding: %v", got)
	}
	if !gExists(t, filepath.Join(dir, adminIDMarker)) || gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("markers not settled")
	}
}

// A pending marker naming an id that is no longer current (admin init
// --force replaced the file before the binding was retried) is dropped and
// binds nothing: a file made by G never binds.
func TestEnsureAdminIDDropsPendingForAReplacedFile(t *testing.T) {
	dir := t.TempDir()
	gWriteRaw(t, dir, gPreG(t))
	gTokens(t, dir, map[string]string{"ci": ""})
	release := gHoldTokensLock(t, dir)
	_, err := EnsureAdminID(dir)
	release()
	if err == nil {
		t.Fatal("the first EnsureAdminID did not fail on the busy token lock")
	}
	_, c, err := ReinitCreds(dir, "vini", "testpassword123", false)
	if err != nil {
		t.Fatal(err)
	}
	id, err := EnsureAdminID(dir)
	if err != nil || id != c.AdminID {
		t.Fatalf("%q %v (want %q)", id, err, c.AdminID)
	}
	if got := gTokenIDs(t, dir); got["ci"] != "" {
		t.Fatalf("a token was bound to a G-made file: %v", got)
	}
	if gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("the stale pending marker was kept")
	}
	if gExists(t, filepath.Join(dir, adminIDMarker)) {
		t.Fatal("the migrated marker was written without a binding")
	}
}

// Once admin-id-migrated exists a pending marker is dropped without binding,
// and a new id written after a downgrade writes no pending marker.
func TestEnsureAdminIDPendingAfterTheMarker(t *testing.T) {
	dir := t.TempDir()
	m := gPreG(t)
	m["adminId"] = "0123456789abcdef0123456789abcdef"
	gWriteRaw(t, dir, m)
	if err := writePending(dir, "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := writeMarker(filepath.Join(dir, adminIDMarker)); err != nil {
		t.Fatal(err)
	}
	gTokens(t, dir, map[string]string{"late": ""})
	if _, err := EnsureAdminID(dir); err != nil {
		t.Fatal(err)
	}
	if got := gTokenIDs(t, dir); got["late"] != "" {
		t.Fatalf("bound after the marker: %v", got)
	}
	if gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("the pending marker was kept after the migrated marker")
	}
	// A downgrade drops the id: the new id writes no pending marker.
	gWriteRaw(t, dir, gPreG(t))
	if _, err := EnsureAdminID(dir); err != nil {
		t.Fatal(err)
	}
	if gExists(t, filepath.Join(dir, adminIDPending)) {
		t.Fatal("a pending marker was written although the home migrated already")
	}
	if got := gTokenIDs(t, dir); got["late"] != "" {
		t.Fatalf("bound after the downgrade: %v", got)
	}
}
