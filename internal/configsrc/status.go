package configsrc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
)

// Fetch status (phase G, G3): one file per credential-store account,
// <dir>/cache/config/<hash>.status.json (0600), where dir is the envmgr home
// (profile.Store.Dir, Cache.Dir) and <hash> the first 16 hex characters of
// SHA-256 over "status\n" + the account. It holds codes, times and the login
// record, never a key, a value or a server text. Only the person's own
// processes write it; the agent reads it for the inventory.
//
// Every writer is read, change, atomic write (temp file and rename) under
// the entry's own lock, <hash>.status.lock beside the file, so a login record
// is never lost to a concurrent activation's record.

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
	// Written by RecordKey only (activations, `config status`, and `config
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

// statusWait is how long RecordKey and RecordFetch wait for the entry lock.
const statusWait = 200 * time.Millisecond

// maxStatusEntries bounds the case-variant scan of LoginRecorded: with more
// status files than this the gate stays closed.
const maxStatusEntries = 1000

// statusSuffix ends every status file name; statusLockSuffix every lock.
const (
	statusSuffix     = ".status.json"
	statusLockSuffix = ".status.lock"
)

// statusDir is <dir>/cache/config, beside the offline cache.
func statusDir(dir string) string { return filepath.Join(dir, "cache", "config") }

// statusBase is the file name stem of an account's entry: the first 16 hex
// characters of SHA-256 over "status\n" + account (never a cache file name,
// whose hash covers other bytes).
func statusBase(account string) string {
	sum := sha256.Sum256([]byte("status\n" + account))
	return hex.EncodeToString(sum[:8])
}

func statusPath(dir, account string) string {
	return filepath.Join(statusDir(dir), statusBase(account)+statusSuffix)
}

// errNoHome: a status function was given no envmgr home.
var errNoHome = errors.New("no envmgr home for the config-server status")

// errNewerStatus: the entry was written by a newer envmgr; it is left as is.
var errNewerStatus = errors.New("the config-server status entry was written by a newer envmgr")

// RecordKey updates only the observed key fields of the app/env entry of
// (server, app, env); state KeyEnv stores no scope. It waits at most 200 ms
// for the entry's lock and answers ErrStatusBusy otherwise.
func RecordKey(dir, server, app, env, state, scope string, at time.Time) error {
	switch state {
	case KeyStored:
		if scope != ScopeApp && scope != ScopeServer {
			return fmt.Errorf("key state %q needs the scope app or server", state)
		}
	case KeyEnv, KeyMissing:
		scope = ""
	default:
		return fmt.Errorf("unknown key state %q", state)
	}
	return updateStatus(dir, Account(server, app, env), statusWait, func(st *Status) {
		st.KeyState, st.KeyScope, st.KeyAt = state, scope, at.UTC()
	})
}

// RecordLogin sets LoginAt = at and LoginScope (ScopeApp when app and env are
// set, else ScopeServer, written to the server-wide entry), and records the
// key as stored for display. It waits up to wait for the entry's lock.
func RecordLogin(dir, server, app, env string, at time.Time, wait time.Duration) error {
	scope := ScopeApp
	if app == "" && env == "" {
		scope = ScopeServer
	}
	at = at.UTC()
	return updateStatus(dir, Account(server, app, env), wait, func(st *Status) {
		t := at
		st.LoginAt, st.LoginScope = &t, scope
		st.KeyState, st.KeyScope, st.KeyAt = KeyStored, scope, at
	})
}

// ClearLogin clears both login fields of that one entry and records
// KeyMissing at at. It waits up to wait for the entry's lock.
func ClearLogin(dir, server, app, env string, at time.Time, wait time.Duration) error {
	return updateStatus(dir, Account(server, app, env), wait, func(st *Status) {
		st.LoginAt, st.LoginScope = nil, ""
		st.KeyState, st.KeyScope, st.KeyAt = KeyMissing, "", at.UTC()
	})
}

