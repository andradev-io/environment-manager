package webhooks

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	subsFile       = "subscriptions.json"
	deliveriesFile = "deliveries.jsonl"
	lockFile       = "subscriptions.lock"
	// rotateAt is the deliveries.jsonl size that triggers rotation; the log
	// keeps the current file plus rotatedRetention rotated files (audit-log
	// pattern in internal/web/audit.go, reimplemented locally).
	rotateAt         = 1 << 20 // 1 MiB
	rotatedRetention = 4
	// rotatedPrefix and rotatedSuffix frame a rotated log's file name:
	// deliveries-<unixnano>.jsonl.
	rotatedPrefix = "deliveries-"
	rotatedSuffix = ".jsonl"
	// maxSubscriptions caps the subscriptions of one hub (decision D8), like
	// the 20 active API tokens.
	maxSubscriptions = 20
	// maxURLBytes bounds a subscription URL; a webhook URL is never longer.
	maxURLBytes = 2048
	// maxNameBytes is the longest subscription name (D8).
	maxNameBytes = 64
)

// Lock timings are variables so tests can shorten them.
var (
	lockStaleAfter = 30 * time.Second
	lockWait       = 10 * time.Second
)

// Errors returned by storage functions. ErrNoEvents names every valid event
// as EventChoices does (the order of Events, the reserved ones marked), as
// the unknown-event error does, so the caller can correct the request
// without the docs (Go initialises it after Events and reservedEvents, which
// it depends on).
var (
	ErrNotFound = errors.New("webhooks: not found")
	ErrBadURL   = errors.New("webhooks: url must be https (plain http only to loopback hosts)")
	ErrNoEvents = errors.New("webhooks: at least one event is required (valid: " + EventChoices() + ")")
	ErrBadEvent = errors.New("webhooks: unknown event")
)

// refinedError is an error with a message of its own that still matches a
// broader sentinel (errors.Is), so callers map it like that sentinel while
// the text says what exactly went wrong.
type refinedError struct {
	msg  string
	base error
}

func (e refinedError) Error() string { return e.msg }
func (e refinedError) Unwrap() error { return e.base }

var (
	errURLCredentials = refinedError{"webhooks: credentials in the url are not allowed", ErrBadURL}
	errURLTooLong     = refinedError{fmt.Sprintf("webhooks: url is too long (at most %d bytes)", maxURLBytes), ErrBadURL}
)

// Events is the full event vocabulary. dotfiles.changed (phase E) is emitted
// when a remote pull, link or unlink changed the machine; its payload keys are
// event, ts, machine and op. packages.* (phase F) are emitted by the hub from
// the machines' package request reports (internal/remote, hub_packages.go):
// requested when the machine has the plan waiting for approval, approved when
// a person at the machine approved it, finished, and failed (failed,
// rejected, expired, cancelled, plan_changed), each at most once per request,
// with the payload keys event, ts, machine, request and state, plus error (a
// fixed text) on packages.failed. admin.created (phase G) is emitted once,
// when the first-run setup page created the admin; its payload keys are
// event, ts, user and ip. No event is reserved today (reserved.go).
var Events = []string{
	"machine.online",
	"machine.offline",
	"machine.inventory_changed",
	"profile.changed",
	"hosts.changed",
	"operation.failed",
	"admin.login_failed",
	"admin.created",
	"dotfiles.changed",
	// Phase F package requests, emitted from the machines' reports.
	"packages.requested",
	"packages.approved",
	"packages.finished",
	"packages.failed",
}

// ValidEvent reports whether event is a known event string.
func ValidEvent(event string) bool {
	for _, e := range Events {
		if e == event {
			return true
		}
	}
	return false
}

// Subscription is one webhook subscription. Secret is the signing secret; it
// is stored in plain text (the hub must have it to sign) but is NEVER served
// back by the API.
type Subscription struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	Secret    string    `json:"secret"`
	CreatedAt time.Time `json:"createdAt"`
}

// DeliveryAttempt is one logged attempt of one delivery. Payload is the
// delivered body (names only), kept so resend can re-queue it.
type DeliveryAttempt struct {
	ID           string `json:"id"`
	Subscription string `json:"subscription"`
	Event        string `json:"event"`
	Attempt      int    `json:"attempt"`
	Status       string `json:"status"` // delivered | pending | failed
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	NextRetryAt  string `json:"nextRetryAt,omitempty"`
	TS           string `json:"ts"`
	Payload      string `json:"payload"`
	// Error is a short reason for a failed or pending attempt ("timeout",
	// "redirect refused", "HTTP 500", "subscription removed", ...). It never
	// holds the receiver's response body.
	Error string `json:"error,omitempty"`
	// ResendOf is the delivery id this delivery re-sends, when it is a resend.
	ResendOf string `json:"resendOf,omitempty"`
}

