package admin

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// adminIDMarker is the one-time marker <home>/parent/admin-id-migrated:
// once it exists, EnsureAdminID never binds unbound token records again for
// that home (an older envmgr never touches it).
const adminIDMarker = "admin-id-migrated"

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
//     stays untouched; an id is returned; else a new id is written into it.
//     The creds lock is released here.
//  3. Only when this call wrote the first id and the admin-id-migrated marker
//     does not exist: under the token store's lock every token record without
//     an admin id is bound to the new id, then the marker is created. Tokens
//     made before G were made under the only admin the file has known; the
//     marker makes the binding happen at most once per home, so a token an
//     older envmgr makes later never inherits an admin.
//
// Lock order: the creds lock is always released before the token store's
// lock is taken, and nothing takes the creds lock while holding the token
// store's, so the two can never wait on each other.
func EnsureAdminID(dir string) (string, error) {
	if !CredsPresent(dir) {
		return "", ErrCredsNotExist
	}
	id, wrote, err := ensureAdminIDLocked(dir)
	if err != nil || !wrote {
		return id, err
	}
	marker := filepath.Join(dir, adminIDMarker)
	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		return id, nil // bound once already (or the marker cannot be read: bind nothing)
	}
	beforeTokenBind()
	if _, err := bindUnboundTokens(dir, id); err != nil {
		return "", err
	}
	if err := writeMarker(marker); err != nil {
		return "", err
	}
	return id, nil
}

// ensureAdminIDLocked is step 2 of EnsureAdminID: it holds the creds lock
// only while it reads the file and writes the id.
func ensureAdminIDLocked(dir string) (id string, wrote bool, err error) {
	unlock, err := lockCreds(dir)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	c, err := LoadCreds(dir)
	if err != nil {
		return "", false, err
	}
	if c.AdminID != "" {
		return c.AdminID, false, nil
	}
	if c.AdminID, err = newAdminID(); err != nil {
		return "", false, err
	}
	if err := rewriteCredsLocked(dir, c); err != nil {
		return "", false, err
	}
	return c.AdminID, true, nil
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
