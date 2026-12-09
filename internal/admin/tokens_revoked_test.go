package admin

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A token revoked while its own request is checked, alone or revoked and
// created again under its name, is refused with ErrTokenRevoked, which is
// still an ErrTokenInvalid, so a caller can tell this race apart from a
// guessed token without any other caller letting it through.
func TestAuthenticateReportsARevokeDuringItsCheck(t *testing.T) {
	cases := []struct {
		name   string
		during func(t *testing.T, dir string)
	}{
		{"revoked", func(t *testing.T, dir string) {
			if err := RevokeToken(dir, "user"); err != nil {
				t.Errorf("RevokeToken: %v", err)
			}
		}},
		{"revoked and created again", func(t *testing.T, dir string) {
			if err := RevokeToken(dir, "user"); err != nil {
				t.Errorf("RevokeToken: %v", err)
			}
			if _, _, err := CreateToken(dir, "user", []string{"read"}, time.Now().Add(time.Hour)); err != nil {
				t.Errorf("CreateToken: %v", err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			useCheapTokenHash(t)
			dir := t.TempDir()
			user := mustCreateToken(t, dir, "user")
			onceDuringCheck(t, func() { c.during(t, dir) })

			rec, err := Authenticate(dir, user)
			if !errors.Is(err, ErrTokenRevoked) || !errors.Is(err, ErrTokenInvalid) {
				t.Fatalf("Authenticate = %+v, %v; want ErrTokenRevoked, also an ErrTokenInvalid", rec, err)
			}
			if rec.Name != "" {
				t.Fatalf("a refused token returned its record %+v", rec)
			}
		})
	}
}

// Every other refusal stays a plain ErrTokenInvalid or ErrTokenExpired,
// never ErrTokenRevoked: an unknown, malformed or expired token, a wrong
// secret behind a known prefix, and a token revoked before the request
// came. Those are the failures a guesser makes, and the web layer counts
// them.
func TestAuthenticateRevokedOnlyForTheRace(t *testing.T) {
	useCheapTokenHash(t)
	dir := t.TempDir()
	known := mustCreateToken(t, dir, "known")
	old := mustCreateToken(t, dir, "old")
	gone := mustCreateToken(t, dir, "gone")
	if err := RevokeToken(dir, "gone"); err != nil {
		t.Fatal(err)
	}
	// Last: every write drops expired records from the file.
	expireStoredToken(t, dir, "old")
	wrongSecret := known[:tokenPrefixLen] + strings.Repeat("0", len(known)-tokenPrefixLen)
	if wrongSecret == known {
		t.Fatal("test token collision")
	}
	cases := []struct {
		name  string
		token string
		want  error
	}{
		{"unknown prefix", unknownPrefixToken(t, dir), ErrTokenInvalid},
		{"malformed", "not-a-token", ErrTokenInvalid},
		{"empty", "", ErrTokenInvalid},
		{"same prefix, wrong secret", wrongSecret, ErrTokenInvalid},
		{"expired", old, ErrTokenExpired},
		{"revoked before the request", gone, ErrTokenInvalid},
	}
	for _, c := range cases {
		_, err := Authenticate(dir, c.token)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if errors.Is(err, ErrTokenRevoked) {
			t.Errorf("%s: err = %v, reported as revoked during the check", c.name, err)
		}
	}
	if _, err := Authenticate(dir, known); err != nil {
		t.Fatalf("known token: %v", err)
	}
}
