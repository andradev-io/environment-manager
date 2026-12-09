package webhooks

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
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
)

// Lock timings are variables so tests can shorten them.
var (
	lockStaleAfter = 30 * time.Second
	lockWait       = 10 * time.Second
)

// Errors returned by storage functions.
var (
	ErrNotFound = errors.New("webhooks: not found")
	ErrBadURL   = errors.New("webhooks: url must be https (plain http only to loopback hosts)")
	ErrNoEvents = errors.New("webhooks: at least one event is required")
	ErrBadEvent = errors.New("webhooks: unknown event")
)

// Events is the full event vocabulary. dotfiles.changed and packages.* are
// reserved: subscriptions may list them, but nothing emits them yet.
var Events = []string{
	"machine.online",
	"machine.offline",
	"machine.inventory_changed",
	"profile.changed",
	"hosts.changed",
	"operation.failed",
	"admin.login_failed",
	// Reserved for later phases; accepted in subscriptions only.
	"dotfiles.changed",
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

// Delivery statuses. An attempt that did not get a 2xx is pending while a
// retry is scheduled (NextRetryAt says when) and failed once no retry
// follows: the retry window closed, or it was a single resend attempt.
const (
	StatusDelivered = "delivered"
	StatusPending   = "pending"
	StatusFailed    = "failed"
)

// ValidateURL enforces the URL rules: https, or plain http to a loopback
// host (127.0.0.0/8, ::1, localhost). A name is only a promise; the plain
// http dialer checks the address the name resolved to (loopbackOnly).
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ErrBadURL
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := strings.TrimSuffix(u.Hostname(), ".")
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return ErrBadURL
	default:
		return ErrBadURL
	}
}

// store is the on-disk webhook storage in dir (0600 files, dedicated
// cross-process lock, same pattern as HubState.withLock, reimplemented
// locally so this package stays a leaf).
type store struct {
	dir string
	now func() time.Time
	mu  sync.Mutex // serializes this store's own callers ahead of the file lock
}

func newStore(dir string, now func() time.Time) *store {
	if now == nil {
		now = time.Now
	}
	return &store{dir: dir, now: now}
}

// withLock runs fn under the dedicated cross-process lock file. Every read
// and write of the storage files happens inside it, so no file is open
// elsewhere while one is renamed (Windows refuses to rename an open file).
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

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return hex.EncodeToString(b)
}

// AddSubscription creates a subscription (URL- and event-validated), stores
// it atomically and returns it with its signing secret, which is shown once
// and never served back.
func (s *store) AddSubscription(name, rawURL string, events []string) (Subscription, string, error) {
	if strings.TrimSpace(name) == "" {
		return Subscription{}, "", errors.New("webhooks: subscription name is required")
	}
	if len(events) == 0 {
		return Subscription{}, "", ErrNoEvents
	}
	seen := map[string]bool{}
	for _, e := range events {
		if !ValidEvent(e) {
			return Subscription{}, "", fmt.Errorf("%w: %q", ErrBadEvent, e)
		}
		if seen[e] {
			return Subscription{}, "", fmt.Errorf("%w: duplicate %q", ErrBadEvent, e)
		}
		seen[e] = true
	}
	if err := ValidateURL(rawURL); err != nil {
		return Subscription{}, "", err
	}
	secret := randomHex(32)
	sub := Subscription{ID: "wh-" + randomHex(6), Name: name, URL: rawURL,
		Events: append([]string(nil), events...), Secret: secret,
		CreatedAt: s.now().UTC().Truncate(time.Second)}
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		return s.writeSubsLocked(append(subs, sub))
	})
	if err != nil {
		return Subscription{}, "", err
	}
	return sub, secret, nil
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

// ListSubscriptions returns all subscriptions.
func (s *store) ListSubscriptions() ([]Subscription, error) {
	var subs []Subscription
	err := s.withLock(func() error {
		var err error
		subs, err = s.readSubsLocked()
		return err
	})
	return subs, err
}

// RemoveSubscription deletes the subscription with id.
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

// appendDelivery appends one attempt record. Rotation happens before the
// append that would push the file past rotateAt (audit-log pattern), so the
// current file always holds the newest record: the one a listing shows and a
// resend looks up.
func (s *store) appendDelivery(d DeliveryAttempt) error {
	line, err := json.Marshal(d)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	return s.withLock(func() error {
		path := filepath.Join(s.dir, deliveriesFile)
		st, err := os.Stat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return err
		case st.Size() > 0 && st.Size()+int64(len(line)) > rotateAt:
			if err := s.rotateLocked(path); err != nil {
				return err
			}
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
	})
}