// Delivery statuses (decision D13). An attempt that will be retried is
// pending and NextRetryAt says when; the last attempt of a delivery is
// delivered (a 2xx answer) or failed, without NextRetryAt: the retry window
// closed, the answer was a redirect, the subscription was removed, or the
// hub stopped before the next attempt. A record for an attempt that was due
// but not made (removed subscription, hub stopped) has no HTTPStatus.
const (
	StatusDelivered = "delivered"
	StatusPending   = "pending"
	StatusFailed    = "failed"
)

// ValidateURL enforces the URL rules: https to any host, or plain http to a
// loopback host (localhost, *.localhost, 127.0.0.0/8, ::1). A name is only a
// promise; the plain http dialer checks the address the name resolved to
// (loopbackOnly). A URL with user info is refused: credentials would sit in
// subscriptions.json and be sent to whatever the host is.
func ValidateURL(raw string) error {
	if len(raw) > maxURLBytes {
		return errURLTooLong
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return ErrBadURL
	}
	if u.User != nil {
		return errURLCredentials
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if loopbackHost(u.Hostname()) {
			return nil
		}
	}
	return ErrBadURL
}

// loopbackHost reports a host name or literal that stands for this machine.
func loopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidateSubscriptionName enforces the name rule (decision D8): 1 to 64
// characters, the first a letter or digit, the rest letters, digits, '.',
// '_' or '-'. A valid name is safe in a log line, a terminal table and a
// file. The error wraps ErrBadName and never repeats the name.
func ValidateSubscriptionName(name string) error {
	if name == "" || len(name) > maxNameBytes {
		return fmt.Errorf("%w: use 1 to %d characters", ErrBadName, maxNameBytes)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '.' && c != '_' && c != '-')) {
			return fmt.Errorf("%w: use letters, digits, '.', '_' or '-', starting with a letter or digit", ErrBadName)
		}
	}
	return nil
}

// validateEvents checks an event list: at least one, all known, none twice.
func validateEvents(events []string) error {
	if len(events) == 0 {
		return ErrNoEvents
	}
	seen := map[string]bool{}
	for _, e := range events {
		if !ValidEvent(e) {
			// Name every valid event, in the order of Events and the
			// reserved ones marked, so the caller can correct the request
			// without the docs.
			return fmt.Errorf("%w: %q (valid: %s)", ErrBadEvent, e, EventChoices())
		}
		if seen[e] {
			return fmt.Errorf("%w: duplicate %q", ErrBadEvent, e)
		}
		seen[e] = true
	}
	return nil
}

// store is the on-disk webhook storage in dir (0600 files, dedicated
// cross-process lock, same pattern as HubState.withLock, reimplemented
// locally so this package stays a leaf).
type store struct {
	dir string
	now func() time.Time
	log *log.Logger // reports what a read had to skip
	mu  sync.Mutex  // serializes this store's own callers ahead of the file lock
}

func newStore(dir string, now func() time.Time) *store {
	if now == nil {
		now = time.Now
	}
	return &store{dir: dir, now: now, log: log.Default()}
}

