package admin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestCreateTokenShape(t *testing.T) {
	dir := t.TempDir()
	plain, rec, err := CreateToken(dir, "ci", []string{"read"}, time.Now().Add(90*24*time.Hour))
	if err != nil {
		t.Fatalf(`CreateToken: %v`, err)
	}
	if !strings.HasPrefix(plain, TokenPrefix) || len(plain) != len(TokenPrefix)+64 {
		t.Fatalf(`token shape wrong: %q (len %d)`, plain, len(plain))
	}
	if rec.Name != "ci" || len(rec.Scopes) != 1 || rec.LastUsedAt != nil {
		t.Fatalf(`unexpected record: %+v`, rec)
	}
	if !strings.HasPrefix(rec.Hash, "$2") {
		t.Fatalf(`hash is not bcrypt: %q`, rec.Hash)
	}
	// Expiry near 90d.
	if d := time.Until(rec.ExpiresAt); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf(`expiry off: %v`, d)
	}
}

func TestCreateTokenValidation(t *testing.T) {
	dir := t.TempDir()
	future := time.Now().Add(time.Hour)
	if _, _, err := CreateToken(dir, "", []string{"read"}, future); err == nil {
		t.Fatal(`empty name accepted`)
	}
	if _, _, err := CreateToken(dir, "x", nil, future); err == nil {
		t.Fatal(`nil scopes accepted`)
	}
	if _, _, err := CreateToken(dir, "x", []string{"nope"}, future); err == nil {
		t.Fatal(`unknown scope accepted`)
	}
	if _, _, err := CreateToken(dir, "x", []string{"read"}, time.Time{}); err == nil {
		t.Fatal(`zero expiry accepted`)
	}
	if _, _, err := CreateToken(dir, "x", []string{"read"}, time.Now().Add(-time.Hour)); err == nil {
		t.Fatal(`past expiry accepted`)
	}
	// Duplicate active name.
	if _, _, err := CreateToken(dir, "dup", []string{"read"}, future); err != nil {
		t.Fatalf(`first create: %v`, err)
	}
	if _, _, err := CreateToken(dir, "dup", []string{"read"}, future); err == nil {
		t.Fatal(`duplicate name accepted`)
	}
}

func TestTokenExpiryForms(t *testing.T) {
	for _, v := range []string{"90d", "30d", "365d", "1d"} {
		if _, err := ParseExpiry(v); err != nil {
			t.Fatalf(`ParseExpiry(%q): %v`, v, err)
		}
	}
	// D9 refuses a date in the past, so a fixed date literal would start
	// failing once that date passes: use one 30 days after today (UTC).
	iso := time.Now().UTC().AddDate(0, 0, 30).Format(time.DateOnly)
	if d, err := ParseExpiry(iso); err != nil {
		t.Fatalf(`ISO date %s: %v`, iso, err)
	} else if d.IsZero() {
		t.Fatal(`zero date`)
	}
	for _, v := range []string{"", "0d", "-3d", "90", "90dd", "2027-13-01", "not-a-date"} {
		if _, err := ParseExpiry(v); err == nil {
			t.Fatalf(`ParseExpiry(%q) accepted`, v)
		}
	}
}

