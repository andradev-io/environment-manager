package pkgrequest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Follow-up fp of work package F-1: the store's rules the first round left
// open, each with a test that fails without its code.

// reportRefused never goes back to false, on a final record (whose other
// bookkeeping may still change) as on an open one: the hub refused a report
// of the record, and the report loop never sends it again.
func TestStoreKeepsReportRefused(t *testing.T) {
	e := newEnv(t)
	e.holdRunLock()
	e.seed(finalRec(1, t0, StateCancelled, ReasonByParent), awaitingRec(2, t0), runningRec(3, t0))
	// false to true is the report loop's own change, final or not
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) {
		for i := range r {
			r[i].ReportRefused = true
		}
		return r, nil
	}); err != nil {
		t.Fatalf("marking the records refused: %v", err)
	}
	for _, n := range []int{1, 2, 3} {
		if !e.get(n).ReportRefused {
			t.Fatalf("record %d was not marked refused", n)
		}
	}
	before := e.raw()
	for i, what := range []string{"a final record", "an open record", "a running record"} {
		err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) {
			r[i].ReportRefused = false
			return r, nil
		})
		if !errors.Is(err, ErrInvalidChange) {
			t.Errorf("%s: reportRefused back to false: %v, want ErrInvalidChange", what, err)
		}
		if !bytes.Equal(e.raw(), before) {
			t.Fatalf("%s: the refused change was written", what)
		}
	}
	// on a final record the report loop may still move reportedRev
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) {
		r[0].ReportedRev = r[0].Rev
		return r, nil
	}); err != nil {
		t.Fatalf("a final record's reportedRev: %v", err)
	}
}

// A record the store refuses because its report breaks a rule of
// ValidateReport is the store's refusal only: it matches ErrInvalidChange,
// never the hub's ErrReportInvalid or ErrReportConflict, and still says what
// was wrong. A stored file with such a record is ErrStoreMalformed only.
func TestStoreRefusalIsNotAReportError(t *testing.T) {
	e := newEnv(t)
	e.seed(awaitingRec(1, t0))
	before := e.raw()
	badItem := func(r *Record) { r.Plan.Items[0].Manager = "zypper" }
	for name, change := range map[string]func(r []Record) []Record{
		"a new record": func(r []Record) []Record {
			n := awaitingRec(2, t0)
			badItem(&n)
			return append(r, n)
		},
		"a stored record": func(r []Record) []Record {
			badItem(&r[0])
			r[0].Rev++
			return r
		},
		"approved without running": func(r []Record) []Record {
			r[0].ApprovedAt, r[0].Rev = t0, 3
			return r
		},
	} {
		err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return change(r), nil })
		switch {
		case !errors.Is(err, ErrInvalidChange):
			t.Errorf("%s: %v, want ErrInvalidChange", name, err)
		case errors.Is(err, ErrReportInvalid) || errors.Is(err, ErrReportConflict):
			t.Errorf("%s: the store's refusal reads as the hub's answer to a report: %v", name, err)
		case !strings.Contains(err.Error(), "record "):
			t.Errorf("%s: the refusal does not say which record: %v", name, err)
		}
		if !bytes.Equal(e.raw(), before) {
			t.Fatalf("%s: the refused change was written", name)
		}
	}
	// the record's own rule still shows in the text
	err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) {
		n := awaitingRec(2, t0)
		badItem(&n)
		return append(r, n), nil
	})
	if err == nil || !strings.Contains(err.Error(), "plan.items[0].manager is not a known package manager") {
		t.Errorf("the refusal lost its reason: %v", err)
	}

	bad := awaitingRec(1, t0)
	badItem(&bad)
	b, _ := json.Marshal(storeDoc{Version: StoreVersion, Requests: []Record{bad}})
	e.writeRaw(string(b))
	if _, err := e.s.List(); !errors.Is(err, ErrStoreMalformed) || errors.Is(err, ErrReportInvalid) || errors.Is(err, ErrReportConflict) {
		t.Errorf("a stored record with a bad report: %v, want ErrStoreMalformed only", err)
	}
}