// withLock runs fn under the dedicated cross-process lock file. Every read
// and write of the storage files happens inside it, so no file is open
// elsewhere while one is renamed (Windows refuses to rename an open file)
// and a reader never sees half of an append.
func (s *store) withLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(s.dir, lockFile)
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			f.Close()
			break
		}
		// Windows answers "access denied", not "exists", while the previous
		// holder's lock file is still being deleted.
		busy := runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
		if !busy && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, serr := os.Stat(p); serr == nil && time.Since(st.ModTime()) > lockStaleAfter {
			// The holder died. Retry at once only when the stale file is
			// really gone; a failed removal waits like any held lock, so it
			// can never spin.
			if rerr := os.Remove(p); rerr == nil || errors.Is(rerr, os.ErrNotExist) {
				continue
			}
		}
		if time.Now().After(deadline) {
			if busy {
				return err
			}
			return fmt.Errorf("webhook storage is locked (%s); remove it if no envmgr parent command is running", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(p)
	return fn()
}

// randomHex returns n random bytes in hex. crypto/rand.Read never fails
// since Go 1.24 (a broken source ends the program), so there is no error to
// handle on a request path.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newDeliveryID returns a fresh delivery id, shared by all attempts of one
// delivery.
func newDeliveryID() string { return "dl-" + randomHex(6) }

// AddSubscription creates a subscription (name, URL and events validated;
// the name unique; at most maxSubscriptions), stores it atomically and
// returns it with its signing secret, which is shown once and never served
// back. Validation errors wrap ErrBadName, ErrBadURL, ErrNoEvents or
// ErrBadEvent; a taken name ErrDuplicateName; a full list ErrTooMany.
func (s *store) AddSubscription(name, rawURL string, events []string) (Subscription, string, error) {
	if err := ValidateSubscriptionName(name); err != nil {
		return Subscription{}, "", err
	}
	if err := validateEvents(events); err != nil {
		return Subscription{}, "", err
	}
	if err := ValidateURL(rawURL); err != nil {
		return Subscription{}, "", err
	}
	secret := randomHex(32)
	created := s.now().UTC().Truncate(time.Second)
	var sub Subscription
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		for _, su := range subs {
			if su.Name == name {
				return fmt.Errorf("%w: %q", ErrDuplicateName, name)
			}
		}
		if len(subs) >= maxSubscriptions {
			return fmt.Errorf("%w (at most %d); remove one first", ErrTooMany, maxSubscriptions)
		}
		sub = Subscription{ID: newSubscriptionID(subs), Name: name, URL: rawURL,
			Events: append([]string(nil), events...), Secret: secret, CreatedAt: created}
		return s.writeSubsLocked(append(subs, sub))
	})
	if err != nil {
		return Subscription{}, "", err
	}
	return sub, secret, nil
}

// newSubscriptionID returns an id no subscription in subs has.
func newSubscriptionID(subs []Subscription) string {
	for {
		id := "wh-" + randomHex(6)
		taken := false
		for _, su := range subs {
			taken = taken || su.ID == id
		}
		if !taken {
			return id
		}
	}
}

func (s *store) readSubsLocked() ([]Subscription, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, subsFile))
	if errors.Is(err, os.ErrNotExist) {
		return []Subscription{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Subscription
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", subsFile, err)
	}
	if out == nil {
		out = []Subscription{}
	}
	return out, nil
}

func (s *store) writeSubsLocked(subs []Subscription) error {
	b, err := json.MarshalIndent(subs, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.dir, subsFile), b)
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ListSubscriptions returns all subscriptions, in creation order.
func (s *store) ListSubscriptions() ([]Subscription, error) {
	var subs []Subscription
	err := s.withLock(func() error {
		var err error
		subs, err = s.readSubsLocked()
		return err
	})
	return subs, err
}

// RemoveSubscription deletes the subscription with id. Deliveries of it
// that wait for an attempt end "subscription removed" before that attempt.
func (s *store) RemoveSubscription(id string) error {
	return s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		out := subs[:0]
		found := false
		for _, su := range subs {
			if su.ID == id {
				found = true
				continue
			}
			out = append(out, su)
		}
		if !found {
			return fmt.Errorf("%w: subscription %q", ErrNotFound, id)
		}
		return s.writeSubsLocked(out)
	})
}

// subscriptionByID returns the subscription with id, or ErrNotFound.
func (s *store) subscriptionByID(id string) (Subscription, error) {
	var (
		out   Subscription
		found bool
	)
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		out, found = findSubscription(subs, id)
		return nil
	})
	if err != nil {
		return Subscription{}, err
	}
	if !found {
		return Subscription{}, fmt.Errorf("%w: subscription %q", ErrNotFound, id)
	}
	return out, nil
}

func findSubscription(subs []Subscription, id string) (Subscription, bool) {
	for _, su := range subs {
		if su.ID == id {
			return su, true
		}
	}
	return Subscription{}, false
}

// appendDeliveries appends attempt records under one lock (a stopping hub
// may record many at once). Rotation happens before the append that would
// push the file past rotateAt (audit-log pattern), so the current file
// always holds the newest record.
func (s *store) appendDeliveries(recs ...DeliveryAttempt) error {
	if len(recs) == 0 {
		return nil
	}
	lines := make([][]byte, 0, len(recs))
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		lines = append(lines, append(b, '\n'))
	}
	return s.withLock(func() error {
		for _, line := range lines {
			if err := s.appendLineLocked(line); err != nil {
				return err
			}
		}
		return nil
	})
}

// appendDelivery appends one attempt record.
func (s *store) appendDelivery(d DeliveryAttempt) error { return s.appendDeliveries(d) }

