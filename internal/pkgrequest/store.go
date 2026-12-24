package pkgrequest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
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
	// ErrNotFound: the store has no request with that id.
	ErrNotFound = errors.New("no such package request on this machine")
	// ErrStoreBusy: the store lock stayed held for StoreLockWait, or another
	// writer made the store while a writer without an agent folder ran.
	ErrStoreBusy = errors.New("another envmgr is changing the package requests on this machine; try again")
	// ErrBindingUnreadable: Store.BindingID failed, or gave something that is
	// not a binding id; nothing was written. The error Update returns has
	// this fixed text (the binding source's own error, which may name a
	// path, stays reachable with errors.Is and errors.As only).
	ErrBindingUnreadable = errors.New("this machine's binding cannot be read, so its package requests were not changed")
	// ErrNewerStore: the store file has a version above StoreVersion.
	ErrNewerStore = errors.New("this request store was written by a newer envmgr")
	// ErrStoreMalformed: the store file is not a store of StoreVersion (not
	// strict JSON of its form, an unknown key, no or a lower version, or a
	// record that breaks a rule of this package). Nothing reads past it and
	// no writer changes it.
	ErrStoreMalformed = errors.New("this machine's package request store is damaged; remove package-requests.json from the agent folder to start over")
	// ErrInvalidChange: what an Update function returned breaks a rule of the
	// store (a record that is not valid, a move Transition refuses, a change
	// of what a record reports without a higher rev, a change of a final
	// record or of a record's binding, spec, requester or times, a cleared
	// reportRefused, a dropped open record); nothing was written. It is the
	// only sentinel such an error matches: a record whose report is not valid
	// is refused with ErrInvalidChange, never with ErrReportInvalid or
	// ErrReportConflict, which are the hub's answers to a report.
	ErrInvalidChange = errors.New("the package request store refused a change")
)

// Store is the child's request store (section 11). The agent, `envmgr
// packages pending` and its subcommands, `envmgr agent deny packages`, the
// reconcile, revocation and leave write it, always through Update or
// CancelOpen (one sweep first, under the store lock, never across a network
// call or a question); the TUI and the tray only read it (List, Get). The
// binding lock and the store lock are never held together, and a holder of
// the store lock only ever probes the run lock (one non-blocking TryLock,
// released at once).
//
// Its errors are fixed texts without a path (the cause stays reachable with
// errors.Is and errors.As), so a caller may log them.
type Store struct {
	// Dir is the agent folder: the files above live in it.
	Dir string
	// BindingID returns the binding id (BindingIDOf) of the machine's current
	// binding, "" when it has none. The sweep cancels (binding_changed) every
	// record that is not running and whose binding id differs; an error, or
	// an answer that is not a binding id, makes the writer fail with
	// ErrBindingUnreadable and nothing written. Update calls it once, before
	// it takes the store lock, so BindingID may take the binding lock: the
	// two are never held together.
	BindingID func() (string, error)
	// Now is the clock (nil: time.Now).
	Now func() time.Time

	// hooks is nil outside this package's tests.
	hooks *storeHooks
}

// storeHooks lets this package's tests watch the lock order and break the
// atomic write.
type storeHooks struct {
	locked   func()                                       // runs right after the store lock is taken
	probe    func(path string) (unlock func(), err error) // replaces filelock.TryLock in the run-lock probe
	rename   func(oldpath, newpath string) error          // replaces os.Rename in the atomic write
	lockWait time.Duration                                // replaces StoreLockWait when not zero
}

// storeDoc is the store file: the version, then the records oldest first.
type storeDoc struct {
	Version  int      `json:"version"`
	Requests []Record `json:"requests"`
}

// storeError is a failure of the store's files: a fixed text without a path
// (the cause is Unwrap's).
type storeError struct {
	text string
	err  error
}

func (e *storeError) Error() string { return e.text }
func (e *storeError) Unwrap() error { return e.err }

var (
	errNoDir         = errors.New("pkgrequest: the request store has no folder")
	errNotABindingID = errors.New("pkgrequest: the binding id is not 16 lower-case hex digits")
)

