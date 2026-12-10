package admin

import "errors"

// adminIDMarker is the one-time marker <home>/parent/admin-id-migrated:
// once it exists, EnsureAdminID never binds unbound token records again for
// that home (an older envmgr never touches it).
const adminIDMarker = "admin-id-migrated"

// errNoAdminID means admin-creds.json holds no admin id.
var errNoAdminID = errors.New("admin-creds.json holds no admin id")

// CurrentAdminID returns the admin id of <dir>/admin-creds.json, read on
// every call without a cache. A missing, unreadable or undecodable file, or
// an empty id, is "no current id" (an error): the hub then refuses every
// session and token (fail closed).
//
// C0 contract: the Windows sharing-violation retry is wp-auth's; the stub
// reads the file once.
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

// EnsureAdminID returns the current admin id, adding one to a creds file
// made before phase G and, once per home (the admin-id-migrated marker),
// binding every token record without an admin id to it. No creds file
// answers ErrCredsNotExist.
//
// C0 contract: the migration (lock, write, token binding, marker) is
// wp-auth's; the stub writes nothing and returns the stored id, "" for a
// file made before G.
func EnsureAdminID(dir string) (string, error) {
	c, err := LoadCreds(dir)
	if err != nil {
		return "", err
	}
	return c.AdminID, nil
}
