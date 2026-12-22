package admin

import (
	"bytes"
	"encoding/base32"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Test group 9 (first-run setup), the admin.Setup side. Every Setup here
// runs on a temporary dir, an injected clock and a fixed code source; the
// hub never runs and nothing is written but what a test's create writes.

// setupClock is an injectable clock that concurrent steps may read.
type setupClock struct {
	mu sync.Mutex
	t  time.Time
}

func newSetupClock() *setupClock {
	return &setupClock{t: time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)}
}

func (c *setupClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *setupClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// setupFixedRand are the 15 bytes the test code source gives.
var setupFixedRand = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}

// setupTestCode is the code setupFixedRand makes: its 24 base32 characters,
// lower case, in six dashed groups (computed apart from the Setup).
func setupTestCode() string {
	raw := strings.ToLower(base32.StdEncoding.EncodeToString(setupFixedRand))
	var groups []string
	for i := 0; i < 24; i += 4 {
		groups = append(groups, raw[i:i+4])
	}
	return strings.Join(groups, "-")
}

// setupLogBuffer collects the Setup's log lines.
type setupLogBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *setupLogBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *setupLogBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type setupFixture struct {
	s     *Setup
	clock *setupClock
	dir   string
	logs  *setupLogBuffer
	code  string
}

// newSetupFixture makes an enabled Setup over an empty temp dir and takes
// its code.
func newSetupFixture(t *testing.T) *setupFixture {
	t.Helper()
	f := &setupFixture{clock: newSetupClock(), dir: t.TempDir(), logs: &setupLogBuffer{}}
	s, err := NewSetup(SetupOptions{Dir: f.dir, Enabled: true, Loopback: true, Now: f.clock.now, Rand: bytes.NewReader(setupFixedRand)})
	if err != nil {
		t.Fatalf("NewSetup: %v", err)
	}
	s.SetLogger(log.New(f.logs, "", 0))
	s.hostname = func() (string, error) { return "hub-1", nil }
	f.s = s
	f.code, _ = s.TakeCode()
	if f.code == "" {
		t.Fatal("no setup code was made")
	}
	return f
}

func closedReason(t *testing.T, s *Setup) (string, bool) {
	t.Helper()
	select {
	case <-s.Closed():
		return s.CloseReason(), true
	default:
		return "", false
	}
}