// bindingUnreadable is Update's error when the binding source failed (cause):
// ErrBindingUnreadable's text, matching both it and cause.
func bindingUnreadable(cause error) error {
	return &storeError{ErrBindingUnreadable.Error(), errors.Join(ErrBindingUnreadable, cause)}
}

// List returns every record, oldest first, as stored: it runs no sweep and
// writes nothing (the TUI and the tray show a record past ExpiresAt as
// expired without writing). A missing file is an empty store.
func (s *Store) List() ([]Record, error) {
	if s.Dir == "" {
		return nil, errNoDir
	}
	recs, _, err := s.read()
	return recs, err
}

// Get returns the record with id (a full request id), or ErrNotFound. Like
// List it runs no sweep and writes nothing.
func (s *Store) Get(id string) (Record, error) {
	recs, err := s.List()
	if err != nil {
		return Record{}, err
	}
	for _, r := range recs {
		if r.ID == id {
			return r, nil
		}
	}
	return Record{}, ErrNotFound
}

// Update is every write: under the store lock (retried for StoreLockWait,
// else ErrStoreBusy) it reads the file, runs the sweep of section 3 (lazy
// expiry, the binding check, the run-lock probe), hands the records and the
// time to fn, applies the retention (every open record, final records for
// FinalRetention and at most MaxFinalRecords) to what fn returns, and writes
// it. When fn returns an error, nothing is written and Update returns it.
//
// fn gets copies: changing them changes nothing until Update writes what fn
// returns. Before it writes, Update checks what fn returned against the
// swept records (ErrInvalidChange, nothing written): every record valid
// (Report passes ValidateReport, a binding id, a valid spec and requester,
// ExpiresAt exactly Expiry after ReceivedAt, its revisions); every change of
// state or reason one that Transition allows; a higher Rev whenever what the
// record reports changed; Rev, ReportedRev and ReportRefused never going
// back; a final record, the binding id, spec, requester, ReceivedAt and
// ExpiresAt, a stored plan, PlannedRev and ApprovedAt never changed; no open
// record dropped. A new record (a new id) may be in any state. The records
// are written oldest first (ReceivedAt), and only when they changed, so the
// file's time and size move only with its content. A write also removes the
// temp files an interrupted write left in the agent folder (every write holds
// the store lock, so no other write is using one).
//
// BindingID is called once, before the store lock is taken. A missing agent
// folder is an empty store: Update then creates the folder (0700) only when
// fn returns a record, and refuses with ErrStoreBusy, writing nothing, when
// another writer made the store file while fn ran.
func (s *Store) Update(fn func(recs []Record, now time.Time) ([]Record, error)) error {
	switch {
	case s.Dir == "":
		return errNoDir
	case s.BindingID == nil:
		return errors.New("pkgrequest: the request store has no binding source")
	case fn == nil:
		return errors.New("pkgrequest: Update needs a function")
	}
	// The binding id first, with no lock held: BindingID may take the
	// binding lock, which is never held together with the store lock.
	bid, err := s.BindingID()
	if err != nil {
		return bindingUnreadable(err)
	}
	if bid != "" && !ValidBindingID(bid) {
		return bindingUnreadable(errNotABindingID)
	}
	fi, err := os.Stat(s.Dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s.updateMissingDir(fn)
	case err != nil:
		return &storeError{"the agent folder cannot be read", err}
	case !fi.IsDir():
		return &storeError{"the agent folder is not a folder", nil}
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if s.hooks != nil && s.hooks.locked != nil {
		s.hooks.locked()
	}
	recs, before, err := s.read()
	if err != nil {
		return err
	}
	now := s.now()
	swept := s.sweep(recs, bid, now)
	out, err := fn(cloneRecords(swept), now)
	if err != nil {
		return err
	}
	if out, err = settle(swept, out, now); err != nil {
		return err
	}
	return s.save(out, before)
}

// updateMissingDir is Update without an agent folder: no file, no records,
// nothing to sweep and no lock file. fn runs once on no records; when it
// returns some, the folder is made and the records are written under the
// store lock, unless another writer made the store meanwhile (ErrStoreBusy,
// nothing written).
func (s *Store) updateMissingDir(fn func(recs []Record, now time.Time) ([]Record, error)) error {
	now := s.now()
	out, err := fn(nil, now)
	if err != nil {
		return err
	}
	if out, err = settle(nil, out, now); err != nil || len(out) == 0 {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return &storeError{"the agent folder cannot be made", err}
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if s.hooks != nil && s.hooks.locked != nil {
		s.hooks.locked()
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, StoreFile)); !errors.Is(err, fs.ErrNotExist) {
		return ErrStoreBusy
	}
	return s.save(out, nil)
}

// CancelOpen cancels, with reason (grant_removed, revoked or left), every
// open record that is not running, through Update, and returns how many it
// cancelled (records the sweep closed first are not counted). A running
// record is never stopped from here. Any other reason is refused with
// nothing written.
func (s *Store) CancelOpen(reason string) (int, error) {
	switch reason {
	case ReasonGrantRemoved, ReasonRevoked, ReasonLeft:
	default:
		return 0, errors.New("pkgrequest: CancelOpen takes grant_removed, revoked or left")
	}
	n := 0
	err := s.Update(func(recs []Record, now time.Time) ([]Record, error) {
		n = 0
		for i := range recs {
			if recs[i].State == StatePlanning || recs[i].State == StateAwaitingApproval {
				closeRecord(&recs[i], StateCancelled, reason, now)
				n++
			}
		}
		return recs, nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// lock takes the store lock, retried for StoreLockWait.
func (s *Store) lock() (unlock func(), err error) {
	wait := StoreLockWait
	if s.hooks != nil && s.hooks.lockWait != 0 {
		wait = s.hooks.lockWait
	}
	unlock, err = filelock.TryLockFor(filepath.Join(s.Dir, StoreLockFile), wait)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, ErrStoreBusy
	}
	if err != nil {
		return nil, &storeError{"the package request store cannot be locked", err}
	}
	return unlock, nil
}

// read returns the records of the store file (nil for a missing file) and
// the file's bytes (nil for a missing file).
func (s *Store) read() ([]Record, []byte, error) {
	b, err := readFileRetry(filepath.Join(s.Dir, StoreFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, &storeError{"the package request store cannot be read", err}
	}
	recs, err := decodeStore(b)
	if err != nil {
		return nil, nil, err
	}
	return recs, b, nil
}

// decodeStore decodes a store file strictly: the version first (a higher one
// is ErrNewerStore, whatever else the file holds; json.Unmarshal also refuses
// anything after the document), then the document with no unknown key, then
// every record's rules.
func decodeStore(b []byte) ([]Record, error) {
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return nil, malformed("it is not one JSON store document")
	}
	if head.Version > StoreVersion {
		return nil, ErrNewerStore
	}
	if head.Version != StoreVersion {
		return nil, malformed("it has no version 1")
	}
	var doc storeDoc
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, malformed("it has an unknown key or a value of the wrong type")
	}
	seen := make(map[string]bool, len(doc.Requests))
	for i, r := range doc.Requests {
		if err := checkRecord(r); err != nil {
			return nil, malformed(fmt.Sprintf("record %d: %v", i, err))
		}
		if seen[r.ID] {
			return nil, malformed(fmt.Sprintf("record %d repeats an id", i))
		}
		seen[r.ID] = true
	}
	return doc.Requests, nil
}

func malformed(why string) error { return fmt.Errorf("%w (%s)", ErrStoreMalformed, why) }

// sweep applies the rules of section 3 that every writer runs first, in
// order, to copies of recs: lazy expiry (planning and awaiting_approval at
// or past ExpiresAt become expired; a running record never expires); the
// binding check (planning and awaiting_approval of another binding, or of
// any when there is no binding, become cancelled, binding_changed); the
// run-lock probe (when a record is running, one non-blocking TryLock of the
// run lock, released at once: when it could be taken, the approving process
// ended without a result and every running record becomes failed,
// stopped_unknown; a busy lock or any other error leaves them running). Each
// change raises the record's rev and sets FinishedAt.
func (s *Store) sweep(recs []Record, bid string, now time.Time) []Record {
	out := cloneRecords(recs)
	for i := range out {
		if r := &out[i]; waiting(r.State) && !now.Before(r.ExpiresAt) {
			closeRecord(r, StateExpired, "", now)
		}
	}
	for i := range out {
		// with no binding (bid ""), no record matches: every record has a
		// binding id
		if r := &out[i]; waiting(r.State) && r.BindingID != bid {
			closeRecord(r, StateCancelled, ReasonBindingChanged, now)
		}
	}
	if !slices.ContainsFunc(out, func(r Record) bool { return r.State == StateRunning }) || !s.runLockFree() {
		return out
	}
	for i := range out {
		if out[i].State == StateRunning {
			closeRecord(&out[i], StateFailed, ReasonStoppedUnknown, now)
		}
	}
	return out
}

// waiting reports whether a record in state is open and not running: the
// states the sweep may expire or cancel.
func waiting(state string) bool { return state == StatePlanning || state == StateAwaitingApproval }

// runLockFree probes the run lock once without waiting and releases it at
// once. Only a lock it could take counts as free.
func (s *Store) runLockFree() bool {
	probe := filelock.TryLock
	if s.hooks != nil && s.hooks.probe != nil {
		probe = s.hooks.probe
	}
	unlock, err := probe(filepath.Join(s.Dir, RunLockFile))
	if err != nil {
		return false
	}
	unlock()
	return true
}

// closeRecord moves r to a final state with reason at now.
func closeRecord(r *Record, state, reason string, now time.Time) {
	r.State, r.Reason = state, reason
	r.Rev++
	r.FinishedAt = now
}

// settle checks what a writer returned (out) against the swept records
// (before), then applies the retention and the order.
func settle(before, out []Record, now time.Time) ([]Record, error) {
	at := make(map[string]int, len(out))
	for i, r := range out {
		if err := checkRecord(r); err != nil {
			return nil, refused(i, err)
		}
		if _, dup := at[r.ID]; dup {
			return nil, refused(i, errors.New("its id is already in the store"))
		}
		at[r.ID] = i
	}
	for _, old := range before {
		i, kept := at[old.ID]
		switch {
		case !kept && IsOpen(old.State):
			return nil, fmt.Errorf("%w: an open request (%s) cannot be removed", ErrInvalidChange, old.State)
		case kept:
			if err := checkChange(old, out[i]); err != nil {
				return nil, refused(i, err)
			}
		}
	}
	out = retain(out, now)
	slices.SortStableFunc(out, func(a, b Record) int { return a.ReceivedAt.Compare(b.ReceivedAt) })
	return out, nil
}

// refused is Update's error for what a writer did to record i: it matches
// ErrInvalidChange only. err's text says why, but err is not wrapped: a
// record whose report breaks a rule of ValidateReport must not read as the
// hub's ErrReportInvalid or ErrReportConflict.
func refused(i int, err error) error {
	return fmt.Errorf("%w: record %d: %v", ErrInvalidChange, i, err)
}

// checkRecord checks one record on its own: what it reports (checkReport),
// its binding id, revisions, plan bookkeeping, spec, requester and times
// (ExpiresAt is always ReceivedAt plus Expiry).
func checkRecord(r Record) error {
	switch {
	case !ValidBindingID(r.BindingID):
		return errors.New("bindingId is not a binding id")
	case r.Rev < 1:
		return errors.New("rev must be 1 or more")
	case r.ReportedRev < 0 || r.ReportedRev > r.Rev:
		return errors.New("reportedRev must be from 0 to rev")
	case r.PlannedRev < 0 || r.PlannedRev > r.Rev:
		return errors.New("plannedRev must be from 0 to rev")
	case (r.Plan != nil) != (r.PlannedRev > 0):
		return errors.New("plannedRev is set exactly when the record has a plan")
	case r.Spec.Validate() != nil:
		return errors.New("spec is not a valid request")
	case !ValidRequestedBy(r.RequestedBy):
		return errors.New("requestedBy is not admin or token:<name>")
	case r.ReceivedAt.IsZero() || r.ExpiresAt.IsZero():
		return errors.New("receivedAt and expiresAt are required")
	case !r.ExpiresAt.Equal(r.ReceivedAt.Add(Expiry)):
		return errors.New("expiresAt is not 24 hours after receivedAt")
	}
	return checkReport(r.Report())
}

// checkChange checks what a writer did to a record that was in the store
// (old, after the sweep): the record as it is now (rec).
func checkChange(old, rec Record) error {
	switch {
	case rec.BindingID != old.BindingID || !slices.Equal(rec.Spec.Groups, old.Spec.Groups) || !slices.Equal(rec.Spec.Names, old.Spec.Names) ||
		rec.RequestedBy != old.RequestedBy || !rec.ReceivedAt.Equal(old.ReceivedAt) || !rec.ExpiresAt.Equal(old.ExpiresAt):
		return errors.New("its binding id, spec, requester, receivedAt and expiresAt are fixed when it is stored")
	case rec.Rev < old.Rev || rec.ReportedRev < old.ReportedRev:
		return errors.New("rev and reportedRev never go back")
	case old.ReportRefused && !rec.ReportRefused:
		// The hub refused a report of it: the report loop stops resending
		// it for good (section 8), final or not.
		return errors.New("reportRefused never goes back to false")
	}
	if IsFinal(old.State) {
		a, b := old, rec
		a.ReportedRev, a.ReportRefused = 0, false
		b.ReportedRev, b.ReportRefused = 0, false
		if !bytes.Equal(canonical(a), canonical(b)) {
			return fmt.Errorf("it is %s, a final state: only reportedRev and reportRefused may change", old.State)
		}
		return nil
	}
	if rec.State != old.State || rec.Reason != old.Reason {
		if err := Transition(old.State, rec.State, rec.Reason); err != nil {
			return err
		}
	}
	switch {
	case old.Plan != nil && !bytes.Equal(planJSON(old.Plan), planJSON(rec.Plan)):
		return errors.New("its plan never changes once stored")
	case old.PlannedRev != 0 && rec.PlannedRev != old.PlannedRev:
		return errors.New("its plannedRev never changes once set")
	case !old.ApprovedAt.IsZero() && !rec.ApprovedAt.Equal(old.ApprovedAt):
		return errors.New("its approvedAt never changes once set")
	}
	was, is := old.Report(), rec.Report()
	was.Rev, is.Rev = 0, 0
	if rec.Rev == old.Rev && !bytes.Equal(reportJSON(was), reportJSON(is)) {
		return errors.New("what it reports changed, so its rev must grow")
	}
	return nil
}

// canonical is r's JSON with every time in UTC, for comparing records.
func canonical(r Record) []byte {
	for _, t := range []*time.Time{&r.ReceivedAt, &r.ExpiresAt, &r.PlannedAt, &r.ApprovedAt, &r.FinishedAt} {
		*t = t.UTC()
	}
	b, _ := json.Marshal(r)
	return b
}

func planJSON(p *Plan) []byte {
	b, _ := json.Marshal(p)
	return b
}

func reportJSON(r Report) []byte {
	b, _ := json.Marshal(r)
	return b
}

// retain keeps every open record and the final ones that ended (FinishedAt,
// else ReceivedAt) at most FinalRetention ago, the newest MaxFinalRecords of
// those.
func retain(recs []Record, now time.Time) []Record {
	type final struct {
		i     int
		ended time.Time
	}
	var finals []final
	for i, r := range recs {
		if IsOpen(r.State) {
			continue
		}
		ended := r.FinishedAt
		if ended.IsZero() {
			ended = r.ReceivedAt
		}
		if now.Sub(ended) <= FinalRetention {
			finals = append(finals, final{i, ended})
		}
	}
	slices.SortStableFunc(finals, func(a, b final) int { return b.ended.Compare(a.ended) })
	keep := make(map[int]bool, len(finals))
	for _, f := range finals[:min(len(finals), MaxFinalRecords)] {
		keep[f.i] = true
	}
	out := make([]Record, 0, len(recs))
	for i, r := range recs {
		if IsOpen(r.State) || keep[i] {
			out = append(out, r)
		}
	}
	return out
}

// save writes recs when they differ from before, the bytes read (nil: no
// file). With no file and no record it writes nothing. The caller holds the
// store lock: before it writes, save removes the temp files of writes that
// never finished (removeLeftovers).
func (s *Store) save(recs []Record, before []byte) error {
	if before == nil && len(recs) == 0 {
		return nil
	}
	if recs == nil {
		recs = []Record{}
	}
	b, err := json.MarshalIndent(storeDoc{Version: StoreVersion, Requests: recs}, "", "  ")
	if err != nil {
		return &storeError{"the package request store cannot be written", err}
	}
	b = append(b, '\n')
	if bytes.Equal(b, before) {
		return nil
	}
	rename := os.Rename
	if s.hooks != nil && s.hooks.rename != nil {
		rename = s.hooks.rename
	}
	removeLeftovers(s.Dir)
	if err := writeFileAtomic(filepath.Join(s.Dir, StoreFile), b, rename); err != nil {
		return &storeError{"the package request store cannot be written", err}
	}
	return nil
}

// removeLeftovers removes from dir the temp files writeFileAtomic makes for
// StoreFile (".package-requests.json-<random>.tmp", regular files only) that
// a write left behind when its process ended between making one and
// renaming it. Only a holder of the store lock calls it, and every write
// holds that lock, so none of them is a write still going on. A file that
// cannot be removed stays; the next write tries again.
func removeLeftovers(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := "." + StoreFile + "-"
	for _, d := range entries {
		name := d.Name()
		if d.Type().IsRegular() && len(name) > len(prefix)+len(".tmp") && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// cloneRecords copies recs deeply enough that changing a copy (its spec
// lists, plan or result) leaves recs as they are.
func cloneRecords(recs []Record) []Record {
	if recs == nil {
		return nil
	}
	out := make([]Record, len(recs))
	for i, r := range recs {
		r.Spec = Spec{Groups: slices.Clone(r.Spec.Groups), Names: slices.Clone(r.Spec.Names)}
		if r.Plan != nil {
			p := *r.Plan
			p.Items = slices.Clone(p.Items)
			r.Plan = &p
		}
		if r.Result != nil {
			res := *r.Result
			res.Items = slices.Clone(res.Items)
			r.Result = &res
		}
		out[i] = r
	}
	return out
}

// How the store retries on Windows, where a reader holding the file open
// can make a rename, or a read during a rename, fail for a moment (as
// selected.WriteFileAtomic does; that package is not imported: pkgrequest
// stays a leaf, decision 43).
const (
	renameRetries    = 20
	renameRetryEvery = 25 * time.Millisecond
	readRetries      = 20
	readRetryEvery   = 10 * time.Millisecond
)

// writeFileAtomic writes data to a temp file in path's folder (0600), syncs
// it, and renames it over path, so a reader sees the old content or the new,
// never a part. A failed write leaves path as it was and removes the temp
// file.
func writeFileAtomic(path string, data []byte, rename func(oldpath, newpath string) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return fail(err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	for i := 0; ; i++ {
		err = rename(tmp, path)
		if err == nil || i >= renameRetries || runtime.GOOS != "windows" {
			break
		}
		time.Sleep(renameRetryEvery)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// readFileRetry reads path, asking again for a moment on Windows when the
// read fails otherwise than "not there".
func readFileRetry(path string) ([]byte, error) {
	for i := 0; ; i++ {
		b, err := os.ReadFile(path)
		if err == nil || errors.Is(err, fs.ErrNotExist) || i >= readRetries || runtime.GOOS != "windows" {
			return b, err
		}
		time.Sleep(readRetryEvery)
	}
}
