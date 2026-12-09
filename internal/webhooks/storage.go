package webhooks

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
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
}

// Delivery statuses.
const (
	StatusDelivered = "delivered"
	StatusPending   = "pending"
	StatusFailed    = "failed"
)

// ValidateURL enforces the URL rules: https, or plain http to a loopback
// host (127.0.0.0/8, ::1, localhost).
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
	mu  sync.Mutex // serializes writers inside this process
}

func newStore(dir string, now func() time.Time) *store {
	if now == nil {
		now = time.Now
	}
	return &store{dir: dir, now: now}
}

// withLock runs fn under the dedicated cross-process lock file.
func (s *store) withLock(fn func() error) error {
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
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) {
			return err
		}
		if st, serr := os.Stat(p); serr == nil && time.Since(st.ModTime()) > lockStaleAfter {
			_ = os.Remove(p) // holder died
			continue
		}
		if time.Now().After(deadline) {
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
	return os.Rename(tmp, path)
}

// ListSubscriptions returns all subscriptions.
func (s *store) ListSubscriptions() ([]Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.mu.Lock()
	defer s.mu.Unlock()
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

// appendDelivery appends one attempt record and rotates the log when it
// exceeds rotateAt (keeps the newest current+rotatedRetention files).
func (s *store) appendDelivery(d DeliveryAttempt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withLock(func() error {
		if err := os.MkdirAll(s.dir, 0o700); err != nil {
			return err
		}
		path := filepath.Join(s.dir, deliveriesFile)
		line, err := json.Marshal(d)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		_, werr := f.Write(append(line, '\n'))
		cerr := f.Close()
		if werr != nil || cerr != nil {
			if werr != nil {
				return werr
			}
			return cerr
		}
		st, err := os.Stat(path)
		if err != nil || st.Size() <= rotateAt {
			return err
		}
		rotated := filepath.Join(s.dir, fmt.Sprintf("deliveries-%d.jsonl", time.Now().UnixNano()))
		if err := os.Rename(path, rotated); err != nil {
			return err
		}
		entries, err := os.ReadDir(s.dir)
		if err != nil {
			return err
		}
		var olds []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "deliveries-") && strings.HasSuffix(e.Name(), ".jsonl") {
				olds = append(olds, e.Name())
			}
		}
		sort.Strings(olds)
		for i := 0; i < len(olds)-rotatedRetention; i++ {
			_ = os.Remove(filepath.Join(s.dir, olds[i]))
		}
		return nil
	})
}

// Deliveries returns the attempts recorded for subscription subID, oldest
// first. An unknown subscription returns ErrNotFound.
func (s *store) Deliveries(subID string) ([]DeliveryAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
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
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: subscription %q", ErrNotFound, subID)
	}
	return s.readDeliveries(func(d DeliveryAttempt) bool { return d.Subscription == subID })
}

// readDeliveries reads deliveries.jsonl filtered by keep (oldest first).
// Rotated files are not read: the panel needs the recent log only, and the
// current file always holds the most recent attempts.
func (s *store) readDeliveries(keep func(DeliveryAttempt) bool) ([]DeliveryAttempt, error) {
	path := filepath.Join(s.dir, deliveriesFile)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return []DeliveryAttempt{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []DeliveryAttempt{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var d DeliveryAttempt
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			return out, fmt.Errorf("%s: %w", deliveriesFile, err)
		}
		if keep(d) {
			out = append(out, d)
		}
	}
	return out, sc.Err()
}

// findDelivery returns the latest record for delivery id.
func (s *store) findDelivery(id string) (DeliveryAttempt, error) {
	ds, err := s.readDeliveries(func(d DeliveryAttempt) bool { return d.ID == id })
	if err != nil {
		return DeliveryAttempt{}, err
	}
	if len(ds) == 0 {
		return DeliveryAttempt{}, fmt.Errorf("%w: delivery %q", ErrNotFound, id)
	}
	return ds[len(ds)-1], nil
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
	old, err := st.s.findDelivery(id)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	s := st.s
	sub, err := s.subscriptionByID(old.Subscription)
	if err != nil {
		return DeliveryAttempt{}, err
	}
	now := s.now().UTC()
	rec := DeliveryAttempt{
		ID: "dl-" + randomHex(6), Subscription: sub.ID, Event: old.Event,
		Attempt: 1, Status: StatusFailed,
		TS: now.Format(time.RFC3339), Payload: old.Payload,
	}
	code, serr := newHTTPDelivery().send(sub.URL, sub.Secret, now.Unix(), []byte(old.Payload))
	switch {
	case serr == nil && code >= 200 && code < 300:
		rec.Status = StatusDelivered
		rec.HTTPStatus = code
	case serr == nil:
		rec.HTTPStatus = code
	}
	if aerr := s.appendDelivery(rec); aerr != nil {
		return rec, aerr
	}
	return rec, nil
}

// subscriptionByID returns the subscription with id.
func (s *store) subscriptionByID(id string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
