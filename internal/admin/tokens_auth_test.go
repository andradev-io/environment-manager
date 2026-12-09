package admin

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- D7 (TOK-3, AUTH-04, DCONF-09): bcrypt only for a prefix match ---

// unknownPrefixToken returns a well-formed token whose 12-character prefix
// matches none of the stored tokens.
func unknownPrefixToken(t *testing.T, dir string) string {
	t.Helper()
	taken := map[string]bool{}
	for _, r := range storedTokens(t, dir) {
		taken[r.Prefix] = true
	}
	for i := 0; ; i++ {
		tok := TokenPrefix + fmt.Sprintf("%05x", i) + strings.Repeat("0", 59)
		if !taken[tokenPrefixOf(tok)] {
			return tok
		}
	}
}

func TestAuthenticateComparesOnlyPrefixMatches(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	var plains []string
	for _, name := range []string{"a", "b", "c"} {
		plains = append(plains, mustCreateToken(t, dir, name))
	}
	// Records that expired still sit in the file until the next write; a
	// token that does not share their prefix must not pay for them either.
	mustCreateToken(t, dir, "old")
	expireStoredToken(t, dir, "old")
	compares := onTokenCompare(t, nil)

	known := plains[1]
	wrongSecret := known[:tokenPrefixLen] + strings.Repeat("0", len(known)-tokenPrefixLen)
	if wrongSecret == known {
		t.Fatal("test token collision")
	}
	cases := []struct {
		name     string
		token    string
		compares int32
		err      error
	}{
		{"known token", known, 1, nil},
		{"same prefix, wrong secret", wrongSecret, 1, ErrTokenInvalid},
		{"well-formed, unknown prefix", unknownPrefixToken(t, dir), 0, ErrTokenInvalid},
		{"empty", "", 0, ErrTokenInvalid},
		{"no envmgr_ prefix", "garbage", 0, ErrTokenInvalid},
		{"63 hex characters", TokenPrefix + strings.Repeat("a", 63), 0, ErrTokenInvalid},
		{"65 hex characters", TokenPrefix + strings.Repeat("a", 65), 0, ErrTokenInvalid},
		{"upper-case hex", TokenPrefix + strings.Repeat("A", 64), 0, ErrTokenInvalid},
		{"the prefix alone", known[:tokenPrefixLen], 0, ErrTokenInvalid},
	}
	for _, c := range cases {
		compares.Store(0)
		rec, err := Authenticate(dir, c.token)
		switch {
		case c.err == nil && (err != nil || rec.Name != "b"):
			t.Errorf("%s: Authenticate = %+v, %v; want token b", c.name, rec, err)
		case c.err != nil && !errors.Is(err, c.err):
			t.Errorf("%s: err = %v, want %v", c.name, err, c.err)
		}
		if got := compares.Load(); got != c.compares {
			t.Errorf("%s: %d bcrypt compares, want %d", c.name, got, c.compares)
		}
	}
}

// --- TOK-1 / AUTH-02 / REST-10: no lost update ---

// onceDuringCheck runs fn inside Authenticate's window between its lock-free
// read and its lastUsedAt write, the first time it compares a hash. A flag,
// not sync.Once: fn may call Authenticate itself, and a nested Once.Do
// would wait for the outer one forever.
func onceDuringCheck(t *testing.T, fn func()) {
	t.Helper()
	var fired atomic.Bool
	onTokenCompare(t, func() {
		if fired.CompareAndSwap(false, true) {
			fn()
		}
	})
}

