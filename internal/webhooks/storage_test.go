package webhooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestSubscriptionStore (storage): create validates, the secret is random
// and returned once, the file is private, remove and the delivery listing
// know which subscriptions exist.
func TestSubscriptionStore(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	subs, err := st.ListSubscriptions()
	if err != nil || subs == nil || len(subs) != 0 {
		t.Fatalf("empty store lists %v, %v (want an empty list, not nil)", subs, err)
	}
	for _, tc := range []struct {
		why    string
		name   string
		url    string
		events []string
		want   error
	}{
		{"no name", "  ", "https://example.com/h", []string{"machine.online"}, ErrBadName},
		{"no events", "a", "https://example.com/h", nil, ErrNoEvents},
		{"unknown event", "a", "https://example.com/h", []string{"machine.exploded"}, ErrBadEvent},
		{"duplicate event", "a", "https://example.com/h", []string{"machine.online", "machine.online"}, ErrBadEvent},
		{"plain http", "a", "http://example.com/h", []string{"machine.online"}, ErrBadURL},
		{"no scheme", "a", "example.com/h", []string{"machine.online"}, ErrBadURL},
		{"credentials", "a", "https://user:pw@example.com/h", []string{"machine.online"}, ErrBadURL},
	} {
		_, secret, err := st.AddSubscription(tc.name, tc.url, tc.events)
		if !errors.Is(err, tc.want) || secret != "" {
			t.Errorf("%s: err %v, secret %q", tc.why, err, secret)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, subsFile)); !os.IsNotExist(err) {
		t.Fatalf("a refused subscription left a file: %v", err)
	}

	// Every event of the vocabulary may be subscribed, the reserved ones too.
	a, secretA, err := st.AddSubscription("all", "https://example.com/a", Events)
	if err != nil {
		t.Fatalf("add with every event: %v", err)
	}
	b, secretB, err := st.AddSubscription("local", "http://127.0.0.1:9/b", []string{"admin.login_failed"})
	if err != nil {
		t.Fatalf("add loopback: %v", err)
	}
	for _, s := range []string{secretA, secretB} {
		if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
			t.Errorf("secret %q is not 64 hex chars", s)
		}
	}
	if secretA == secretB || a.ID == b.ID || !strings.HasPrefix(a.ID, "wh-") || a.Secret != secretA {
		t.Errorf("ids and secrets: %q %q", a.ID, b.ID)
	}
	if a.CreatedAt.IsZero() || a.CreatedAt.Location() != time.UTC {
		t.Errorf("createdAt %v", a.CreatedAt)
	}
	subs, err = st.ListSubscriptions()
	if err != nil || len(subs) != 2 || subs[0].ID != a.ID || subs[1].ID != b.ID || subs[1].Secret != secretB {
		t.Fatalf("list: %v, %+v", err, subs)
	}
	if len(subs[0].Events) != len(Events) || subs[0].URL != "https://example.com/a" || subs[0].Name != "all" || !subs[0].CreatedAt.Equal(a.CreatedAt) {
		t.Errorf("stored subscription: %+v", subs[0])
	}

	// The file holds the fields of the contract and is private.
	raw, err := os.ReadFile(filepath.Join(dir, subsFile))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk []map[string]any
	if err := json.Unmarshal(raw, &onDisk); err != nil || len(onDisk) != 2 {
		t.Fatalf("subscriptions.json: %v: %s", err, raw)
	}
	for _, key := range []string{"id", "name", "url", "events", "secret", "createdAt"} {
		if _, ok := onDisk[0][key]; !ok {
			t.Errorf("subscriptions.json has no %q field", key)
		}
	}
	if len(onDisk[0]) != 6 {
		t.Errorf("subscriptions.json fields: %v", onDisk[0])
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, subsFile))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("subscriptions.json mode %v, want 0600", fi.Mode().Perm())
		}
	}

	if ds, err := st.Deliveries(a.ID); err != nil || ds == nil || len(ds) != 0 {
		t.Fatalf("deliveries of a fresh subscription: %v, %v", ds, err)
	}
	if _, err := st.Deliveries("wh-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deliveries of an unknown subscription: %v", err)
	}
	if err := st.RemoveSubscription("wh-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove unknown: %v", err)
	}
	if err := st.RemoveSubscription(a.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	subs, err = st.ListSubscriptions()
	if err != nil || len(subs) != 1 || subs[0].ID != b.ID {
		t.Fatalf("list after remove: %v, %+v", err, subs)
	}
	if _, err := st.Deliveries(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deliveries of a removed subscription: %v", err)
	}
	// Nothing but the storage file is left behind: no lock, no temp file.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != subsFile {
			t.Errorf("left behind: %s", e.Name())
		}
	}
}