// A binding source that fails, or answers something that is not a binding
// id, makes Update and CancelOpen fail with ErrBindingUnreadable's fixed
// text, nothing written and fn never called: the source's own error (which
// names a path here) stays reachable with errors.Is and errors.As only.
func TestStoreBindingSourceErrorIsFixed(t *testing.T) {
	e := newEnv(t)
	e.seed(planningRec(1, t0))
	before := e.raw()
	secretPath := filepath.Join(e.dir, "binding-plantedvalue", "parent.json")
	cause := &fs.PathError{Op: "open", Path: secretPath, Err: fs.ErrPermission}
	for name, c := range map[string]struct {
		bid   string
		err   error
		cause error
	}{
		"a failing source":    {"", cause, fs.ErrPermission},
		"a malformed id":      {"NOT-HEX-plantedvalue", nil, nil},
		"the credential":      {strings.Repeat("c", 64), nil, nil},
		"upper-case hex":      {"0123456789ABCDEF", nil, nil},
		"a wrapped path":      {"", errors.Join(errors.New("binding at "+secretPath), cause), fs.ErrPermission},
		"a source error text": {"", errors.New("plantedvalue " + secretPath), nil},
	} {
		e.setBinding(c.bid, c.err)
		called := false
		err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return r, nil })
		_, cancelErr := e.s.CancelOpen(ReasonRevoked)
		for what, got := range map[string]error{"Update": err, "CancelOpen": cancelErr} {
			switch {
			case !errors.Is(got, ErrBindingUnreadable):
				t.Errorf("%s: %s: %v, want ErrBindingUnreadable", name, what, got)
			case got.Error() != ErrBindingUnreadable.Error():
				t.Errorf("%s: %s: the text is not the fixed text", name, what)
			case strings.Contains(got.Error(), e.dir) || strings.Contains(strings.ToLower(got.Error()), "plantedvalue"):
				t.Errorf("%s: %s: the text names the path or the source's answer", name, what)
			case c.cause != nil && !errors.Is(got, c.cause):
				t.Errorf("%s: %s: the source's error is not reachable", name, what)
			}
		}
		var pe *fs.PathError
		if c.err == cause && !errors.As(err, &pe) {
			t.Errorf("%s: errors.As does not reach the source's *fs.PathError", name)
		}
		if called || !bytes.Equal(e.raw(), before) {
			t.Fatalf("%s: fn called %v, or the store was written", name, called)
		}
	}
	e.setBinding(bindA, nil)
	if err := e.noop(); err != nil {
		t.Fatalf("a good binding again: %v", err)
	}
}

// ExpiresAt is ReceivedAt plus Expiry on every record: a new record (a new
// id) with any other expiry is refused with nothing written, and a stored one
// makes the file malformed. The instants are compared, not their zones.
func TestStoreExpiresAtFollowsReceivedAt(t *testing.T) {
	for name, expires := range map[string]time.Duration{
		"an hour later":      Expiry + time.Hour,
		"an hour earlier":    Expiry - time.Hour,
		"a nanosecond later": Expiry + time.Nanosecond,
		"at receipt":         0,
		"before receipt":     -time.Minute,
		"a week":             7 * Expiry,
	} {
		e := newEnv(t)
		e.seed(planningRec(1, t0))
		before := e.raw()
		for _, mk := range []func(n int, at time.Time) Record{planningRec, awaitingRec, runningRec} {
			n := mk(2, t0)
			n.ExpiresAt = n.ReceivedAt.Add(expires)
			err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, n), nil })
			if !errors.Is(err, ErrInvalidChange) || !bytes.Equal(e.raw(), before) {
				t.Fatalf("%s: a new %s record: %v (or the store was written)", name, n.State, err)
			}
			doc, _ := json.Marshal(storeDoc{Version: StoreVersion, Requests: []Record{n}})
			f := newEnv(t)
			f.writeRaw(string(doc))
			if _, err := f.s.List(); !errors.Is(err, ErrStoreMalformed) {
				t.Fatalf("%s: a stored %s record: %v, want ErrStoreMalformed", name, n.State, err)
			}
		}
	}
	// the same instant in another zone is the same expiry
	e := newEnv(t)
	zone := time.FixedZone("UTC+2", 2*60*60)
	n := planningRec(1, t0.In(zone))
	n.ExpiresAt = t0.Add(Expiry).UTC()
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, n), nil }); err != nil {
		t.Fatalf("ReceivedAt and ExpiresAt in two zones: %v", err)
	}
}

