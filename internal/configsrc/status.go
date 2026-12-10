package configsrc

import (
	"errors"
	"time"
)

// Fetch status (phase G, G3): one file per credential-store account,
// <dir>/cache/config/<hash>.status.json (0600), where dir is the envmgr home
// (profile.Store.Dir, Cache.Dir) and <hash> the first 16 hex characters of
// SHA-256 over "status\n" + the account. It holds codes, times and the login
// record, never a key, a value or a server text. Only the person's own
// processes write it; the agent reads it for the inventory.
//
// C0 contract: the types, constants and signatures below are fixed; the
// bodies (the files, the entry lock, the case-variant check) are
// wp-cfglocal's. The stubs record nothing and read nothing.

// StatusVersion is the version of the status file this envmgr writes.
const StatusVersion = 1

// Key states: what the last key lookup for an account answered. KeyUnknown
// is never written, only reported.
const (
	KeyStored  = "stored"
	KeyEnv     = "env"
	KeyMissing = "missing"
	KeyUnknown = "unknown"
)

// Key scopes: which lookup answered.
const (
	ScopeEnv    = "env"
	ScopeApp    = "app"
	ScopeServer = "server"
)

// ErrorCodes are the codes a status file and the inventory carry for a
// failed key lookup or fetch.
var ErrorCodes = []string{"no_key", "key_store_error", "unauthorized", "not_found", "bad_request",
	"redirect_refused", "server_error", "unreachable", "timeout", "invalid_response"}

// ErrStatusBusy is what RecordKey and RecordFetch answer when the entry's
// lock is not free within 200 ms; their callers ignore it (bookkeeping
// never fails an activation or a check).
var ErrStatusBusy = errors.New("the config-server status entry is busy")

// Status is one status file.
type Status struct {
	Version int    `json:"version"` // 1
	Account string `json:"account"` // Account(server, app, env), byte for byte; the server alone for a server-wide entry
	// Observed key state: what the last key lookup for this account answered.
	// Written by RecordKey only (activations, `config check`, and `config
	// login`/`logout` for display).
	KeyState string    `json:"keyState"`           // KeyStored | KeyEnv | KeyMissing (never the key)
	KeyScope string    `json:"keyScope,omitempty"` // ScopeApp or ScopeServer, only with KeyStored
	KeyAt    time.Time `json:"keyAt"`              // when that lookup ran
	// Login record: the person saved a key for exactly Account through
	// profileops.SaveAPIKeyIn (`config login`, the wizard). Written by
	// RecordLogin only, cleared by ClearLogin only; RecordKey and RecordFetch
	// never touch these two fields.
	LoginAt     *time.Time `json:"loginAt,omitempty"`
	LoginScope  string     `json:"loginScope,omitempty"` // ScopeApp in an app/env entry, ScopeServer in a server-wide entry
	LastOkAt    *time.Time `json:"lastOkAt,omitempty"`   // last successful fetch
	LastError   string     `json:"lastError,omitempty"`  // one of ErrorCodes, "" after a success
	LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
}

// ErrorCode maps Fetch and key lookup errors to ErrorCodes; "" for nil and
// for context.Canceled. Remote calls RecordFetch only when err == nil or
// ErrorCode(err) != "", so a cancellation is never recorded as a success.
//
// C0 contract: the mapping is wp-cfglocal's (errcode.go); the stub answers "".
func ErrorCode(err error) string {
	_ = err
	return ""
}

// RecordKey updates only the observed key fields of the app/env entry of
// (server, app, env); state KeyEnv stores no scope. It waits at most 200 ms
// for the entry's lock and answers ErrStatusBusy otherwise.
func RecordKey(dir, server, app, env, state, scope string, at time.Time) error {
	_, _, _, _, _, _, _ = dir, server, app, env, state, scope, at
	return nil
}

// RecordLogin sets LoginAt = at and LoginScope (ScopeApp when app and env are
// set, else ScopeServer, written to the server-wide entry), and records the
// key as stored for display. It waits up to wait for the entry's lock.
func RecordLogin(dir, server, app, env string, at time.Time, wait time.Duration) error {
	_, _, _, _, _, _ = dir, server, app, env, at, wait
	return nil
}

// ClearLogin clears both login fields of that one entry and records
// KeyMissing at at. It waits up to wait for the entry's lock.
func ClearLogin(dir, server, app, env string, at time.Time, wait time.Duration) error {
	_, _, _, _, _, _ = dir, server, app, env, at, wait
	return nil
}

// RecordFetch updates only the fetch fields: code "" sets LastOkAt = at and
// clears LastError; any other code sets LastError and LastErrorAt and keeps
// LastOkAt. It waits at most 200 ms for the entry's lock and answers
// ErrStatusBusy otherwise.
func RecordFetch(dir, server, app, env string, at time.Time, code string) error {
	_, _, _, _, _, _ = dir, server, app, env, at, code
	return nil
}

// ReadStatus returns the app/env entry; false for a missing, unreadable or
// version > 1 file, or one whose Account is not Account(server, app, env)
// byte for byte.
func ReadStatus(dir, server, app, env string) (Status, bool) {
	_, _, _, _ = dir, server, app, env
	return Status{}, false
}

// ReadServerStatus returns the server-wide entry; the same false cases
// (Account must equal server).
func ReadServerStatus(dir, server string) (Status, bool) {
	_, _ = dir, server
	return Status{}, false
}

// LoginRecorded is the exact-account gate of a parent-set source: the
// app/env entry exists, its Account equals Account(server, app, env) byte
// for byte, LoginAt is set and LoginScope is ScopeApp; and no other entry
// holds a login record whose Account equals this one under strings.EqualFold
// but not byte for byte (at most 1000 entries read; more answers false).
// It fails closed.
//
// C0 contract: the stub answers false (the gate is closed).
func LoginRecorded(dir, server, app, env string) bool {
	_, _, _, _ = dir, server, app, env
	return false
}