// rotateLocked renames the current log to deliveries-<unixnano>.jsonl and
// keeps only the rotatedRetention newest rotated files.
func (s *store) rotateLocked(path string) error {
	// A clock that has not moved since the last rotation must not reuse a
	// name: rename would replace that file. Names sort by age (the stamp
	// keeps its 19 digits until 2262).
	stamp := time.Now().UnixNano()
	rotated := ""
	for {
		rotated = filepath.Join(s.dir, fmt.Sprintf("%s%d%s", rotatedPrefix, stamp, rotatedSuffix))
		if _, err := os.Lstat(rotated); errors.Is(err, os.ErrNotExist) {
			break
		}
		stamp++
	}
	if err := os.Rename(path, rotated); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var olds []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), rotatedPrefix) && strings.HasSuffix(e.Name(), rotatedSuffix) {
			olds = append(olds, e.Name())
		}
	}
	sort.Strings(olds)
	for i := 0; i < len(olds)-rotatedRetention; i++ {
		_ = os.Remove(filepath.Join(s.dir, olds[i]))
	}
	return nil
}

// Deliveries returns the attempts recorded for subscription subID, oldest
// first. An unknown subscription returns ErrNotFound.
func (s *store) Deliveries(subID string) ([]DeliveryAttempt, error) {
	found := false
	var raw []byte
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		for _, su := range subs {
			if su.ID == subID {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
		raw, err = s.readLogLocked()
		return err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: subscription %q", ErrNotFound, subID)
	}
	return parseDeliveries(raw, func(d DeliveryAttempt) bool { return d.Subscription == subID }), nil
}

// readLogLocked returns the bytes of the current deliveries.jsonl (nil when
// there is none yet). Rotated files are not read: the panel needs the recent
// log only, and the current file always holds the most recent attempts.
func (s *store) readLogLocked() ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, deliveriesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// parseDeliveries decodes log lines filtered by keep (oldest first). A line
// that does not parse (a write cut short by a crash) is skipped, as the
// audit log reader does, so one torn line cannot hide the whole log.
func parseDeliveries(raw []byte, keep func(DeliveryAttempt) bool) []DeliveryAttempt {
	out := []DeliveryAttempt{}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var d DeliveryAttempt
		if json.Unmarshal(line, &d) != nil {
			continue
		}
		if keep(d) {
			out = append(out, d)
		}
	}
	return out
}

// findDelivery returns the latest record for delivery id.
func (s *store) findDelivery(id string) (DeliveryAttempt, error) {
	var raw []byte
	err := s.withLock(func() error {
		var err error
		raw, err = s.readLogLocked()
		return err
	})
	if err != nil {
		return DeliveryAttempt{}, err
	}
	ds := parseDeliveries(raw, func(d DeliveryAttempt) bool { return d.ID == id })
	if len(ds) == 0 {
		return DeliveryAttempt{}, fmt.Errorf("%w: delivery %q", ErrNotFound, id)
	}
	return ds[len(ds)-1], nil
}

// subscriptionByID returns the subscription with id.
func (s *store) subscriptionByID(id string) (Subscription, error) {
	var out Subscription
	err := s.withLock(func() error {
		subs, err := s.readSubsLocked()
		if err != nil {
			return err
		}
		for _, su := range subs {
			if su.ID == id {
				out = su
				break
			}
		}
		return nil
	})
	if err != nil {
		return Subscription{}, err
	}
	if out.ID == "" {
		return Subscription{}, fmt.Errorf("%w: subscription %q", ErrNotFound, id)
	}
	return out, nil
}

// resend re-delivers the stored payload of the last record of delivery id
// under a fresh timestamp and signature, as a NEW delivery (new id, attempt
// 1), and logs it. One attempt is made, no retry chain, so a miss is failed
// at once. The returned record is the fresh attempt's log record.
func (s *store) resend(ctx context.Context, client *httpDelivery, id string) (DeliveryAttempt, error) {
	old, err := s.findDelivery(id)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	sub, err := s.subscriptionByID(old.Subscription)
	if err != nil {
		return DeliveryAttempt{}, fmt.Errorf("%w (delivery %q)", err, id)
	}
	rec, _ := attemptOnce(ctx, client, sub, old.Event, []byte(old.Payload), "dl-"+randomHex(6), 1, s.now())
	if err := s.appendDelivery(rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// Store is the exported handle the web and CLI layers use; it hides the
// dispatcher-facing internals. All methods are safe for concurrent use.
type Store struct {
	s *store
}

// NewStore returns the webhook storage rooted at parentDir
// (ENVMGR_HOME/parent).
func NewStore(parentDir string) *Store {
	return &Store{s: newStore(parentDir, nil)}
}

// AddSubscription creates a subscription and returns it with its signing
// secret (shown once, never served back).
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

// Deliveries returns the attempts recorded for subscription subID.
func (st *Store) Deliveries(subID string) ([]DeliveryAttempt, error) {
	return st.s.Deliveries(subID)
}

// Resend re-delivers the stored payload of delivery id with a fresh
// timestamp and signature and logs the new attempt. One synchronous attempt
// is made (no retry chain); the returned record is its log record.
func (st *Store) Resend(id string) (DeliveryAttempt, error) {
	return st.s.resend(context.Background(), newHTTPDelivery(), id)
}