// An unknown event is refused with ErrBadEvent, and the error names the
// refused event first, then every valid event in the order of Events, so the
// CLI and the HTTP API can say what to subscribe instead.
func TestUnknownEventErrorNamesValidEvents(t *testing.T) {
	if len(Events) == 0 {
		t.Fatal("the event vocabulary is empty")
	}
	st := NewStore(t.TempDir())
	_, secret, err := st.AddSubscription("ops", "https://example.com/h", []string{"machine.online", "machine.exploded"})
	if !errors.Is(err, ErrBadEvent) || secret != "" {
		t.Fatalf("unknown event: err %v, secret %q", err, secret)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, `webhooks: unknown event: "machine.exploded"`) {
		t.Fatalf("the error does not start with the refused event: %q", msg)
	}
	last := -1
	for _, e := range Events {
		i := strings.Index(msg, e)
		switch {
		case i < 0:
			t.Errorf("the error does not name the valid event %q: %q", e, msg)
		case i < last:
			t.Errorf("the error names %q out of the order of Events: %q", e, msg)
		default:
			last = i
		}
	}
}

// A subscription without events is refused with ErrNoEvents, whose text
// names every valid event in the order of Events, like the unknown-event
// error, so the CLI and the HTTP API say what to subscribe.
func TestNoEventsErrorNamesValidEvents(t *testing.T) {
	const prefix = "webhooks: at least one event is required (valid: "
	dir := t.TempDir()
	st := NewStore(dir)
	for _, events := range [][]string{nil, {}} {
		_, secret, err := st.AddSubscription("ops", "https://example.com/h", events)
		if !errors.Is(err, ErrNoEvents) || secret != "" {
			t.Fatalf("events %#v: err %v, secret %q", events, err, secret)
		}
		msg := err.Error()
		list, ok := strings.CutPrefix(msg, prefix)
		if !ok || !strings.HasSuffix(list, ")") {
			t.Fatalf("events %#v: error %q, want %q, the valid events and \")\"", events, msg, prefix)
		}
		// The emitted events, then the reserved ones after the marker: all of
		// Events, in order, each in its own part.
		emitted, reserved, marked := strings.Cut(strings.TrimSuffix(list, ")"), "; not emitted yet: ")
		if marked != (len(ReservedEvents()) > 0) {
			t.Fatalf("events %#v: marker present %v with reserved events %v: %q", events, marked, ReservedEvents(), msg)
		}
		if got := strings.Split(emitted, ", "); strings.Join(got, "\n") != strings.Join(EmittedEvents(), "\n") {
			t.Fatalf("events %#v: the error names %q before the marker, want the emitted events in order %q", events, got, EmittedEvents())
		}
		if marked {
			if got := strings.Split(reserved, ", "); strings.Join(got, "\n") != strings.Join(ReservedEvents(), "\n") {
				t.Fatalf("events %#v: the error names %q after the marker, want the reserved events in order %q", events, got, ReservedEvents())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, subsFile)); !os.IsNotExist(err) {
		t.Fatalf("a refused subscription left a file: %v", err)
	}
}

// TestValidateSubscriptionName (D8): 1 to 64 characters, the first a letter
// or digit, the rest letters, digits, '.', '_' or '-'.
func TestValidateSubscriptionName(t *testing.T) {
	for _, ok := range []string{"a", "7", "ops", "Slack-Alerts", "x.y_z-w", "ci.01", strings.Repeat("n", 64)} {
		if err := ValidateSubscriptionName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", " ops", "ops ", ".ops", "-ops", "_ops", "o ps", "ops\n2026/12/09 agent=laptop", "ops\x1b[2J",
		"über", "a/b", "a:b", "a\\b", "a\tb", strings.Repeat("n", 65),
	} {
		err := ValidateSubscriptionName(bad)
		if !errors.Is(err, ErrBadName) {
			t.Errorf("%q: got %v, want ErrBadName", bad, err)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("the error repeats the refused name: %v", err)
		}
	}
	// The store applies it.
	if _, _, err := NewStore(t.TempDir()).AddSubscription("ops\nforged", "https://example.com/h", []string{"machine.online"}); !errors.Is(err, ErrBadName) {
		t.Fatalf("a name with a line break was stored: %v", err)
	}
}

// TestSubscriptionDuplicateAndLimit (D8): names are unique and a hub holds
// at most 20 subscriptions.
func TestSubscriptionDuplicateAndLimit(t *testing.T) {
	st := NewStore(t.TempDir())
	first, _, err := st.AddSubscription("dup", "https://example.com/h", []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	if _, secret, err := st.AddSubscription("dup", "https://example.org/other", []string{"machine.offline"}); !errors.Is(err, ErrDuplicateName) || secret != "" {
		t.Fatalf("duplicate name: %v", err)
	}
	for i := 1; i < maxSubscriptions; i++ {
		if _, _, err := st.AddSubscription(fmt.Sprintf("sub-%02d", i), "https://example.com/h", []string{"machine.online"}); err != nil {
			t.Fatalf("subscription %d of %d: %v", i+1, maxSubscriptions, err)
		}
	}
	if _, _, err := st.AddSubscription("one-too-many", "https://example.com/h", []string{"machine.online"}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("subscription %d: %v", maxSubscriptions+1, err)
	}
	subs, _ := st.ListSubscriptions()
	if len(subs) != maxSubscriptions {
		t.Fatalf("%d subscriptions stored, want %d", len(subs), maxSubscriptions)
	}
	if err := st.RemoveSubscription(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddSubscription("dup", "https://example.com/h", []string{"machine.online"}); err != nil {
		t.Fatalf("a freed name and slot: %v", err)
	}
	if maxSubscriptions != 20 {
		t.Errorf("limit moved: %d", maxSubscriptions)
	}
}

// TestPlainHTTPRules (group 8): https anywhere, plain http to loopback names
// and literals only, never credentials in the URL.
func TestPlainHTTPRules(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"http://127.0.0.1:8080/hook", true},
		{"http://localhost:8080/hook", true},
		{"http://LOCALHOST:8080/hook", true},
		{"HTTP://localhost./hook", true},
		{"http://hook.localhost:9000/x", true}, // the dialer checks where it really goes
		{"http://[::1]:8080/hook", true},
		{"http://[::ffff:127.0.0.1]/hook", true},
		{"http://127.9.9.9/hook", true},
		{"https://example.com/hook", true},
		{"https://10.0.0.5:8443/hook", true},
		{"http://example.com/hook", false},
		{"http://10.0.0.5/hook", false},
		{"http://0.0.0.0/hook", false},
		{"http://192.168.1.10:8080/hook", false},
		{"http://localhost.example.com/hook", false},
		{"http://127.0.0.1.example.com/hook", false},
		{"http://2130706433/hook", false},
		{"http://[fe80::1%25eth0]/hook", false},
		{"ftp://127.0.0.1/hook", false},
		{"file:///etc/passwd", false},
		{"https:example.com", false},
		{"//127.0.0.1/hook", false},
		{"127.0.0.1:8080/hook", false},
		{"https://", false},
		{"https://:443/", false},
		{"", false},
		{"https://user:pw@example.com/hook", false},
		{"https://token@example.com/hook", false},
		{"http://user@localhost/hook", false},
		{"https://@example.com/hook", false},
		{"https://example.com/" + strings.Repeat("p", maxURLBytes), false},
		{"https://example.com/a\nb", false},
	} {
		err := ValidateURL(tc.url)
		if tc.ok && err != nil {
			t.Errorf("%q refused: %v", tc.url, err)
		}
		if !tc.ok && !errors.Is(err, ErrBadURL) {
			t.Errorf("%q: got %v, want ErrBadURL", tc.url, err)
		}
	}
	// The refusal says why without repeating the credential.
	err := ValidateURL("https://user:hunter2@example.com/hook")
	if !strings.Contains(err.Error(), "credentials") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("credentials refusal: %v", err)
	}
}

// TestDeliveryLogFile (storage): one JSON line per attempt with the fields
// of the contract, in a private file.
func TestDeliveryLogFile(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	recs := []DeliveryAttempt{
		{ID: "dl-000001", Subscription: "wh-1", Event: "machine.online", Attempt: 1, Status: StatusPending, HTTPStatus: 500, NextRetryAt: "2026-12-01T10:00:10Z", TS: "2026-12-01T10:00:00Z", Payload: `{"event":"machine.online"}`, Error: "HTTP 500"},
		{ID: "dl-000001", Subscription: "wh-1", Event: "machine.online", Attempt: 2, Status: StatusDelivered, HTTPStatus: 200, TS: "2026-12-01T10:00:10Z", Payload: `{"event":"machine.online"}`},
		{ID: "dl-000002", Subscription: "wh-1", Event: "machine.online", Attempt: 1, Status: StatusDelivered, HTTPStatus: 204, TS: "2026-12-01T10:00:20Z", Payload: `{"event":"machine.online"}`, ResendOf: "dl-000001"},
	}
	for _, rec := range recs {
		if err := s.appendDelivery(rec); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, deliveriesFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(recs) {
		t.Fatalf("%d lines for %d attempts: %s", len(lines), len(recs), raw)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 1: %v", err)
	}
	for _, key := range []string{"id", "subscription", "event", "attempt", "status", "httpStatus", "nextRetryAt", "ts", "payload", "error"} {
		if _, ok := first[key]; !ok {
			t.Errorf("record has no %q field: %s", key, lines[0])
		}
	}
	if len(first) != 10 {
		t.Errorf("record fields: %v", first)
	}
	if !strings.Contains(lines[2], `"resendOf":"dl-000001"`) || strings.Contains(lines[1], "resendOf") || strings.Contains(lines[1], `"error"`) {
		t.Errorf("optional fields: %s / %s", lines[1], lines[2])
	}
	if got := readLog(t, dir); len(got) != 3 || got[0] != recs[0] || got[1] != recs[1] || got[2] != recs[2] {
		t.Errorf("round trip: %+v", got)
	}
	// findDelivery answers with the latest record of the delivery.
	if got, err := s.findDelivery("dl-000001"); err != nil || got != recs[1] {
		t.Errorf("findDelivery: %+v, %v", got, err)
	}
	if _, err := s.findDelivery("dl-nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("findDelivery of an unknown id: %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, deliveriesFile))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("deliveries.jsonl mode %v, want 0600", fi.Mode().Perm())
		}
	}
}

