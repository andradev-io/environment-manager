package pkgrequest_test

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// pkgrequest re-implements the API token name rule (it stays a leaf and
// cannot import internal/admin): "token:<name>" is a valid requestedBy
// exactly when admin.ValidateTokenName accepts the name.
func TestRequestedByFollowsTheTokenNameRule(t *testing.T) {
	names := []string{
		"", "a", "Z", "0", "ci", "CI-bot_2.x", "a.b", "a-", "a_", "a.",
		"-a", ".a", "_a", " a", "a b", "a\n", "a\x00", "a/b", "a:b", "a@b", "é", "aé",
		strings.Repeat("a", 63), strings.Repeat("a", 64), strings.Repeat("a", 65),
	}
	for c := 0; c < 128; c++ {
		names = append(names, "a"+string(rune(c)), string(rune(c)))
	}
	for _, n := range names {
		want := admin.ValidateTokenName(n) == nil
		if got := pkgrequest.ValidRequestedBy(pkgrequest.RequestedByToken(n)); got != want {
			t.Errorf("token name %q: requestedBy valid %v, admin says %v", n, got, want)
		}
	}
}