// A write removes the temp files of writes that never finished: under the
// store lock no other write is using one. Nothing else in the agent folder
// is touched, not even a file or folder whose name is close.
func TestStoreWriteRemovesLeftoverTempFiles(t *testing.T) {
	e := newEnv(t)
	e.seed(planningRec(1, t0))
	leftovers := []string{
		"." + StoreFile + "-123456.tmp",
		"." + StoreFile + "-abc.tmp",
	}
	others := []string{
		"." + StoreFile + "-123.tmp.keep",
		StoreFile + "-123.tmp",
		".other-123.tmp",
		"." + StoreFile + ".tmp",
		"." + StoreFile + "-.tmp",
		"package-requests.json.bak",
	}
	for _, f := range append(slices.Clone(leftovers), others...) {
		if err := os.WriteFile(filepath.Join(e.dir, f), []byte("partial"), 0o600); err != nil {
			t.Fatal("cannot write a test file")
		}
	}
	folder := filepath.Join(e.dir, "."+StoreFile+"-folder.tmp")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal("cannot make a test folder")
	}
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, planningRec(2, t0)), nil }); err != nil {
		t.Fatal(err)
	}
	if len(e.list()) != 2 {
		t.Fatal("the write was not made")
	}
	for _, f := range leftovers {
		if _, err := os.Lstat(filepath.Join(e.dir, f)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the leftover temp file %d is still there", slices.Index(leftovers, f))
		}
	}
	for i, f := range others {
		if _, err := os.Lstat(filepath.Join(e.dir, f)); err != nil {
			t.Errorf("another file (%d) was removed", i)
		}
	}
	if fi, err := os.Lstat(folder); err != nil || !fi.IsDir() {
		t.Error("a folder with a temp file's name was removed")
	}
}

// Without an agent folder, fn runs before the store lock exists: when another
// writer made the store meanwhile, the writer is refused with ErrStoreBusy
// and writes nothing, so the other writer's records are kept.
func TestStoreMissingFolderRecheck(t *testing.T) {
	e := newEnv(t)
	missing := filepath.Join(e.dir, "agent")
	s := &Store{Dir: missing, Now: e.clock.Now, BindingID: e.bindingID}
	other := &Store{Dir: missing, Now: e.clock.Now, BindingID: e.bindingID}
	calls := 0
	err := s.Update(func(r []Record, _ time.Time) ([]Record, error) {
		calls++
		if len(r) != 0 {
			t.Error("a writer without an agent folder got records")
		}
		// another writer stores a request while this one plans
		if err := other.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, planningRec(1, t0)), nil }); err != nil {
			t.Errorf("the other writer failed: %v", err)
		}
		return append(r, planningRec(2, t0)), nil
	})
	if !errors.Is(err, ErrStoreBusy) || calls != 1 {
		t.Fatalf("Update after another writer made the store: %v (fn called %d times), want ErrStoreBusy", err, calls)
	}
	recs, lerr := other.List()
	if lerr != nil || len(recs) != 1 || recs[0].ID != reqID(1) {
		t.Fatalf("the other writer's store was changed: %d records, %v", len(recs), lerr)
	}
	if left := tempFiles(t, missing); len(left) != 0 {
		t.Fatalf("%d temp files left", len(left))
	}
}

// The sweep expires before it checks the binding: a record that is both past
// its expiry and of another binding ends expired (no reason), with one rev
// more; a record of another binding that has not expired is still cancelled
// (binding_changed).
func TestStoreSweepExpiresBeforeTheBindingCheck(t *testing.T) {
	e := newEnv(t)
	e.seed(
		ofBinding(planningRec(1, t0), bindB),
		ofBinding(awaitingRec(2, t0), bindB),
		ofBinding(planningRec(3, t0.Add(time.Hour)), bindB),
	)
	e.clock.Set(t0.Add(Expiry))
	if err := e.noop(); err != nil {
		t.Fatal(err)
	}
	if got := states(e.list()); !slices.Equal(got, []string{"expired/", "expired/", "cancelled/binding_changed"}) {
		t.Fatalf("states %v, want both old records expired and the newer one cancelled", got)
	}
	for n, rev := range map[int]int64{1: 2, 2: 3, 3: 2} {
		if r := e.get(n); r.Rev != rev || !r.FinishedAt.Equal(t0.Add(Expiry)) {
			t.Errorf("record %d: rev %d, want %d (one change)", n, r.Rev, rev)
		}
	}
	// the same with no binding at all
	e = newEnv(t)
	e.seed(planningRec(1, t0))
	e.setBinding("", nil)
	e.clock.Set(t0.Add(Expiry + time.Minute))
	if err := e.noop(); err != nil || !slices.Equal(states(e.list()), []string{"expired/"}) {
		t.Fatalf("no binding, expired: %v %v", err, states(e.list()))
	}
}