// TestRotation (storage): appending past rotateAt rotates and keeps current
// + 4; listing and lookup read the rotated files too, newest first.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	sub, _, err := s.AddSubscription("rot", "https://example.com/hook", []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// Three records of this size fit under rotateAt, a fourth does not: 20
	// appends rotate six times, two more than are kept. The kept files hold
	// records 6 to 19.
	const records, firstKept = 20, 6
	big := strings.Repeat("x", 256*1024)
	id := func(i int) string { return fmt.Sprintf("dl-%06d", i) }
	for i := 0; i < records; i++ {
		rec := DeliveryAttempt{ID: id(i), Subscription: sub.ID, Event: "machine.online",
			Attempt: 1, Status: StatusDelivered, TS: time.Now().UTC().Format(time.RFC3339), Payload: big}
		if err := s.appendDelivery(rec); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	var jsonl []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "deliveries") && strings.HasSuffix(e.Name(), ".jsonl") {
			jsonl = append(jsonl, e.Name())
		}
	}
	if n := len(jsonl); n != rotatedRetention+1 {
		t.Fatalf("rotation kept %d files %v, want exactly current+%d", n, jsonl, rotatedRetention)
	}
	for _, name := range jsonl {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() > rotateAt {
			t.Errorf("%s is %d bytes, over the %d limit", name, fi.Size(), rotateAt)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, fi.Mode().Perm())
		}
	}
	// The listing reads the current and every kept rotated file, newest
	// first, and loses nothing between files.
	ds, err := s.Deliveries(sub.ID)
	if err != nil {
		t.Fatalf("read after rotation: %v", err)
	}
	if len(ds) != records-firstKept {
		t.Fatalf("listing has %d records, want %d (records %d to %d)", len(ds), records-firstKept, firstKept, records-1)
	}
	for i, rec := range ds {
		if want := id(records - 1 - i); rec.ID != want {
			t.Fatalf("listing position %d holds %s, want %s (newest first)", i, rec.ID, want)
		}
	}
	// A delivery in the oldest kept rotated file can still be found (and so
	// resent); one in a trimmed file is gone.
	if got, err := s.findDelivery(id(firstKept)); err != nil || got.ID != id(firstKept) {
		t.Fatalf("delivery in a rotated file: %+v, %v", got, err)
	}
	if _, err := s.findDelivery(id(0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a delivery of a trimmed file was found: %v", err)
	}
}

