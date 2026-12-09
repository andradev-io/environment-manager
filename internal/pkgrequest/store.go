package pkgrequest

import (
	"errors"
	"time"
)

// The child's request store lives in the agent folder (remote.AgentDir),
// section 11: the records in StoreFile (0600, written atomically by this
// package's own write, strict decode with StoreVersion), every
// read-modify-write under StoreLockFile, and RunLockFile held by `envmgr
// packages pending approve` from its step 3 to its end.
const (
	StoreFile     = "package-requests.json"
	StoreLockFile = "package-requests.lock"
	RunLockFile   = "package-run.lock"
	StoreVersion  = 1
)

var (
	// ErrNotImplemented is the answer of the store, ValidateReport and
	// Transition until work package F-1 builds them (phase F contracts).
	ErrNotImplemented = errors.New("pkgrequest: not implemented yet (admin panel phase F, work package F-1)")
	// ErrNotFound: the store has no request with that id.
	ErrNotFound = errors.New("no such package request on this machine")
	// ErrStoreBusy: the store lock stayed held for StoreLockWait.
	ErrStoreBusy = errors.New("another envmgr is changing the package requests on this machine; try again")
	// ErrNewerStore: the store file has a version above StoreVersion.
	ErrNewerStore = errors.New("this request store was written by a newer envmgr")
)

// Store is the child's request store (section 11). The agent, `envmgr
// packages pending` and its subcommands, `envmgr agent deny packages`, the
// reconcile, revocation and leave write it, always through Update or
// CancelOpen (one sweep first, under the store lock, never across a network
// call or a question); the TUI and the tray only read it (List, Get). The
// binding lock and the store lock are never held together, and a holder of
// the store lock only ever probes the run lock (one non-blocking TryLock,
// released at once).
type Store struct {
	// Dir is the agent folder: the files above live in it.
	Dir string
	// BindingID returns the binding id (BindingIDOf) of the machine's current
	// binding, "" when it has none. The sweep cancels (binding_changed) every
	// record that is not running and whose binding id differs; an error makes
	// the writer fail with nothing written.
	BindingID func() (string, error)
	// Now is the clock (nil: time.Now).
	Now func() time.Time
}

// List returns every record, oldest first, as stored: it runs no sweep and
// writes nothing (the TUI and the tray show a record past ExpiresAt as
// expired without writing). A missing file is an empty store.
func (s *Store) List() ([]Record, error) {
	return nil, ErrNotImplemented
}

// Get returns the record with id (a full request id), or ErrNotFound. Like
// List it runs no sweep and writes nothing.
func (s *Store) Get(id string) (Record, error) {
	return Record{}, ErrNotImplemented
}

// Update is every write: under the store lock (retried for StoreLockWait,
// else ErrStoreBusy) it reads the file, runs the sweep of section 3 (lazy
// expiry, the binding check, the run-lock probe), hands the records and the
// time to fn, applies the retention (every open record, final records for
// FinalRetention and at most MaxFinalRecords) to what fn returns, and writes
// it. When fn returns an error, nothing is written and Update returns it.
func (s *Store) Update(fn func(recs []Record, now time.Time) ([]Record, error)) error {
	return ErrNotImplemented
}

// CancelOpen cancels, with reason (grant_removed, revoked or left), every
// open record that is not running, through Update, and returns how many it
// cancelled. A running record is never stopped from here.
func (s *Store) CancelOpen(reason string) (int, error) {
	return 0, ErrNotImplemented
}