// Rev going back is refused by its own rule: here the record stays within
// every bound checkRecord has (reportedRev and plannedRev at most rev), and
// only the change, rev lower than before, is wrong.
func TestStoreRevGoingBackIsItsOwnRule(t *testing.T) {
	e := newEnv(t)
	e.holdRunLock()
	e.seed(runningRec(1, t0)) // rev 3, reportedRev 2, plannedRev 2
	before := e.raw()
	back := e.get(1)
	back.Rev = 2
	if err := checkRecord(back); err != nil {
		t.Fatalf("control: the record with rev 2 breaks a bound on its own: %v", err)
	}
	err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { r[0].Rev = 2; return r, nil })
	if !errors.Is(err, ErrInvalidChange) || !strings.Contains(err.Error(), "rev and reportedRev never go back") {
		t.Fatalf("rev 3 back to 2: %v, want the rev rule", err)
	}
	if !bytes.Equal(e.raw(), before) {
		t.Fatal("the refused change was written")
	}
}

// plannedRev is at most rev, on a new record as in a stored file.
func TestStorePlannedRevAtMostRev(t *testing.T) {
	e := newEnv(t)
	ok := awaitingRec(1, t0)
	if err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, ok), nil }); err != nil {
		t.Fatalf("control: plannedRev equal to rev: %v", err)
	}
	before := e.raw()
	over := awaitingRec(2, t0) // rev 2
	over.PlannedRev = 3
	err := e.s.Update(func(r []Record, _ time.Time) ([]Record, error) { return append(r, over), nil })
	if !errors.Is(err, ErrInvalidChange) || !strings.Contains(err.Error(), "plannedRev must be from 0 to rev") {
		t.Fatalf("plannedRev over rev: %v", err)
	}
	if !bytes.Equal(e.raw(), before) {
		t.Fatal("the refused record was written")
	}
	doc, _ := json.Marshal(storeDoc{Version: StoreVersion, Requests: []Record{over}})
	f := newEnv(t)
	f.writeRaw(string(doc))
	if _, err := f.s.List(); !errors.Is(err, ErrStoreMalformed) {
		t.Fatalf("a stored record with plannedRev over rev: %v", err)
	}
}

// Retention counts a final record from FinishedAt, and from ReceivedAt only
// when it has no FinishedAt: the 30 days and the newest 50 both use that
// time, shown here with records whose two times differ.
func TestStoreRetentionAnchor(t *testing.T) {
	t.Run("30 days", func(t *testing.T) {
		e := newEnv(t)
		day := 24 * time.Hour
		longRun := runningRec(1, t0.Add(-40*day)) // received 40 days ago
		longRun.State, longRun.Rev, longRun.FinishedAt = StateFinished, 4, t0.Add(-day)
		oldEnd := runningRec(2, t0.Add(-40*day))
		oldEnd.State, oldEnd.Rev, oldEnd.FinishedAt = StateFinished, 4, t0.Add(-31*day)
		recent := finalRec(3, t0.Add(-29*day), StateRejected, "")
		recent.FinishedAt = time.Time{}
		old := finalRec(4, t0.Add(-31*day), StateRejected, "")
		old.FinishedAt = time.Time{}
		e.seed(longRun, oldEnd, recent, old)
		var kept []string
		for _, r := range e.list() {
			kept = append(kept, r.ID)
		}
		if want := []string{reqID(1), reqID(3)}; !slices.Equal(kept, want) {
			t.Fatalf("kept %v, want %v (the run that ended a day ago, the rejection without an end time of 29 days ago)", kept, want)
		}
	})
	t.Run("the newest 50", func(t *testing.T) {
		e := newEnv(t)
		var recs []Record
		for i := 0; i <= MaxFinalRecords; i++ {
			// received in one order, ended in the other
			r := finalRec(i, t0.Add(-100*time.Hour+time.Duration(i)*time.Hour), StateCancelled, ReasonByParent)
			r.FinishedAt = t0.Add(-time.Duration(i) * time.Hour)
			recs = append(recs, r)
		}
		e.seed(recs...)
		got := e.list()
		if len(got) != MaxFinalRecords {
			t.Fatalf("%d records kept, want %d", len(got), MaxFinalRecords)
		}
		ids := map[string]bool{}
		for _, r := range got {
			ids[r.ID] = true
		}
		if ids[reqID(MaxFinalRecords)] || !ids[reqID(0)] {
			t.Fatalf("dropped the wrong record: the one that ended first is kept %v, the one received first kept %v", ids[reqID(MaxFinalRecords)], ids[reqID(0)])
		}
	})
}
