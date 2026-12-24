package remote

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// finAddRecords adds one record per state to kid's mirror, each a copy of
// kid's first record with a new id and every time set to at (one second
// apart, in the order given), and returns their ids.
func finAddRecords(t *testing.T, d *dfHub, at time.Time, states ...string) []string {
	t.Helper()
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	pm := m.Machines["kid"]
	if pm == nil || len(pm.Records) == 0 {
		t.Fatal("kid has no record to copy")
	}
	tmpl := *pm.Records[0]
	var ids []string
	for i, state := range states {
		r := tmpl
		r.ID = fmt.Sprintf("%032x", 0xfa0000+len(pm.Records)+i)
		r.State, r.Reason, r.StateTimes, r.Unconfirmed = state, "", nil, false
		when := at.Add(time.Duration(i) * time.Second)
		r.CreatedAt, r.UpdatedAt, r.SentAt, r.LastHeardAt = when, when, when, when
		pm.Records = append(pm.Records, &r)
		ids = append(ids, r.ID)
	}
	if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
		t.Fatal(err)
	}
	return ids
}

// OpenPackagesRequest finds the machine's open request among every record
// the hub keeps, whatever the list cap: here behind more than
// pkgrequest.MaxListed final records that come before it in the mirror (and
// were created before it), and with more final ones newer than it.
func TestFinOpenPackagesRequestBehindTheListCap(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	if _, found, err := d.h.OpenPackagesRequest("kid"); err != nil || found {
		t.Fatalf("no request yet: found %v, %v", found, err)
	}
	open := d.sendPlanning(t, groups("base"))

	// Put the open record behind MaxListed+5 older final records in the
	// mirror's order, and add newer final ones.
	m, err := d.st.readPackagesMirror()
	if err != nil {
		t.Fatal(err)
	}
	pm := m.Machines["kid"]
	tmpl := *pm.Records[0]
	pm.Records = nil
	start := tmpl.CreatedAt.Add(-time.Hour)
	for i := 0; i < pkgrequest.MaxListed+5; i++ {
		r := tmpl
		r.ID = fmt.Sprintf("%032x", 0xfb0000+i)
		r.State, r.Reason, r.StateTimes = pkgrequest.StateCancelled, pkgrequest.ReasonByParent, nil
		at := start.Add(time.Duration(i) * time.Second)
		r.CreatedAt, r.UpdatedAt, r.SentAt, r.LastHeardAt = at, at, at, at
		pm.Records = append(pm.Records, &r)
	}
	openRec := tmpl
	pm.Records = append(pm.Records, &openRec)
	if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
		t.Fatal(err)
	}
	d.clock.add(time.Minute)
	finAddRecords(t, d, d.clock.Now(), pkgrequest.StateFinished, pkgrequest.StateFailed, pkgrequest.StateExpired)

	v, found, err := d.h.OpenPackagesRequest("kid")
	if err != nil || !found {
		t.Fatalf("the open request was not found: %v", err)
	}
	if v.ID != open || v.State != pkgrequest.StatePlanning || v.Overdue || v.Machine != "kid" {
		t.Fatalf("open request %+v, want %s planning", v, open[:8])
	}

	if _, _, err := d.h.OpenPackagesRequest("nobody"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("an unknown machine: %v", err)
	}
}

// Without a request in the open slot, OpenPackagesRequest falls back to the
// newest overdue open record, one that is not running before a running one,
// and finds nothing for held drafts and final records only.
func TestFinOpenPackagesRequestOverdue(t *testing.T) {
	t.Run("held and final only", func(t *testing.T) {
		d := newPkgHub(t, dfOpts{})
		if _, err := d.h.CreatePackagesDraft("kid", groups("base"), "ci", "tok", nil); err != nil {
			t.Fatal(err)
		}
		finAddRecords(t, d, d.clock.Now(), pkgrequest.StateFinished, pkgrequest.StateCancelled)
		if v, found, err := d.h.OpenPackagesRequest("kid"); err != nil || found {
			t.Fatalf("found %+v, %v", v, err)
		}
	})

	t.Run("an overdue request before an overdue running one", func(t *testing.T) {
		d := newPkgHub(t, dfOpts{})
		first := d.sendPlanning(t, groups("base"))
		ids := finAddRecords(t, d, d.clock.Now().Add(time.Second),
			pkgrequest.StateAwaitingApproval, pkgrequest.StateRequested, pkgrequest.StateRunning)
		d.clock.add(pkgrequest.OverdueAfter + time.Hour)
		v, found, err := d.h.OpenPackagesRequest("kid")
		if err != nil || !found {
			t.Fatalf("found %v, %v", found, err)
		}
		if v.ID != ids[1] || !v.Overdue || v.ID == first {
			t.Fatalf("got %s (%s, overdue %v), want the newest overdue request that is not running %s", v.ID[:8], v.State, v.Overdue, ids[1][:8])
		}
	})

	t.Run("an overdue running one alone", func(t *testing.T) {
		d := newPkgHub(t, dfOpts{})
		d.sendPlanning(t, groups("base"))
		m, err := d.st.readPackagesMirror()
		if err != nil {
			t.Fatal(err)
		}
		m.Machines["kid"].Records[0].State = pkgrequest.StateRunning
		if err := d.st.withLock(func() error { return d.st.writePackagesMirror(m) }); err != nil {
			t.Fatal(err)
		}
		d.clock.add(pkgrequest.OverdueAfter + time.Hour)
		v, found, err := d.h.OpenPackagesRequest("kid")
		if err != nil || !found || v.State != pkgrequest.StateRunning || !v.Overdue {
			t.Fatalf("got %+v found %v, %v", v, found, err)
		}
	})

	t.Run("the open slot wins over overdue records", func(t *testing.T) {
		d := newPkgHub(t, dfOpts{})
		ids := finAddRecordsAfterSend(t, d)
		d.clock.add(pkgrequest.OverdueAfter + time.Hour)
		open := d.sendPlanning(t, groups("base"))
		v, found, err := d.h.OpenPackagesRequest("kid")
		if err != nil || !found || v.ID != open || v.Overdue {
			t.Fatalf("got %+v found %v, %v; overdue ones %d", v, found, err, len(ids))
		}
	})
}

// finAddRecordsAfterSend sends one request and adds two more open records
// after it, all three to go overdue, and returns their ids.
func finAddRecordsAfterSend(t *testing.T, d *dfHub) []string {
	t.Helper()
	first := d.sendPlanning(t, groups("base"))
	more := finAddRecords(t, d, d.clock.Now().Add(time.Second), pkgrequest.StatePlanning, pkgrequest.StateRequested)
	return append([]string{first}, more...)
}