// RecordFetch updates only the fetch fields: code "" sets LastOkAt = at and
// clears LastError (and LastErrorAt); any other code, one of ErrorCodes,
// sets LastError and LastErrorAt and keeps LastOkAt. It waits at most 200 ms
// for the entry's lock and answers ErrStatusBusy otherwise.
func RecordFetch(dir, server, app, env string, at time.Time, code string) error {
	if code != "" && !slices.Contains(ErrorCodes, code) {
		return fmt.Errorf("unknown config-server error code %q", code)
	}
	at = at.UTC()
	return updateStatus(dir, Account(server, app, env), statusWait, func(st *Status) {
		t := at
		if code == "" {
			st.LastOkAt, st.LastError, st.LastErrorAt = &t, "", nil
			return
		}
		st.LastError, st.LastErrorAt = code, &t
	})
}

// ReadStatus returns the app/env entry; false for a missing, unreadable or
// version > 1 file, or one whose Account is not Account(server, app, env)
// byte for byte.
func ReadStatus(dir, server, app, env string) (Status, bool) {
	if dir == "" || app == "" || env == "" {
		return Status{}, false
	}
	return readEntry(dir, Account(server, app, env))
}

// ReadServerStatus returns the server-wide entry; the same false cases
// (Account must equal server).
func ReadServerStatus(dir, server string) (Status, bool) {
	if dir == "" || server == "" {
		return Status{}, false
	}
	return readEntry(dir, Account(server, "", ""))
}

// PersonKeyState is the key state of a source the person set, read from the
// status files (KeyStateOf over its app/env entry and its server's
// server-wide entry). The inventory, `config` jobs and `profile show` all
// judge it this way.
func PersonKeyState(dir, server, app, env string) (state, scope string) {
	a, okApp := ReadStatus(dir, server, app, env)
	srv, okSrv := ReadServerStatus(dir, server)
	return KeyStateOf(a, okApp, srv, okSrv)
}

// KeyStateOf is the rule of design 4.3 for a source the person set: the
// newer (by KeyAt) of its app/env status entry and its server's server-wide
// entry, the server-wide one winning a tie (a stored server-wide key counts
// for every app/env of that server; a server-wide missing only when the
// app/env entry is not newer); KeyUnknown when neither exists. A state or
// scope outside the known lists reads as unknown, or as no scope. It never
// applies to a source a parent set (LoginRecorded is its gate).
func KeyStateOf(app Status, okApp bool, srv Status, okSrv bool) (state, scope string) {
	switch {
	case okSrv && (!okApp || !app.KeyAt.After(srv.KeyAt)):
		switch srv.KeyState {
		case KeyStored:
			return KeyStored, ScopeServer
		case KeyMissing:
			return KeyMissing, ""
		}
		// A server-wide entry holds no other state; read the app/env one.
		if okApp {
			return observedKeyState(app)
		}
		return KeyUnknown, ""
	case okApp:
		return observedKeyState(app)
	}
	return KeyUnknown, ""
}

// observedKeyState is the observed key state of an app/env status entry, the
// scope only with stored and only app or server.
func observedKeyState(st Status) (state, scope string) {
	switch st.KeyState {
	case KeyStored:
		if st.KeyScope == ScopeApp || st.KeyScope == ScopeServer {
			return KeyStored, st.KeyScope
		}
		return KeyStored, ""
	case KeyEnv, KeyMissing:
		return st.KeyState, ""
	}
	return KeyUnknown, ""
}

// LoginRecorded is the exact-account gate of a parent-set source: the
// app/env entry exists, its Account equals Account(server, app, env) byte
// for byte, LoginAt is set and LoginScope is ScopeApp; and no other entry
// holds a login record whose Account equals this one under strings.EqualFold
// but not byte for byte (at most 1000 entries read; more answers false).
// It reads only the login fields: the observed key state, which every
// activation writes, never opens or closes it. It fails closed.
func LoginRecorded(dir, server, app, env string) bool {
	if dir == "" || server == "" || !ValidSegment(app) || !ValidSegment(env) {
		return false
	}
	account := Account(server, app, env)
	st, ok := readEntry(dir, account)
	if !ok || st.LoginAt == nil || st.LoginScope != ScopeApp {
		return false
	}
	return !caseVariantLogin(dir, account)
}

