package admin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- D8 (TOK-5): token names ---

func TestValidateTokenName(t *testing.T) {
	valid := []string{
		"a", "Z", "7", "ci", "CI-2026", "deploy.bot_1", "a-", "a.", "a_", "0.0",
		strings.Repeat("a", 64), "x" + strings.Repeat("-", 63),
	}
	for _, name := range valid {
		if err := ValidateTokenName(name); err != nil {
			t.Errorf("ValidateTokenName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{
		"", ".", "..", "-ci", "_ci", ".ci", "ci token", " ci", "ci ", "ci/x", `ci\x`,
		"ci:1", "a+b", "a@b", "a%2f", "ci\n", "ci\r", "ci\t", "ci\x00", "ci\x7f",
		"é", "cí", "ci​", strings.Repeat("a", 65),
	}
	// One fixed message for every non-empty invalid name: the input (which
	// may hold control characters) is never echoed back.
	var message string
	for _, name := range invalid {
		err := ValidateTokenName(name)
		if !errors.Is(err, ErrInvalidTokenName) {
			t.Errorf("ValidateTokenName(%q) = %v, want ErrInvalidTokenName", name, err)
			continue
		}
		if name == "" {
			continue
		}
		if message == "" {
			message = err.Error()
		}
		if err.Error() != message {
			t.Errorf("ValidateTokenName(%q) = %q, want the fixed message %q", name, err, message)
		}
	}
}

// CreateToken refuses every name ValidateTokenName refuses, before touching
// the store.
func TestCreateTokenRefusesInvalidNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", "..", "-flag", "a/b", "line\nbreak", strings.Repeat("n", 65)} {
		if _, _, err := CreateToken(dir, name, []string{"read"}, time.Now().Add(time.Hour)); !errors.Is(err, ErrInvalidTokenName) {
			t.Errorf("CreateToken(%q) = %v, want ErrInvalidTokenName", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, tokensFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused create wrote tokens.json (stat: %v)", err)
	}
}

// --- D9 (TOK-6, CLI-09): expiry ---

// fixedNow is a Wednesday afternoon in UTC, well away from any day boundary.
var fixedNow = time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC)

func TestParseExpiryDayCounts(t *testing.T) {
	for _, c := range []struct {
		in   string
		days int
	}{{"1d", 1}, {"30d", 30}, {"90d", 90}, {"365d", 365}, {"366d", 366}} {
		got, err := parseExpiryAt(c.in, fixedNow)
		if err != nil {
			t.Errorf("parseExpiryAt(%q): %v", c.in, err)
			continue
		}
		if want := fixedNow.Add(time.Duration(c.days) * 24 * time.Hour); !got.Equal(want) {
			t.Errorf("parseExpiryAt(%q) = %v, want %v", c.in, got, want)
		}
	}
	for _, in := range []string{
		"0d", "367d", "400d", "3000000d", "99999999999999999999d", "-1d", "+5d", "05d",
		"1.5d", "1e2d", "d", "dd", "90dd", "90D", "90", "", " 90d", "90d ", "٩٠d",
	} {
		if _, err := parseExpiryAt(in, fixedNow); !errors.Is(err, ErrInvalidExpiry) {
			t.Errorf("parseExpiryAt(%q) = %v, want ErrInvalidExpiry", in, err)
		}
	}
}

// An ISO date means valid through that whole day in UTC: the expiry instant
// is 00:00 UTC of the next day. Today (UTC) is accepted, yesterday is not,
// and the last accepted date is 366 days after today.
func TestParseExpiryISODate(t *testing.T) {
	for _, c := range []struct {
		in   string
		want time.Time
	}{
		{"2026-12-09", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}, // today
		{"2027-03-01", time.Date(2027, 3, 2, 0, 0, 0, 0, time.UTC)},
		{"2027-12-10", time.Date(2027, 12, 11, 0, 0, 0, 0, time.UTC)}, // today + 366 days
	} {
		got, err := parseExpiryAt(c.in, fixedNow)
		if err != nil || !got.Equal(c.want) || got.Location() != time.UTC {
			t.Errorf("parseExpiryAt(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{
		"2026-12-08",           // yesterday
		"2020-01-01",           // long past
		"2027-12-11",           // today + 367 days
		"9999-12-31",           // effectively never
		"2027-13-01",           // no such month
		"2027-02-29",           // no such day (2027 is not a leap year)
		"2027-3-1",             // not zero-padded
		"2027-03-1",            // not zero-padded
		"2027/03/01",           // wrong separator
		"2027-03-01T00:00:00Z", // a timestamp, not a date
		" 2027-03-01",          // surrounding space
		"+2027-03-01",          // signed year
		"not-a-date",
	} {
		if _, err := parseExpiryAt(in, fixedNow); !errors.Is(err, ErrInvalidExpiry) {
			t.Errorf("parseExpiryAt(%q) = %v, want ErrInvalidExpiry", in, err)
		}
	}
}

// "Today" is the UTC date, whatever the caller's zone: at 21:30 on 9
// December in UTC-3 it is already 10 December in UTC.
func TestParseExpiryISODateUsesTheUTCDay(t *testing.T) {
	evening := time.Date(2026, 12, 9, 21, 30, 0, 0, time.FixedZone("UTC-3", -3*3600))
	got, err := parseExpiryAt("2026-12-10", evening)
	if err != nil || !got.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("parseExpiryAt(2026-12-10) at 21:30 UTC-3 = %v, %v", got, err)
	}
	if _, err := parseExpiryAt("2026-12-09", evening); !errors.Is(err, ErrInvalidExpiry) {
		t.Fatalf("a date that ended in UTC was accepted: %v", err)
	}
}

// A huge input is not echoed back whole.
func TestParseExpiryDoesNotEchoLongInput(t *testing.T) {
	for _, in := range []string{strings.Repeat("9", 4096) + "d", strings.Repeat("x", 4096)} {
		_, err := ParseExpiry(in)
		if !errors.Is(err, ErrInvalidExpiry) {
			t.Fatalf("ParseExpiry(huge) = %v, want ErrInvalidExpiry", err)
		}
		if n := len(err.Error()); n > 300 {
			t.Fatalf("ParseExpiry(huge) echoed a %d-byte message", n)
		}
	}
}

// CreateToken enforces D9 on the instant it is given, whatever produced it,
// and accepts the longest values ParseExpiry produces.
func TestCreateTokenExpiryBounds(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	now := time.Now()
	for name, exp := range map[string]time.Time{
		"zero":          {},
		"past":          now.Add(-time.Minute),
		"now":           now,
		"368 days":      now.AddDate(0, 0, 368),
		"year 10000":    time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		"far in future": now.AddDate(100, 0, 0),
	} {
		if _, _, err := CreateToken(dir, "x", []string{"read"}, exp); !errors.Is(err, ErrInvalidExpiry) {
			t.Errorf("CreateToken expiring %s: err = %v, want ErrInvalidExpiry", name, err)
		}
	}
	longest := now.UTC().AddDate(0, 0, maxExpiryDays).Format(time.DateOnly)
	for i, in := range []string{"366d", longest} {
		exp, err := ParseExpiry(in)
		if err != nil {
			t.Fatalf("ParseExpiry(%q): %v", in, err)
		}
		if _, _, err := CreateToken(dir, []string{"days", "date"}[i], []string{"read"}, exp); err != nil {
			t.Errorf("CreateToken with ParseExpiry(%q): %v", in, err)
		}
	}
}

// --- typed errors: every failure matches its sentinel with errors.Is and
// keeps the text other packages match today ---

func TestTokenErrorsAreTyped(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	future := time.Now().Add(time.Hour)
	create := func(name string, scopes []string, exp time.Time) error {
		_, _, err := CreateToken(dir, name, scopes, exp)
		return err
	}
	mustCreateToken(t, dir, "dup")
	mustCreateToken(t, dir, "stale")
	expired := mustCreateToken(t, dir, "expired")
	expireStoredToken(t, dir, "expired")

	type check struct {
		name string
		err  error
		kind error
		text string // substring the CLI, the REST API or their tests rely on
	}
	_, parseErr := ParseExpiry("forever")
	_, pastErr := ParseExpiry("2020-01-01")
	_, authUnknown := Authenticate(dir, TokenPrefix+strings.Repeat("0", 64))
	_, authMalformed := Authenticate(dir, "garbage")
	_, authExpired := Authenticate(dir, expired)
	checks := []check{
		{"empty name", create("", []string{"read"}, future), ErrInvalidTokenName, "token name is required"},
		{"bad name", create("a b", []string{"read"}, future), ErrInvalidTokenName, "invalid token name"},
		{"ValidateTokenName", ValidateTokenName(".."), ErrInvalidTokenName, "invalid token name"},
		{"no scopes", create("x", nil, future), ErrInvalidScopes, "invalid scopes"},
		{"unknown scope", create("x", []string{"nope"}, future), ErrInvalidScopes, "invalid scopes"},
		{"zero expiry", create("x", []string{"read"}, time.Time{}), ErrInvalidExpiry, "expiry is required"},
		{"past expiry", create("x", []string{"read"}, time.Now().Add(-time.Hour)), ErrInvalidExpiry, "must be in the future"},
		{"expiry too far", create("x", []string{"read"}, time.Now().AddDate(0, 0, 400)), ErrInvalidExpiry, "366 days"},
		{"ParseExpiry form", parseErr, ErrInvalidExpiry, "invalid expiry"},
		{"ParseExpiry past date", pastErr, ErrInvalidExpiry, "invalid expiry"},
		{"duplicate", create("dup", []string{"read"}, future), ErrTokenExists, "already exists"},
		{"revoke unknown", RevokeToken(dir, "missing"), ErrTokenNotFound, "not found"},
		{"unknown token", authUnknown, ErrTokenInvalid, ""},
		{"malformed token", authMalformed, ErrTokenInvalid, ""},
		{"expired token", authExpired, ErrTokenExpired, "expired"},
	}
	for _, c := range checks {
		if !errors.Is(c.err, c.kind) {
			t.Errorf("%s: err = %v, want errors.Is %v", c.name, c.err, c.kind)
			continue
		}
		if !strings.Contains(c.err.Error(), c.text) {
			t.Errorf("%s: %q lost the text %q", c.name, c.err, c.text)
		}
		if strings.Contains(c.err.Error(), dir) || strings.Contains(c.err.Error(), "$2") {
			t.Errorf("%s: %q holds a path or a hash", c.name, c.err)
		}
	}

	// Too many: fill up to the cap (dup, stale and expired already exist;
	// the expired one does not count).
	for i := 2; i < maxActiveTokens; i++ {
		mustCreateToken(t, dir, fmtTokenName(i))
	}
	err := create("one-too-many", []string{"read"}, future)
	if !errors.Is(err, ErrTooManyTokens) || !strings.Contains(err.Error(), "too many active tokens") {
		t.Fatalf("over the cap: %v", err)
	}
}