func (s *store) appendLineLocked(line []byte) error {
	path := filepath.Join(s.dir, deliveriesFile)
	size, torn, err := logTail(path)
	if err != nil {
		return err
	}
	if size > 0 && size+int64(len(line)) > rotateAt {
		if err := s.rotateLocked(path); err != nil {
			return err
		}
		torn = false
	}
	if torn {
		// The last write was cut short (a crash): end that line first, so
		// it cannot swallow this record when the log is read.
		line = append([]byte{'\n'}, line...)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// logTail returns the size of the log at path and whether its last line is
// unfinished (no trailing newline). A missing file is empty.
func logTail(path string) (int64, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return 0, false, err
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
		return 0, false, err
	}
	return st.Size(), last[0] != '\n', nil
}

// rotateLocked renames the current log to deliveries-<unixnano>.jsonl and
// keeps only the rotatedRetention newest rotated files.
func (s *store) rotateLocked(path string) error {
	olds, err := rotatedLogs(s.dir)
	if err != nil {
		return err
	}
	// Names order by their stamp. A clock that went back, or has not moved
	// since the last rotation, must neither reuse a name (rename would
	// replace that file) nor sort the newest file as the oldest.
	stamp := time.Now().UnixNano()
	if len(olds) > 0 && stamp <= olds[0].stamp {
		stamp = olds[0].stamp + 1
	}
	rotated := filepath.Join(s.dir, fmt.Sprintf("%s%d%s", rotatedPrefix, stamp, rotatedSuffix))
	if err := os.Rename(path, rotated); err != nil {
		return err
	}
	for i := rotatedRetention - 1; i < len(olds); i++ {
		_ = os.Remove(filepath.Join(s.dir, olds[i].name))
	}
	return nil
}

// rotatedLog is one rotated delivery log.
type rotatedLog struct {
	name  string
	stamp int64
}

// rotatedLogs returns the rotated delivery logs in dir, newest first. A file
// whose name does not carry a stamp is not one of them.
func rotatedLogs(dir string) ([]rotatedLog, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []rotatedLog
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, rotatedPrefix) || !strings.HasSuffix(name, rotatedSuffix) {
			continue
		}
		stamp, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, rotatedPrefix), rotatedSuffix), 10, 64)
		if err != nil {
			continue
		}
		out = append(out, rotatedLog{name: name, stamp: stamp})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].stamp > out[j].stamp })
	return out, nil
}

// readRecordsLocked returns the records keep accepts from the current and
// the rotated logs, newest first, and how many lines could not be parsed.
// The caller holds the lock, so no append is half written meanwhile.
func (s *store) readRecordsLocked(keep func(DeliveryAttempt) bool) ([]DeliveryAttempt, int, error) {
	rotated, err := rotatedLogs(s.dir)
	if err != nil {
		return nil, 0, err
	}
	files := []string{deliveriesFile}
	for _, r := range rotated {
		files = append(files, r.name)
	}
	out := []DeliveryAttempt{}
	skipped := 0
	for _, name := range files {
		b, err := os.ReadFile(filepath.Join(s.dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue // not written yet, or trimmed meanwhile by another process
		}
		if err != nil {
			return nil, 0, err
		}
		recs, bad := parseDeliveries(b, keep)
		skipped += bad
		for i := len(recs) - 1; i >= 0; i-- {
			out = append(out, recs[i])
		}
	}
	return out, skipped, nil
}

// parseDeliveries decodes log lines filtered by keep, in file order (oldest
// first), and counts the lines that do not parse. Such a line (a write cut
// short by a crash) is skipped, as the audit log reader does, so one torn
// line cannot hide the whole log.
func parseDeliveries(raw []byte, keep func(DeliveryAttempt) bool) ([]DeliveryAttempt, int) {
	var out []DeliveryAttempt
	bad := 0
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var d DeliveryAttempt
		if json.Unmarshal(line, &d) != nil {
			bad++
			continue
		}
		if keep(d) {
			out = append(out, d)
		}
	}
	return out, bad
}

// noteSkipped reports, once per read, the log lines a read had to skip.
func (s *store) noteSkipped(n int) {
	if n > 0 {
		s.log.Printf("webhooks: skipped %d unreadable line(s) in the delivery log", n)
	}
}

// Deliveries returns the attempts recorded for subscription subID, newest
// first, from the current and the rotated logs: one record per attempt, all
// attempts of a delivery sharing its id. An unknown subscription returns
// ErrNotFound.
func (s *store) Deliveries(subID string) ([]DeliveryAttempt, error) {
	var (
		found   bool
		out     []DeliveryAttempt
		skipped int
	)
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		if _, found = findSubscription(subs, subID); !found {
			return nil
		}
		out, skipped, err = s.readRecordsLocked(func(d DeliveryAttempt) bool { return d.Subscription == subID })
		return err
	})
	s.noteSkipped(skipped)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: subscription %q", ErrNotFound, subID)
	}
	return out, nil
}