// TestRotationOrderSurvivesClockSkew: a rotated file named by a clock that
// was ahead still sorts before the next rotation, so the newest records are
// never the ones trimmed.
func TestRotationOrderSurvivesClockSkew(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	sub, _, err := s.AddSubscription("skew", "https://example.com/hook", []string{"machine.online"})
	if err != nil {
		t.Fatal(err)
	}
	// Four rotated files from a clock far ahead of this one.
	const ahead = int64(9_000_000_000_000_000_000)
	for i := int64(0); i < rotatedRetention; i++ {
		rec := DeliveryAttempt{ID: fmt.Sprintf("dl-ahead%d", i), Subscription: sub.ID, Event: "machine.online", Attempt: 1, Status: StatusDelivered, TS: "2026-12-01T10:00:00Z", Payload: "{}"}
		line, _ := json.Marshal(rec)
		name := filepath.Join(dir, fmt.Sprintf("%s%d%s", rotatedPrefix, ahead+i, rotatedSuffix))
		if err := os.WriteFile(name, append(line, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	big := strings.Repeat("x", 600*1024)
	for _, id := range []string{"dl-now1", "dl-now2"} { // the second append rotates the first away
		if err := s.appendDelivery(DeliveryAttempt{ID: id, Subscription: sub.ID, Event: "machine.online", Attempt: 1, Status: StatusDelivered, TS: "2026-12-01T10:00:00Z", Payload: big}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("%s%d%s", rotatedPrefix, ahead+rotatedRetention, rotatedSuffix))); err != nil {
		t.Fatalf("the new rotated file does not sort after the ones from the clock ahead: %v", err)
	}
	ds, err := s.Deliveries(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rec := range ds {
		got = append(got, rec.ID)
	}
	if want := "[dl-now2 dl-now1 dl-ahead3 dl-ahead2 dl-ahead1]"; fmt.Sprint(got) != want {
		t.Fatalf("listing %v, want %s (the oldest file trimmed, the newest kept)", got, want)
	}
}

// TestLogSkipsTornLine (storage): a line cut short by a crash hides neither
// the records around it nor the ones appended after it, and a read reports
// what it skipped once.
func TestLogSkipsTornLine(t *testing.T) {
	dir := t.TempDir()
	var logs logBuffer
	s := newStore(dir, nil)
	s.log = logs.logger()
	sub, _, err := s.AddSubscription("torn", "https://example.com/hook", []string{"machine.online"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	rec := DeliveryAttempt{ID: "dl-000001", Subscription: sub.ID, Event: "machine.online", Attempt: 1, Status: StatusDelivered, TS: "2026-12-01T10:00:00Z", Payload: "{}"}
	appendRaw := func(text string) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dir, deliveriesFile), os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.appendDelivery(rec); err != nil {
		t.Fatal(err)
	}
	// A crash cut the next write short: no newline, so a careless append
	// would glue the following record to it.
	appendRaw(`{"id":"dl-000002","subscription":"` + sub.ID + `","eve`)
	rec.ID = "dl-000003"
	if err := s.appendDelivery(rec); err != nil {
		t.Fatal(err)
	}
	appendRaw("not json at all\n\n")
	rec.ID = "dl-000004"
	if err := s.appendDelivery(rec); err != nil {
		t.Fatal(err)
	}
	for read := 1; read <= 2; read++ {
		ds, err := s.Deliveries(sub.ID)
		if err != nil {
			t.Fatalf("deliveries with a torn line: %v", err)
		}
		if len(ds) != 3 || ds[0].ID != "dl-000004" || ds[1].ID != "dl-000003" || ds[2].ID != "dl-000001" {
			t.Fatalf("records around the torn lines: %+v", ds)
		}
		if got := logs.count("skipped 2 unreadable line(s)"); got != read {
			t.Fatalf("after %d reads the skip was reported %d times: %q", read, got, logs.String())
		}
	}
	if _, err := s.findDelivery("dl-000003"); err != nil {
		t.Fatalf("the record after the torn line cannot be found: %v", err)
	}
}

// TestLock (storage): the dedicated lock file excludes concurrent holders and
// a stale lock is recovered.
func TestLock(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, nil)
	lockPath := filepath.Join(dir, lockFile)
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	oldWait := lockWait
	lockWait = 50 * time.Millisecond
	defer func() { lockWait = oldWait }()
	ran := false
	if err := s.withLock(func() error { ran = true; return nil }); err == nil {
		t.Fatal("held lock not respected")
	}
	if ran {
		t.Fatal("the function ran without the lock")
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("a waiter that gave up removed the holder's lock: %v", err)
	}
	// A stale lock (older than lockStaleAfter) is recovered.
	oldStale := lockStaleAfter
	lockStaleAfter = 1 * time.Millisecond
	defer func() { lockStaleAfter = oldStale }()
	// Age the lock file itself, so no wait depends on the clock's step.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, past, past); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.withLock(func() error { ran = true; return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stale lock not recovered: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale lock recovery timed out")
	}
	if !ran {
		t.Fatal("the function did not run under the recovered lock")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("the lock was not released: %v", err)
	}
}

// TestLockExcludes (storage): holders of the lock never overlap, across
// store handles on one directory (the hub, the panel and the CLI each open
// their own).
func TestLockExcludes(t *testing.T) {
	dir := t.TempDir()
	var inside, overlaps atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := newStore(dir, nil)
			for j := 0; j < 5; j++ {
				err := s.withLock(func() error {
					if inside.Add(1) != 1 {
						overlaps.Add(1)
					}
					runtime.Gosched()
					inside.Add(-1)
					return nil
				})
				if err != nil {
					t.Errorf("lock: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if n := overlaps.Load(); n != 0 {
		t.Fatalf("%d holders overlapped", n)
	}
}

// TestStoreResend covers the deprecated Store.Resend that internal/web calls
// until it moves to the Resender: one synchronous attempt of the stored
// payload as a new delivery under a fresh signature, marked as a resend.
func TestStoreResend(t *testing.T) {
	dir := t.TempDir()
	srv := newCountingServer(500)
	hs := httptest.NewServer(srv.handler())
	defer hs.Close()
	st := NewStore(dir)
	sub, secret, err := st.AddSubscription("resend", hs.URL, []string{"hosts.changed"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// A delivery from yesterday that ran out of retries.
	payload := `{"event":"hosts.changed","ts":"2026-12-01T10:00:00Z","machine":"laptop","profile":"dev"}`
	old := DeliveryAttempt{ID: "dl-000001", Subscription: sub.ID, Event: "hosts.changed", Attempt: 7,
		Status: StatusFailed, HTTPStatus: 500, TS: "2026-12-01T10:00:00Z", Payload: payload, Error: "HTTP 500"}
	if err := st.s.appendDelivery(old); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// The target is still down: the resend is failed at once, no retry.
	rec, err := st.Resend(old.ID)
	if err != nil {
		t.Fatalf("resend to a failing target: %v", err)
	}
	if rec.Status != StatusFailed || rec.HTTPStatus != 500 || rec.Error != "HTTP 500" || rec.NextRetryAt != "" ||
		rec.Attempt != 1 || rec.ID == old.ID || rec.ResendOf != old.ID {
		t.Fatalf("failed resend record: %+v", rec)
	}

	// The target is back.
	srv.status.Store(200)
	rec, err = st.Resend(old.ID)
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	if rec.Status != StatusDelivered || rec.HTTPStatus != 200 || rec.Error != "" || rec.Attempt != 1 || rec.ID == old.ID ||
		rec.Subscription != sub.ID || rec.Event != old.Event || rec.Payload != payload || rec.ResendOf != old.ID {
		t.Fatalf("resend record: %+v", rec)
	}
	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("target got %d requests, want 2 (one per resend, no retry)", len(reqs))
	}
	for _, r := range reqs {
		if r.body != payload {
			t.Errorf("resent body differs from the stored payload: %s", r.body)
		}
		// Fresh: it verifies against the clock of now, not of the old attempt.
		if err := VerifySignature(secret, r.signature, []byte(r.body), time.Now()); err != nil {
			t.Errorf("resent signature: %v", err)
		}
	}
	ds, err := st.Deliveries(sub.ID)
	if err != nil || len(ds) != 3 {
		t.Fatalf("log after two resends: %v, %d records", err, len(ds))
	}
	if ds[0] != rec || ds[2] != old {
		t.Errorf("log (newest first): %+v", ds)
	}

	if _, err := st.Resend("dl-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend of an unknown delivery: %v", err)
	}
	if err := st.RemoveSubscription(sub.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := st.Resend(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resend to a removed subscription: %v", err)
	}
	if got := len(srv.requests()); got != 2 {
		t.Fatalf("a refused resend still reached the target (%d requests)", got)
	}
}