// caseVariantLogin reports whether another entry holds a login record for an
// account that equals account under strings.EqualFold but not byte for byte
// (two such accounts share one Windows Credential Manager target, so the
// stored key may be the other spelling's). Anything it cannot tell answers
// true (the gate stays closed).
func caseVariantLogin(dir, account string) bool {
	entries, err := os.ReadDir(statusDir(dir))
	if err != nil {
		return true
	}
	own := statusBase(account) + statusSuffix
	var names []string
	for _, e := range entries {
		if name := e.Name(); strings.HasSuffix(name, statusSuffix) && name != own {
			names = append(names, name)
		}
	}
	if len(names) >= maxStatusEntries {
		return true
	}
	for _, name := range names {
		b, err := readFileRetry(filepath.Join(statusDir(dir), name))
		if errors.Is(err, os.ErrNotExist) {
			continue // removed meanwhile
		}
		if err != nil {
			return true
		}
		var st Status
		if json.Unmarshal(b, &st) != nil {
			return true
		}
		if st.LoginAt != nil && st.Account != account && strings.EqualFold(st.Account, account) {
			return true
		}
	}
	return false
}

// readEntry reads the entry of account; false for any file that is not
// exactly a version 1 entry of that account.
func readEntry(dir, account string) (Status, bool) {
	b, err := readFileRetry(statusPath(dir, account))
	if err != nil {
		return Status{}, false
	}
	var st Status
	if json.Unmarshal(b, &st) != nil || st.Version < 1 || st.Version > StatusVersion || st.Account != account {
		return Status{}, false
	}
	return st, true
}

// updateStatus is the read, change, atomic write of one entry under its lock.
// A busy lock answers ErrStatusBusy. A missing or unusable entry is started
// afresh; an entry of a newer envmgr is left alone (errNewerStatus).
func updateStatus(dir, account string, wait time.Duration, change func(*Status)) error {
	if dir == "" {
		return errNoHome
	}
	sd := statusDir(dir)
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return err
	}
	base := statusBase(account)
	unlock, err := filelock.TryLockFor(filepath.Join(sd, base+statusLockSuffix), wait)
	if errors.Is(err, filelock.ErrBusy) {
		return ErrStatusBusy
	}
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(sd, base+statusSuffix)
	st := Status{}
	if b, err := readFileRetry(path); err == nil {
		var old Status
		if json.Unmarshal(b, &old) == nil && old.Account == account {
			switch {
			case old.Version > StatusVersion:
				return errNewerStatus
			case old.Version >= 1:
				st = old
			}
			// Version < 1 is unusable (readEntry refuses it): started afresh,
			// so a login record in it never comes back as an open gate.
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	change(&st)
	st.Version, st.Account = StatusVersion, account
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeStatusFile(sd, path, b)
}

// writeStatusFile writes b to path the way Cache.Put writes the cache: to a
// new temporary file in dir with a random name, created exclusively with
// mode 0600 (never an existing file or link), then renamed over path. The
// temporary file is removed on any failure.
func writeStatusFile(dir, path string, b []byte) error {
	f, err := createTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := renameRetry(tmp, path); err != nil {
		return err
	}
	done = true
	return nil
}

// On Windows a file being read is open without FILE_SHARE_DELETE, so a
// rename over it, or a read at the instant of a rename, fails for a moment:
// both are asked again a few times.
const (
	statusRetries = 40
	statusPause   = 5 * time.Millisecond
)

func renameRetry(tmp, path string) error {
	for i := 0; ; i++ {
		err := os.Rename(tmp, path)
		if err == nil || i >= statusRetries || !transientFileError(err) {
			return err
		}
		time.Sleep(statusPause)
	}
}

func readFileRetry(path string) ([]byte, error) {
	for i := 0; ; i++ {
		b, err := os.ReadFile(path)
		if err == nil || i >= statusRetries || !transientFileError(err) {
			return b, err
		}
		time.Sleep(statusPause)
	}
}

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION.
const errSharingViolation = syscall.Errno(32)

func transientFileError(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	var errno syscall.Errno
	return errors.Is(err, os.ErrPermission) || (errors.As(err, &errno) && errno == errSharingViolation)
}