func TestSetupCodeShapeAndTakeCodeOnce(t *testing.T) {
	clock := newSetupClock()
	s, err := NewSetup(SetupOptions{Dir: t.TempDir(), Enabled: true, Now: clock.now, Rand: bytes.NewReader(setupFixedRand)})
	if err != nil {
		t.Fatal(err)
	}
	code, exp := s.TakeCode()
	if code != setupTestCode() {
		t.Errorf("code %q, want %q", code, setupTestCode())
	}
	if !regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){5}$`).MatchString(code) {
		t.Errorf("code %q is not six dashed groups of four base32 characters", code)
	}
	if want := clock.now().Add(SetupCodeTTL); !exp.Equal(want) {
		t.Errorf("expires %v, want %v", exp, want)
	}
	if again, exp2 := s.TakeCode(); again != "" || !exp2.IsZero() {
		t.Errorf("second TakeCode gave %q %v, want nothing", again, exp2)
	}
	// The plaintext is gone, the digest still compares.
	if s.code != "" || len(s.digest) != 32 {
		t.Errorf("after TakeCode: plaintext %q, digest %d bytes", s.code, len(s.digest))
	}
	// Random by default: two Setups never share a code.
	a, _ := NewSetup(SetupOptions{Dir: t.TempDir(), Enabled: true})
	b, _ := NewSetup(SetupOptions{Dir: t.TempDir(), Enabled: true})
	ca, _ := a.TakeCode()
	cb, _ := b.TakeCode()
	if ca == "" || ca == cb {
		t.Errorf("random codes %q and %q", ca, cb)
	}
}

func TestSetupCodeNormalisation(t *testing.T) {
	code := setupTestCode()
	for _, typed := range []string{
		code,
		strings.ToUpper(code),
		strings.ReplaceAll(code, "-", ""),
		strings.ReplaceAll(code, "-", " "),
		"  " + strings.ToUpper(strings.ReplaceAll(code, "-", " - ")) + " ",
	} {
		f := newSetupFixture(t)
		if _, err := f.s.Start("10.0.0.1", typed); err != nil {
			t.Errorf("%q: %v", typed, err)
		}
	}
	for _, typed := range []string{
		"", strings.ReplaceAll(code, "-", "_"), strings.ReplaceAll(code, "-", "\t"),
		code[:len(code)-1], code + "a", code[:len(code)-1] + "z",
	} {
		f := newSetupFixture(t)
		if _, err := f.s.Start("10.0.0.1", typed); !errors.Is(err, ErrSetupCode) {
			t.Errorf("%q: %v, want ErrSetupCode", typed, err)
		}
	}
}

func TestSetupCodeComparedInConstantTime(t *testing.T) {
	f := newSetupFixture(t)
	var calls atomic.Int64
	inner := f.s.compare
	f.s.compare = func(a, b []byte) int {
		calls.Add(1)
		if len(a) != 32 || len(b) != 32 {
			t.Errorf("compared %d and %d bytes, want two SHA-256 digests", len(a), len(b))
		}
		return inner(a, b)
	}
	_, _ = f.s.Start("10.0.0.1", "wrong")
	_, _ = f.s.Start("10.0.0.1", f.code)
	if calls.Load() != 2 {
		t.Errorf("ConstantTimeCompare ran %d times, want 2", calls.Load())
	}
}

func TestSetupCodeExpiresAndClosesWithoutSession(t *testing.T) {
	f := newSetupFixture(t)
	if st := f.s.Status(); st.State != SetupOpen || st.ExpiresAt.IsZero() || st.Reason != "" {
		t.Fatalf("status %+v, want open with an expiry", st)
	}
	f.clock.advance(SetupCodeTTL - time.Second)
	if _, ok := closedReason(t, f.s); ok || f.s.Status().State != SetupOpen {
		t.Fatal("setup closed before the code expired")
	}
	f.clock.advance(time.Second)
	st := f.s.Status()
	if st.State != SetupExpired || !st.ExpiresAt.IsZero() || st.Reason != "the setup code expired" {
		t.Errorf("status %+v, want expired", st)
	}
	if r, ok := closedReason(t, f.s); !ok || r != "the setup code expired" {
		t.Errorf("Closed %v with %q, want closed with the expiry", ok, r)
	}
	if _, err := f.s.Start("10.0.0.1", f.code); !errors.Is(err, ErrSetupExpired) {
		t.Errorf("Start after expiry: %v", err)
	}
	if c, _ := f.s.TakeCode(); c != "" {
		t.Error("a new code was made")
	}
}

// Section 15.1 and route 1: after the code's 30 minutes a right code starts
// nothing, while the session started before goes on and only its holder
// sees "open".
func TestSetupExpiryKeepsTheLiveSessionOnly(t *testing.T) {
	f := newSetupFixture(t)
	f.clock.advance(5 * time.Minute)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{10 * time.Minute, 10 * time.Minute, 6 * time.Minute} {
		f.clock.advance(d)
		if _, err := f.s.Lookup(ss.ID, "", "", false); err != nil {
			t.Fatalf("Lookup at +%v: %v", d, err)
		}
	}
	// Now 31 minutes after the code was made.
	if _, err := f.s.Start("10.0.0.2", f.code); !errors.Is(err, ErrSetupExpired) {
		t.Errorf("Start with the right code after expiry: %v, want ErrSetupExpired", err)
	}
	if st := f.s.StatusFor(ss.ID); st.State != SetupOpen || !st.ExpiresAt.IsZero() {
		t.Errorf("holder's status %+v, want open without an expiry", st)
	}
	if st := f.s.StatusFor(""); st.State != SetupExpired {
		t.Errorf("other caller's status %+v, want expired", st)
	}
	if st := f.s.StatusFor("not-the-session"); st.State != SetupExpired {
		t.Errorf("wrong id status %+v, want expired", st)
	}
	if _, ok := closedReason(t, f.s); ok {
		t.Fatal("setup closed while the session lives")
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); err != nil {
		t.Fatalf("the live session ended: %v", err)
	}
	// The session's absolute end (30 minutes from its start) closes setup.
	f.clock.advance(5 * time.Minute)
	if _, err := f.s.Lookup(ss.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("session past its absolute end: %v", err)
	}
	if r, ok := closedReason(t, f.s); !ok || r != "the setup code expired" {
		t.Errorf("Closed %v %q after the last session ended", ok, r)
	}
}

// 50 parallel wrong starts from one IP: exactly 5 counted, 45 locked.
func TestSetupLockoutIsAtomic(t *testing.T) {
	f := newSetupFixture(t)
	var wrong, locked, other atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.s.Start("10.0.0.9", "aaaa-bbbb-cccc-dddd-eeee-ffff")
			var le *SetupLockedError
			switch {
			case errors.Is(err, ErrSetupCode):
				wrong.Add(1)
			case errors.As(err, &le) && errors.Is(err, ErrSetupLocked) && le.RetryAfter > 0:
				locked.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	wg.Wait()
	if wrong.Load() != 5 || locked.Load() != 45 || other.Load() != 0 {
		t.Errorf("wrong %d, locked %d, other %d; want 5, 45, 0", wrong.Load(), locked.Load(), other.Load())
	}
	if _, err := f.s.Start("10.0.0.10", "x"); !errors.Is(err, ErrSetupCode) {
		t.Errorf("another IP: %v, want ErrSetupCode", err)
	}
	// The lock holds the right code out too, and ends after 15 minutes.
	if _, err := f.s.Start("10.0.0.9", f.code); !errors.Is(err, ErrSetupLocked) {
		t.Errorf("right code from the locked IP: %v", err)
	}
	f.clock.advance(15 * time.Minute)
	if _, err := f.s.Start("10.0.0.9", f.code); err != nil {
		t.Errorf("right code after the lock: %v", err)
	}
	if n := strings.Count(f.logs.String(), "admin setup: wrong setup code from 10.0.0.9 ("); n != 5 {
		t.Errorf("%d wrong-code log lines for the IP, want 5:\n%s", n, f.logs.String())
	}
}

// 100 parallel wrong starts from 100 IPs: exactly 20 counted, then the code
// is disabled, also for the right code.
func TestSetupDisabledAfterTwentyWrongCodes(t *testing.T) {
	f := newSetupFixture(t)
	var wrong, disabled, other atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.s.Start(fmt.Sprintf("10.1.0.%d", i), "nope")
			switch {
			case errors.Is(err, ErrSetupCode):
				wrong.Add(1)
			case errors.Is(err, ErrSetupDisabled):
				disabled.Add(1)
			default:
				other.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if wrong.Load() != 20 || disabled.Load() != 80 || other.Load() != 0 {
		t.Errorf("wrong %d, disabled %d, other %d; want 20, 80, 0", wrong.Load(), disabled.Load(), other.Load())
	}
	if _, err := f.s.Start("10.2.0.1", f.code); !errors.Is(err, ErrSetupDisabled) {
		t.Errorf("right code after 20 wrong ones: %v", err)
	}
	if st := f.s.Status(); st.State != SetupDisabled || st.Reason != "the setup code was disabled" {
		t.Errorf("status %+v", st)
	}
	if r, ok := closedReason(t, f.s); !ok || r != "the setup code was disabled" {
		t.Errorf("Closed %v %q", ok, r)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "(20 of 20)") || !strings.Contains(logs, "admin setup: setup code disabled after 20 wrong attempts") {
		t.Errorf("log:\n%s", logs)
	}
}

// A code disabled while a session lives does not stop that session; setup
// closes when it ends.
func TestSetupDisabledKeepsTheLiveSession(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		_, _ = f.s.Start(fmt.Sprintf("10.3.0.%d", i), "nope")
	}
	if st := f.s.StatusFor(ss.ID); st.State != SetupOpen {
		t.Errorf("holder's status %+v, want open", st)
	}
	if st := f.s.Status(); st.State != SetupDisabled {
		t.Errorf("others' status %+v, want disabled", st)
	}
	if _, ok := closedReason(t, f.s); ok {
		t.Fatal("closed while the session lives")
	}
	f.s.Cancel(ss)
	if r, ok := closedReason(t, f.s); !ok || r != "the setup code was disabled" {
		t.Errorf("Closed %v %q after cancel", ok, r)
	}
}

// The first time an admin is seen (here a transient Lstat error that the
// seam answers once) setup closes for the process; the path gone again
// gives "expired", never "open".
func TestSetupAdminSeenOnceClosesForGood(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	f.s.present = func(dir string) bool { return calls.Add(1) == 1 }
	if !f.s.AdminPresent() {
		t.Fatal("the seam's first answer was not seen")
	}
	if r, ok := closedReason(t, f.s); !ok || r != "an admin exists" {
		t.Errorf("Closed %v %q", ok, r)
	}
	if f.s.AdminPresent() {
		t.Fatal("second answer")
	}
	if st := f.s.Status(); st.State != SetupExpired {
		t.Errorf("status %+v, want expired", st)
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("the session survived: %v", err)
	}
	if _, err := f.s.Start("10.0.0.1", f.code); !errors.Is(err, ErrSetupExpired) {
		t.Errorf("Start: %v", err)
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "admin setup: admin credentials found on disk") || strings.Count(logs, "admin setup: admin credentials removed; all panel sessions ended") != 1 {
		t.Errorf("log:\n%s", logs)
	}
	f.s.AdminPresent()
	if strings.Count(f.logs.String(), "removed") != 1 {
		t.Error("the removal was logged twice")
	}
}

// Presence is the path: an empty, corrupt or directory admin-creds.json
// keeps setup closed from the start, and makes no code.
func TestSetupBrokenCredsFileKeepsSetupClosed(t *testing.T) {
	for name, make := range map[string]func(p string) error{
		"empty":     func(p string) error { return os.WriteFile(p, nil, 0o600) },
		"corrupt":   func(p string) error { return os.WriteFile(p, []byte("{not json"), 0o600) },
		"directory": func(p string) error { return os.Mkdir(p, 0o700) },
	} {
		dir := t.TempDir()
		if err := make(filepath.Join(dir, credsFile)); err != nil {
			t.Fatal(err)
		}
		s, err := NewSetup(SetupOptions{Dir: dir, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if c, _ := s.TakeCode(); c != "" {
			t.Errorf("%s: a code was made", name)
		}
		if st := s.Status(); st.State != SetupNone {
			t.Errorf("%s: status %+v", name, st)
		}
		if _, err := s.Start("10.0.0.1", "x"); !errors.Is(err, ErrSetupExpired) {
			t.Errorf("%s: Start %v", name, err)
		}
	}
}

func TestSetupOff(t *testing.T) {
	s, err := NewSetup(SetupOptions{Dir: t.TempDir(), Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := s.TakeCode(); c != "" {
		t.Error("a code was made with setup off")
	}
	if st := s.Status(); st.State != SetupOff {
		t.Errorf("status %+v", st)
	}
	if _, err := s.Start("10.0.0.1", "x"); !errors.Is(err, ErrSetupOff) {
		t.Errorf("Start: %v", err)
	}
}

func TestSetupSessionLimitsAndOneLiveSession(t *testing.T) {
	f := newSetupFixture(t)
	first, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.CSRFToken == "" || first.Stage() != StageAccount || !first.ExpiresAt.Equal(f.clock.now().Add(30*time.Minute)) {
		t.Fatalf("session %+v", first)
	}
	second, err := f.s.Start("10.0.0.2", f.code)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Lookup(first.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("the earlier session still works: %v", err)
	}
	if !strings.Contains(f.logs.String(), "admin setup: started from 10.0.0.2 (an earlier setup session was ended)") {
		t.Errorf("log:\n%s", f.logs.String())
	}
	// Idle: 15 minutes without a request.
	f.clock.advance(14 * time.Minute)
	if _, err := f.s.Lookup(second.ID, "", "", false); err != nil {
		t.Fatalf("14 minutes idle: %v", err)
	}
	f.clock.advance(15 * time.Minute)
	if _, err := f.s.Lookup(second.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("15 minutes idle: %v", err)
	}
	// Cancel ends it at once.
	third, err := f.s.Start("10.0.0.3", f.code)
	if err != nil {
		t.Fatal(err)
	}
	f.s.Cancel(third)
	if _, err := f.s.Lookup(third.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("after cancel: %v", err)
	}
	if _, ok := closedReason(t, f.s); ok {
		t.Error("cancel closed setup while the code is valid")
	}
}

func TestSetupLookupChecksCSRF(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"", ""}, {ss.CSRFToken, ""}, {"", ss.CSRFToken}, {ss.CSRFToken, "x"}, {"x", ss.CSRFToken}} {
		if _, err := f.s.Lookup(ss.ID, c[0], c[1], true); !errors.Is(err, ErrSetupCSRF) {
			t.Errorf("csrf %q: %v", c, err)
		}
	}
	if _, err := f.s.Lookup(ss.ID, ss.CSRFToken, ss.CSRFToken, true); err != nil {
		t.Errorf("right token: %v", err)
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); err != nil {
		t.Errorf("read without a token: %v", err)
	}
	if _, err := f.s.Lookup("", "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("no id: %v", err)
	}
}

const setupPassword = "correct horse battery"

func TestSetupStagesAndGoingBack(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.TOTP(ss); !errors.Is(err, ErrSetupStage) {
		t.Errorf("TOTP at account: %v", err)
	}
	if _, err := f.s.Verify(ss, "123456"); !errors.Is(err, ErrSetupStage) {
		t.Errorf("Verify at account: %v", err)
	}
	if _, err := f.s.NewCodes(ss); !errors.Is(err, ErrSetupStage) {
		t.Errorf("NewCodes at account: %v", err)
	}
	if _, _, _, err := f.s.Finish(ss, func(*AdminCreds) error { t.Error("create at account"); return nil }); !errors.Is(err, ErrSetupStage) {
		t.Errorf("Finish at account: %v", err)
	}
	if _, err := f.s.Account(ss, "Vini", setupPassword); err == nil || err.Error() != usernameRuleText {
		t.Errorf("bad username: %v", err)
	}
	if _, err := f.s.Account(ss, "vini", "short"); err == nil || err.Error() != "password must be at least 12 characters" {
		t.Errorf("short password: %v", err)
	}
	v1, err := f.s.Account(ss, "vini", setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	if ss.Stage() != StageVerify || ss.Username() != "vini" || v1.Username != "vini" || v1.Secret == "" {
		t.Fatalf("after account: %s %q %+v", ss.Stage(), ss.Username(), v1)
	}
	again, err := f.s.TOTP(ss)
	if err != nil || again.Secret != v1.Secret || again.URI != v1.URI {
		t.Errorf("TOTP again: %+v %v", again, err)
	}
	// Back to account: a new secret.
	v2, err := f.s.Account(ss, "vini2", setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Secret == v1.Secret || v2.Username != "vini2" {
		t.Errorf("going back kept the secret or the name: %+v", v2)
	}
	code := generateTOTP(mustDecodeSecret(t, v2.Secret), f.clock.now().Unix()/30)
	if _, err := f.s.Verify(ss, code); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Account(ss, "vini", setupPassword); !errors.Is(err, ErrSetupStage) {
		t.Errorf("Account after verify: %v", err)
	}
	if _, err := f.s.TOTP(ss); !errors.Is(err, ErrSetupStage) {
		t.Errorf("TOTP after verify: %v", err)
	}
}

func mustDecodeSecret(t *testing.T, secret string) []byte {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// Two account steps at once: one hashes, the other waits for the slot and
// answers busy once its 2 s (an injected timer here) are up.
func TestSetupAccountHashingSlot(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	hashing := make(chan struct{})
	release := make(chan struct{})
	f.s.hashPassword = func(string) (string, error) {
		close(hashing)
		<-release
		return "$argon2id$v=19$m=65536,t=3,p=4$00$00", nil
	}
	waited := make(chan time.Duration, 1)
	fire := make(chan time.Time)
	f.s.after = func(d time.Duration) <-chan time.Time { waited <- d; return fire }
	firstDone := make(chan error, 1)
	go func() {
		_, err := f.s.Account(ss, "vini", setupPassword)
		firstDone <- err
	}()
	<-hashing
	secondDone := make(chan error, 1)
	go func() {
		_, err := f.s.Account(ss, "vini", setupPassword)
		secondDone <- err
	}()
	if d := <-waited; d != 2*time.Second {
		t.Errorf("the second step waits %v, want 2s", d)
	}
	select {
	case err := <-secondDone:
		t.Fatalf("the second step did not wait: %v", err)
	default:
	}
	fire <- time.Time{}
	if err := <-secondDone; !errors.Is(err, ErrSetupBusy) {
		t.Errorf("second step: %v, want ErrSetupBusy", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Errorf("first step: %v", err)
	}
}

func TestSetupVerifyFiveWrongCodesEndTheSession(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.s.Account(ss, "vini", setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	right := generateTOTP(mustDecodeSecret(t, v.Secret), f.clock.now().Unix()/30)
	wrong := "000000"
	if wrong == right {
		wrong = "111111"
	}
	for i := 1; i <= 4; i++ {
		if _, err := f.s.Verify(ss, wrong); !errors.Is(err, ErrSetupTOTP) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	if _, err := f.s.Verify(ss, "12ab"); !errors.Is(err, ErrSetupSession) {
		t.Errorf("5th wrong (malformed) code: %v, want ErrSetupSession", err)
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("the session survived: %v", err)
	}
	if ss.secret != "" || ss.pwHash != "" {
		t.Error("the ended session kept its secrets")
	}
	if !strings.Contains(f.logs.String(), "admin setup: setup session ended after 5 wrong TOTP codes (10.0.0.1)") {
		t.Errorf("log:\n%s", f.logs.String())
	}
	// These do not count against the code's 20.
	if f.s.wrong != 0 {
		t.Errorf("wrong TOTP codes counted against the code: %d", f.s.wrong)
	}
	if _, err := f.s.Start("10.0.0.1", f.code); err != nil {
		t.Errorf("a new start: %v", err)
	}
}

// setupToCodes drives a new session to the codes stage and returns it with
// the TOTP step it verified.
func setupToCodes(t *testing.T, f *setupFixture) (*SetupSession, TOTPView, []string) {
	t.Helper()
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.s.Account(ss, "vini", setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := f.s.Verify(ss, generateTOTP(mustDecodeSecret(t, v.Secret), f.clock.now().Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	return ss, v, codes
}

func TestSetupFinishWritesOnceAndKeepsTheMarker(t *testing.T) {
	f := newSetupFixture(t)
	ss, v, first := setupToCodes(t, f)
	if len(first) != 10 || !regexp.MustCompile(`^[a-z0-9]{4}(-[a-z0-9]{4}){3}$`).MatchString(first[0]) {
		t.Fatalf("recovery codes %q", first)
	}
	second, err := f.s.NewCodes(ss)
	if err != nil {
		t.Fatal(err)
	}
	var created []*AdminCreds
	var mu sync.Mutex
	gate := make(chan struct{})
	create := func(c *AdminCreds) error {
		<-gate
		mu.Lock()
		defer mu.Unlock()
		created = append(created, c)
		c.AdminID = "0123456789abcdef0123456789abcdef"
		return nil
	}
	type result struct {
		user, id string
		step     int64
		err      error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			u, id, step, err := f.s.Finish(ss, create)
			results <- result{u, id, step, err}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	var ok, ended int
	for i := 0; i < 2; i++ {
		r := <-results
		switch {
		case r.err == nil:
			ok++
			if r.user != "vini" || r.id != "0123456789abcdef0123456789abcdef" || r.step != f.clock.now().Unix()/30 {
				t.Errorf("finish gave %+v", r)
			}
		case errors.Is(r.err, ErrSetupSession):
			ended++
		default:
			t.Errorf("finish: %v", r.err)
		}
	}
	if ok != 1 || ended != 1 || len(created) != 1 {
		t.Fatalf("ok %d, ended %d, created %d; want 1, 1, 1", ok, ended, len(created))
	}
	c := created[0]
	if c.Username != "vini" || c.TOTPSecret != v.Secret || len(c.RecoveryCodes) != 10 {
		t.Errorf("creds %+v", c)
	}
	if good, err := VerifyPassword(c.PasswordHash, setupPassword); err != nil || !good {
		t.Errorf("the password hash does not verify: %v", err)
	}
	for i, h := range c.RecoveryCodes {
		plain := strings.ReplaceAll(second[i], "-", "")
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(plain)) != nil {
			t.Errorf("hash %d does not match the last set", i)
		}
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(strings.ReplaceAll(first[i], "-", ""))) == nil {
			t.Errorf("hash %d matches the earlier set", i)
		}
	}
	if r, okc := closedReason(t, f.s); !okc || r != "an admin exists" {
		t.Errorf("Closed %v %q", okc, r)
	}
	if u, okm := f.s.FinishedBy(ss.ID); !okm || u != "vini" {
		t.Errorf("FinishedBy %q %v", u, okm)
	}
	if u, okm := f.s.FinishedWith(ss.ID, ss.CSRFToken, ss.CSRFToken); !okm || u != "vini" {
		t.Errorf("FinishedWith %q %v", u, okm)
	}
	if _, okm := f.s.FinishedWith(ss.ID, "x", ss.CSRFToken); okm {
		t.Error("the marker answered a wrong CSRF token")
	}
	if _, okm := f.s.FinishedBy("another"); okm {
		t.Error("the marker answered another id")
	}
	f.clock.advance(5 * time.Minute)
	if _, okm := f.s.FinishedBy(ss.ID); okm {
		t.Error("the marker outlived its 5 minutes")
	}
	if ss.secret != "" || ss.codes != nil {
		t.Error("the finished session kept its secrets")
	}
	if logs := f.logs.String(); strings.Contains(logs, "found on disk") {
		t.Errorf("the own finish was logged as found on disk:\n%s", logs)
	}
}

func TestSetupFinishCreateErrors(t *testing.T) {
	f := newSetupFixture(t)
	ss, _, _ := setupToCodes(t, f)
	if _, _, _, err := f.s.Finish(ss, func(*AdminCreds) error { return ErrCredsBusy }); !errors.Is(err, ErrCredsBusy) {
		t.Fatalf("busy: %v", err)
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); err != nil {
		t.Fatalf("busy ended the session: %v", err)
	}
	if _, ok := f.s.FinishedBy(ss.ID); ok {
		t.Error("a failed finish left its marker")
	}
	if _, _, _, err := f.s.Finish(ss, func(*AdminCreds) error { return errors.New("disk full") }); err == nil {
		t.Fatal("other error swallowed")
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); err != nil {
		t.Fatalf("an error before the publish ended the session: %v", err)
	}
	if _, _, _, err := f.s.Finish(ss, func(*AdminCreds) error { return ErrAdminExists }); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("exists: %v", err)
	}
	if _, err := f.s.Lookup(ss.ID, "", "", false); !errors.Is(err, ErrSetupSession) {
		t.Errorf("the losing session survived: %v", err)
	}
	if r, ok := closedReason(t, f.s); !ok || r != "an admin exists" {
		t.Errorf("Closed %v %q", ok, r)
	}
	if _, ok := f.s.FinishedBy(ss.ID); ok {
		t.Error("the losing session got the finished marker")
	}
}

// Route 4's matrix is EncodeQRMatrix of the URI and reads back, with the
// independent reader, to exactly the URI.
func TestSetupTOTPViewQRDecodes(t *testing.T) {
	f := newSetupFixture(t)
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.s.Account(ss, "vini", setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.URI, "otpauth://totp/envmgr:vini@hub-1?") || !strings.Contains(v.URI, "secret="+v.Secret) {
		t.Errorf("URI %q", v.URI)
	}
	want, err := EncodeQRMatrix(v.URI)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(want) != fmt.Sprint(v.QR) {
		t.Error("the view's matrix is not EncodeQRMatrix(URI)")
	}
	res, err := readQR(v.QR)
	if err != nil || string(res.text) != v.URI {
		t.Errorf("read %q (%v), want %q", res.text, err, v.URI)
	}
}

// The longest label: a 32-byte username and a hostname that TOTPLabel cleans
// and cuts to 32 bytes still fit the encoder and read back.
//
// Depends on wp-auth: TOTPLabel's bounded host rule (the C0 stub joins the
// parts as given).
func TestSetupTOTPViewLongestLabel(t *testing.T) {
	f := newSetupFixture(t)
	f.s.hostname = func() (string, error) { return strings.Repeat("h_ö!", 30), nil }
	ss, err := f.s.Start("10.0.0.1", f.code)
	if err != nil {
		t.Fatal(err)
	}
	user := "a" + strings.Repeat("b", 31)
	v, err := f.s.Account(ss, user, setupPassword)
	if err != nil {
		t.Fatal(err)
	}
	label := TOTPLabel(user, strings.Repeat("h_ö!", 30))
	if host := label[strings.LastIndex(label, "@")+1:]; len(host) != 32 || strings.ContainsAny(host, "_ö!") {
		t.Errorf("label host %q, want 32 cleaned bytes", host)
	}
	res, err := readQR(v.QR)
	if err != nil || string(res.text) != v.URI {
		t.Errorf("read %q (%v), want %q", res.text, err, v.URI)
	}
}

// Nothing secret reaches the Setup's log.
func TestSetupLogHoldsNoSecret(t *testing.T) {
	f := newSetupFixture(t)
	_, _ = f.s.Start("10.0.0.1", "aaaa-bbbb")
	ss, v, codes := setupToCodes(t, f)
	_, _, _, err := f.s.Finish(ss, func(c *AdminCreds) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	logs := f.logs.String()
	secrets := append([]string{f.code, strings.ReplaceAll(f.code, "-", ""), setupPassword, v.Secret, v.URI, "aaaa-bbbb"}, codes...)
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("the log holds %q:\n%s", s, logs)
		}
	}
}
