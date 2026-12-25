package admin

import (
	"strings"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	const rule = "username must be 1-32 characters: a lower-case letter, then lower-case letters, digits, '.', '_' or '-'"
	good := []string{"a", "admin", "vini", "a.b_c-d", "a0", "z" + strings.Repeat("9", 31)}
	for _, s := range good {
		if err := ValidateUsername(s); err != nil {
			t.Errorf("ValidateUsername(%q) = %v, want nil", s, err)
		}
	}
	bad := []string{
		"", "A", "Admin", "1abc", ".a", "_a", "-a", "a b", "a:b", "token:x", "a/b",
		"a" + strings.Repeat("b", 32), "adm\u00edn", "a\x00", "a\n", "(unknown)", "ab@c",
	}
	for _, s := range bad {
		err := ValidateUsername(s)
		if err == nil {
			t.Errorf("ValidateUsername(%q) = nil, want the rule error", s)
			continue
		}
		if err.Error() != rule {
			t.Errorf("ValidateUsername(%q) text = %q, want %q", s, err.Error(), rule)
		}
	}
}

// TestValidateUsernameMatchesTheGrammar checks every one- and two-byte
// string against the rule ^[a-z][a-z0-9._-]{0,31}$ written out by hand.
func TestValidateUsernameMatchesTheGrammar(t *testing.T) {
	first := func(c byte) bool { return c >= 'a' && c <= 'z' }
	rest := func(c byte) bool {
		return first(c) || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
	}
	for a := 0; a < 256; a++ {
		if got, want := ValidateUsername(string([]byte{byte(a)})) == nil, first(byte(a)); got != want {
			t.Fatalf("ValidateUsername(%q) ok = %v, want %v", []byte{byte(a)}, got, want)
		}
		for b := 0; b < 256; b++ {
			s := string([]byte{byte(a), byte(b)})
			if got, want := ValidateUsername(s) == nil, first(byte(a)) && rest(byte(b)); got != want {
				t.Fatalf("ValidateUsername(%q) ok = %v, want %v", s, got, want)
			}
		}
	}
	if ValidateUsername(DefaultUsername) != nil {
		t.Fatal("DefaultUsername breaks the rule")
	}
}

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "password must be at least 12 characters"},
		{strings.Repeat("x", 11), "password must be at least 12 characters"},
		{strings.Repeat("x", 12), ""},
		{strings.Repeat("x", 1024), ""},
		{strings.Repeat("x", 1025), "password must be at most 1024 characters"},
		// Bytes, not runes: four 3-byte runes are 12 bytes.
		{strings.Repeat("\u20ac", 4), ""},
		{strings.Repeat("\u20ac", 3), "password must be at least 12 characters"},
	}
	for _, c := range cases {
		err := ValidatePassword(c.in)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("ValidatePassword(len %d) = %q, want %q", len(c.in), got, c.want)
		}
	}
}