// A revoke and a create that complete while a request is being checked must
// both survive that request's lastUsedAt write: the revoked token stays
// revoked (and refused), the new token stays.
func TestAuthenticateKeepsRevokeAndCreateMadeDuringItsCheck(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	user := mustCreateToken(t, dir, "user")
	leaked := mustCreateToken(t, dir, "leaked")
	var fresh string
	onceDuringCheck(t, func() {
		if err := RevokeToken(dir, "leaked"); err != nil {
			t.Errorf("RevokeToken: %v", err)
		}
		var err error
		if fresh, _, err = CreateToken(dir, "fresh", []string{"read"}, time.Now().Add(time.Hour)); err != nil {
			t.Errorf("CreateToken: %v", err)
		}
	})

	rec, err := Authenticate(dir, user)
	if err != nil || rec.Name != "user" {
		t.Fatalf("Authenticate(user): %+v, %v", rec, err)
	}
	stored := storedTokens(t, dir)
	if _, ok := stored["leaked"]; ok {
		t.Fatal("the revoked token is back in tokens.json")
	}
	if _, ok := stored["fresh"]; !ok {
		t.Fatal("the token created during the check vanished")
	}
	if stored["user"].LastUsedAt == nil {
		t.Fatal("lastUsedAt of the authenticated token not recorded")
	}
	if _, err := Authenticate(dir, leaked); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("revoked token: err = %v, want ErrTokenInvalid", err)
	}
	if _, err := Authenticate(dir, fresh); err != nil {
		t.Fatalf("new token: %v", err)
	}
}

// A token revoked while its own request is being checked is refused on that
// request too, and its record is not written back.
func TestAuthenticateRefusesATokenRevokedDuringItsCheck(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	user := mustCreateToken(t, dir, "user")
	mustCreateToken(t, dir, "other")
	onceDuringCheck(t, func() {
		if err := RevokeToken(dir, "user"); err != nil {
			t.Errorf("RevokeToken: %v", err)
		}
	})

	if _, err := Authenticate(dir, user); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("err = %v, want ErrTokenInvalid", err)
	}
	stored := storedTokens(t, dir)
	if _, ok := stored["user"]; ok {
		t.Fatal("the revoked token was written back")
	}
	if _, ok := stored["other"]; !ok {
		t.Fatal("another token was lost")
	}
}

// Revoked and re-created under the same name during the check: the old
// plaintext is refused and the new record is left exactly as created.
func TestAuthenticateRefusesATokenReplacedDuringItsCheck(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	user := mustCreateToken(t, dir, "user")
	var replaced TokenRecord
	onceDuringCheck(t, func() {
		if err := RevokeToken(dir, "user"); err != nil {
			t.Errorf("RevokeToken: %v", err)
		}
		var err error
		if _, replaced, err = CreateToken(dir, "user", []string{"read"}, time.Now().Add(time.Hour)); err != nil {
			t.Errorf("CreateToken: %v", err)
		}
	})

	if _, err := Authenticate(dir, user); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("err = %v, want ErrTokenInvalid", err)
	}
	got := storedTokens(t, dir)["user"]
	if got.Hash != replaced.Hash || got.LastUsedAt != nil {
		t.Fatalf("the re-created token was changed: %+v", got)
	}
}

// A use recorded by another request while this one was checked is kept: the
// throttle is evaluated again under the lock.
func TestAuthenticateKeepsAUseRecordedDuringItsCheck(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	user := mustCreateToken(t, dir, "user")
	var first TokenRecord
	onceDuringCheck(t, func() {
		var err error
		if first, err = Authenticate(dir, user); err != nil || first.LastUsedAt == nil {
			t.Errorf("inner Authenticate: %+v, %v", first, err)
		}
	})

	rec, err := Authenticate(dir, user)
	if err != nil || rec.LastUsedAt == nil || first.LastUsedAt == nil {
		t.Fatalf("Authenticate: %+v, %v", rec, err)
	}
	stored := storedTokens(t, dir)["user"]
	if stored.LastUsedAt == nil || !stored.LastUsedAt.Equal(*first.LastUsedAt) || !rec.LastUsedAt.Equal(*first.LastUsedAt) {
		t.Fatalf("lastUsedAt rewritten within the minute: stored %v, returned %v, first %v", stored.LastUsedAt, rec.LastUsedAt, first.LastUsedAt)
	}
}