func TestAuthenticateRoundTripAndScopes(t *testing.T) {
	dir := t.TempDir()
	plain, _, err := CreateToken(dir, "t", []string{"read", "profiles:write"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf(`create: %v`, err)
	}
	rec, err := Authenticate(dir, plain)
	if err != nil {
		t.Fatalf(`Authenticate: %v`, err)
	}
	if rec.Name != "t" || !rec.HasScope("read") || !rec.HasScope("profiles:write") || rec.HasScope("webhooks:admin") {
		t.Fatalf(`unexpected record: %+v`, rec)
	}
	if _, err := Authenticate(dir, TokenPrefix+strings.Repeat(`0`, 64)); err == nil {
		t.Fatal(`unknown token accepted`)
	}
	if _, err := Authenticate(dir, `garbage`); err == nil {
		t.Fatal(`garbage token accepted`)
	}
}

func TestExpiredTokenRefused(t *testing.T) {
	dir := t.TempDir()
	plain, _, err := CreateToken(dir, "old", []string{"read"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf(`create: %v`, err)
	}
	// Force expiry by rewriting the stored record.
	b, err := os.ReadFile(filepath.Join(dir, tokensFile))
	if err != nil {
		t.Fatal(err)
	}
	var list []TokenRecord
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	list[0].ExpiresAt = time.Now().Add(-time.Minute).UTC()
	nb, _ := json.Marshal(list)
	if err := os.WriteFile(filepath.Join(dir, tokensFile), nb, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Authenticate(dir, plain); err == nil || !strings.Contains(err.Error(), `expired`) {
		t.Fatalf(`expired token: err=%v`, err)
	}
	// Listing drops it. ListTokens never writes (work item 2 of the fix
	// round: a read that saves can undo a concurrent revoke), so the record
	// is still in the file until the next write.
	active, err := ListTokens(dir)
	if err != nil || len(active) != 0 {
		t.Fatalf(`ListTokens: %v len=%d`, err, len(active))
	}
	b, _ = os.ReadFile(filepath.Join(dir, tokensFile))
	if !strings.Contains(string(b), `"old"`) {
		t.Fatal(`ListTokens rewrote tokens.json`)
	}
	// A fresh create is allowed again (count no longer includes it) and is
	// the next write: the expired record leaves the file with it.
	if _, _, err := CreateToken(dir, "old", []string{"read"}, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf(`recreate after expiry: %v`, err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, tokensFile))
	if n := strings.Count(string(b), `"old"`); n != 1 {
		t.Fatalf(`expired record not dropped by the next write: %d records named old`, n)
	}
}

func TestTokenFileStoresHashOnly(t *testing.T) {
	dir := t.TempDir()
	plain, _, err := CreateToken(dir, "secret-test", []string{"read"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, tokensFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), plain) {
		t.Fatal(`plaintext found in tokens.json`)
	}
	// bcrypt cost is 10 (owner-pinned): read it from the stored hash.
	var stored []TokenRecord
	if err := json.Unmarshal(b, &stored); err != nil || len(stored) != 1 {
		t.Fatalf(`tokens.json: %v (%d records)`, err, len(stored))
	}
	if cost, err := bcrypt.Cost([]byte(stored[0].Hash)); err != nil || cost != 10 {
		t.Fatalf(`stored hash cost = %d (%v), want 10`, cost, err)
	}
	st, err := os.Stat(filepath.Join(dir, tokensFile))
	if err != nil {
		t.Fatalf(`stat: %v`, err)
	}
	// Windows has no POSIX permission bits: Stat reports 0666 for a normal
	// file regardless of the mode passed at creation, so the 0600 contract
	// of tokens.json is asserted on Unix only.
	if runtime.GOOS != "windows" {
		if st.Mode().Perm() != 0600 {
			t.Fatalf(`mode: %v`, st.Mode())
		}
	}
	// Revoke and authenticate again.
	if err := RevokeToken(dir, "secret-test"); err != nil {
		t.Fatalf(`revoke: %v`, err)
	}
	if err := RevokeToken(dir, `missing`); err == nil {
		t.Fatal(`unknown revoke accepted`)
	}
	if _, err := Authenticate(dir, plain); err == nil {
		t.Fatal(`revoked token authenticated`)
	}
}

func TestMaxActiveTokens(t *testing.T) {
	dir := t.TempDir()
	future := time.Now().Add(time.Hour)
	for i := 0; i < maxActiveTokens; i++ {
		if _, _, err := CreateToken(dir, fmtTokenName(i), []string{"read"}, future); err != nil {
			t.Fatalf(`create %d: %v`, i, err)
		}
	}
	if _, _, err := CreateToken(dir, "one-too-many", []string{"read"}, future); err == nil {
		t.Fatal(`over-cap create accepted`)
	}
	// Revoke one; the next create fits again.
	if err := RevokeToken(dir, fmtTokenName(0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CreateToken(dir, "one-too-many", []string{"read"}, future); err != nil {
		t.Fatalf(`create after revoke: %v`, err)
	}
}

func fmtTokenName(i int) string {
	return fmt.Sprintf("tok-%c%c", 'a'+i%26, '0'+i/26)
}

func TestLastUsedAtThrottle(t *testing.T) {
	dir := t.TempDir()
	plain, _, err := CreateToken(dir, "t", []string{"read"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	first, err := Authenticate(dir, plain)
	if err != nil {
		t.Fatal(err)
	}
	if first.LastUsedAt == nil {
		t.Fatal(`lastUsedAt not set`)
	}
	second, err := Authenticate(dir, plain)
	if err != nil {
		t.Fatal(err)
	}
	if !second.LastUsedAt.Equal(*first.LastUsedAt) {
		t.Fatal(`lastUsedAt updated within the minute window`)
	}
	// Force an older lastUsedAt and re-authenticate.
	p := filepath.Join(dir, tokensFile)
	b, _ := os.ReadFile(p)
	var list []TokenRecord
	_ = json.Unmarshal(b, &list)
	old := time.Now().Add(-2 * time.Minute).UTC()
	list[0].LastUsedAt = &old
	nb, _ := json.Marshal(list)
	_ = os.WriteFile(p, nb, 0600)
	third, err := Authenticate(dir, plain)
	if err != nil {
		t.Fatal(err)
	}
	if !third.LastUsedAt.After(old) {
		t.Fatal(`lastUsedAt not refreshed after the minute window`)
	}
}