// findDelivery returns the latest record of delivery id, from the current or
// a rotated log.
func (s *store) findDelivery(id string) (DeliveryAttempt, error) {
	var (
		recs    []DeliveryAttempt
		skipped int
	)
	err := s.withLock(func() error {
		var err error
		recs, skipped, err = s.readRecordsLocked(func(d DeliveryAttempt) bool { return d.ID == id })
		return err
	})
	s.noteSkipped(skipped)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	if len(recs) == 0 {
		return DeliveryAttempt{}, fmt.Errorf("%w: delivery %q", ErrNotFound, id)
	}
	return recs[0], nil
}

// resendSource looks up what a resend of delivery id needs: its latest
// record, its subscription as it is now, and its payload rebuilt through the
// payload builder. An unknown delivery, a removed subscription or a payload
// that cannot be sent again is ErrNotFound.
func (s *store) resendSource(id string) (DeliveryAttempt, Subscription, []byte, error) {
	old, err := s.findDelivery(id)
	if err != nil {
		return DeliveryAttempt{}, Subscription{}, nil, err
	}
	sub, err := s.subscriptionByID(old.Subscription)
	if err != nil {
		return DeliveryAttempt{}, Subscription{}, nil, fmt.Errorf("%w (delivery %q)", err, id)
	}
	payload, err := resendPayload(old.Event, old.Payload)
	if err != nil {
		return DeliveryAttempt{}, Subscription{}, nil, fmt.Errorf("%w: delivery %q has no payload that can be sent again", ErrNotFound, id)
	}
	return old, sub, payload, nil
}

// resendOnce is the deprecated Store.Resend: one synchronous attempt of the
// stored payload as a new delivery (new id, attempt 1, ResendOf set), logged,
// with no retry chain.
func (s *store) resendOnce(client *httpDelivery, id string) (DeliveryAttempt, error) {
	old, sub, payload, err := s.resendSource(id)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	at := s.now()
	rec := DeliveryAttempt{ID: newDeliveryID(), Subscription: sub.ID, Event: old.Event, Attempt: 1,
		TS: at.UTC().Format(time.RFC3339), Payload: string(payload), ResendOf: old.ID}
	code, serr := client.send(sub.URL, sub.Secret, at.Unix(), payload)
	rec.HTTPStatus = code
	if serr == nil && code >= 200 && code < 300 {
		rec.Status = StatusDelivered
	} else {
		rec.Status = StatusFailed
		rec.Error = failureReason(code, serr)
	}
	return rec, s.appendDeliveries(rec)
}

// Store is the exported handle the web and CLI layers use; it hides the
// dispatcher-facing internals. All methods are safe for concurrent use.
type Store struct {
	s *store
}

// NewStore returns the webhook storage rooted at parentDir
// (ENVMGR_HOME/parent). What a read has to skip is reported on the standard
// logger.
func NewStore(parentDir string) *Store {
	return &Store{s: newStore(parentDir, nil)}
}

// NewStoreWithLogger is NewStore reporting on logger (the hub log) instead.
func NewStoreWithLogger(parentDir string, logger *log.Logger) *Store {
	st := NewStore(parentDir)
	if logger != nil {
		st.s.log = logger
	}
	return st
}

// AddSubscription creates a subscription and returns it with its signing
// secret (shown once, never served back). See store.AddSubscription for the
// errors.
func (st *Store) AddSubscription(name, rawURL string, events []string) (Subscription, string, error) {
	return st.s.AddSubscription(name, rawURL, events)
}

// ListSubscriptions returns all subscriptions.
func (st *Store) ListSubscriptions() ([]Subscription, error) {
	return st.s.ListSubscriptions()
}

// RemoveSubscription deletes the subscription with id.
func (st *Store) RemoveSubscription(id string) error {
	return st.s.RemoveSubscription(id)
}

// Deliveries returns the attempts recorded for subscription subID, newest
// first, from the current and the rotated logs.
func (st *Store) Deliveries(subID string) ([]DeliveryAttempt, error) {
	return st.s.Deliveries(subID)
}

// Resend makes one synchronous attempt of the stored payload of delivery id
// as a new delivery (new id, attempt 1, ResendOf set, a fresh signature) and
// logs it; there is no retry chain. The returned record is its log record.
//
// Deprecated: use the Resender of the running dispatcher (webhooks.New),
// which re-queues the delivery with the full retry policy.
func (st *Store) Resend(id string) (DeliveryAttempt, error) {
	return st.s.resendOnce(newHTTPDelivery(attemptTimeout), id)
}
