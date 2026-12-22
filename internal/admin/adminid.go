package admin

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// adminIDMarker is the one-time marker <home>/parent/admin-id-migrated:
// once it exists, EnsureAdminID never binds unbound token records again for
// that home (an older envmgr never touches it).
const adminIDMarker = "admin-id-migrated"

// adminIDPending is <home>/parent/admin-id-bind-pending: it holds the admin
// id that a creds file made before phase G was just given, and it is written
// (under the creds lock) before that id, so a binding that failed after the
// id was written (the token store busy, tokens.json unreadable, a crash) is
// retried by the next EnsureAdminID. Only EnsureAdminID writes it, and only
// for a pre-G file, so a creds file made by G never binds anything.
const adminIDPending = "admin-id-bind-pending"

// errNoAdminID means admin-creds.json holds no admin id.
var errNoAdminID = errors.New("admin-creds.json holds no admin id")

// CurrentAdminID returns the admin id of <dir>/admin-creds.json, read and
// decoded on every call without a cache (the file is small, and a cache is
// one more way to serve a stale id after a rewrite). On Windows a read that
// meets a sharing violation (a rename in progress) is retried up to 5 times,
// 20 ms apart. A missing, unreadable or undecodable file, or an empty id, is
// "no current id" (an error): the hub then refuses every session and token
// (fail closed).
func CurrentAdminID(dir string) (string, error) {
	c, err := LoadCreds(dir)
	if err != nil {
		return "", err
	}
	if c.AdminID == "" {
		return "", errNoAdminID
	}
	return c.AdminID, nil
}

// beforeTokenBind runs in EnsureAdminID after the creds lock was released
// and before the token store's lock is taken; tests use it to show the lock
// order. Production code never changes it.
var beforeTokenBind = func() {}

// EnsureAdminID returns the current admin id, adding one to a creds file
// made before phase G:
//
//  1. No creds file: ErrCredsNotExist (there is no admin).
//  2. Under the creds lock (ErrCredsBusy when it is not free within 2 s) the
//     file is read again: vanished meanwhile is ErrCredsNotExist and nothing
//     is written (never recreated); an undecodable file returns its error and
//     stays untouched; an id is returned; else a new id is made and, when the
//     admin-id-migrated marker does not exist, first written to the pending
//     marker admin-id-bind-pending, then into the file. The creds lock is
//     released here.
//  3. Whenever the pending marker exists (whichever call wrote it): when the
//     admin-id-migrated marker exists, or the pending id is not the current
//     id (admin init replaced the file meanwhile), the pending marker is
//     dropped and nothing is bound; else, under the token store's lock,
//     every token record without an admin id is bound to the current id,
//     then admin-id-migrated is created and the pending marker removed.
//     Tokens made before G were made under the only admin the file has
//     known; the marker makes the binding happen at most once per home, so a
//     token an older envmgr makes later never inherits an admin. A binding
//     that fails leaves the pending marker, so the next call binds.
//
// Lock order: the creds lock is always released before the token store's
// lock is taken, and nothing takes the creds lock while holding the token
// store's, so the two can never wait on each other.
func EnsureAdminID(dir string) (string, error) {
	if !CredsPresent(dir) {
		return "", ErrCredsNotExist
	}
	id, err := ensureAdminIDLocked(dir)
	if err != nil {
		return id, err
	}
	if err := bindPending(dir); err != nil {
		return "", err
	}
	return id, nil
}

// bindPending is step 3 of EnsureAdminID. A pending marker that cannot be
// read binds nothing now and stays for the next call.
func bindPending(dir string) error {
	pendingPath := filepath.Join(dir, adminIDPending)
	b, err := os.ReadFile(pendingPath)
	if err != nil {
		return nil // none pending (or unreadable: bind nothing)
	}
	marker := filepath.Join(dir, adminIDMarker)
	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return dropPending(pendingPath) // bound once already
		}
		return nil // the marker cannot be read: bind nothing
	}
	pending := strings.TrimSpace(string(b))
	cur, err := CurrentAdminID(dir)
	if err != nil || pending == "" || pending != cur {
		if err == nil {
			// The file was replaced (admin init) since the id was written:
			// a G-made file never binds.
			return dropPending(pendingPath)
		}
		return nil
	}
	beforeTokenBind()
	if _, err := bindUnboundTokens(dir, cur); err != nil {
		return err
	}
	if err := writeMarker(marker); err != nil {
		return err
	}
	return dropPending(pendingPath)
}

// dropPending removes the pending marker; one already gone is fine.
func dropPending(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ensureAdminIDLocked is step 2 of EnsureAdminID: it holds the creds lock
// only while it reads the file and writes the pending marker and the id.
func ensureAdminIDLocked(dir string) (string, error) {
	unlock, err := lockCreds(dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	c, err := LoadCreds(dir)
	if err != nil {
		return "", err
	}
	if c.AdminID != "" {
		return c.AdminID, nil
	}
	if c.AdminID, err = newAdminID(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(dir, adminIDMarker)); errors.Is(err, fs.ErrNotExist) {
		if err := writePending(dir, c.AdminID); err != nil {
			return "", err
		}
	}
	if err := rewriteCredsLocked(dir, c); err != nil {
		return "", err
	}
	return c.AdminID, nil
}

// writePending writes id to the pending marker through a random temp file
// renamed over it (0600), so a crash never leaves a torn id.
func writePending(dir, id string) error {
	suffix, err := randomHex(8)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, adminIDPending+"."+suffix+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(id + "\n")
	serr := f.Sync()
	if err := errors.Join(werr, serr, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := renameWithRetry(tmp, filepath.Join(dir, adminIDPending)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeMarker creates the empty one-time marker (0600); one that exists
// already is fine.
func writeMarker(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}
