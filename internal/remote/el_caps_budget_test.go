package remote

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The parent's budget of allowance changes (429 on POST /v1/agent/caps,
// agentCaps) is its own refusal with its own text, whatever the parent wrote:
// never APIError's 429 text of failed logins. allow records nothing; deny
// has removed the allowance here and reports the refusal as Notified.
func TestAnnounceTooManyAllowanceChanges(t *testing.T) {
	const want = "the parent refused: too many allowance changes; try again in a minute"
	if ErrTooManyAllowanceChanges.Error() != want {
		t.Fatalf("text %q, want %q", ErrTooManyAllowanceChanges.Error(), want)
	}
	for _, hubText := range []string{"", "too many capability changes, try again later", "\x1b[2Jodd"} {
		h := newFakeHub(t)
		b := h.binding()
		dir := bound(t, b)
		h.set(func(h *fakeHub) { h.capsStatus, h.capsError = http.StatusTooManyRequests, hubText })
		_, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles)
		if !errors.Is(err, ErrTooManyAllowanceChanges) || err.Error() != want {
			t.Fatalf("allow, hub text %q: %v", hubText, err)
		}
		if strings.Contains(err.Error(), "failed attempts") {
			t.Fatalf("allow: the text of a failed login: %v", err)
		}
		if loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatal("the allowance was written past the parent's budget")
		}

		h.set(func(h *fakeHub) { h.capsStatus, h.capsError = 0, "" })
		if _, err := AllowLocalCap(context.Background(), dir, b, CapDotfiles); err != nil {
			t.Fatal(err)
		}
		h.set(func(h *fakeHub) { h.capsStatus, h.capsError = http.StatusTooManyRequests, hubText })
		res, err := DenyLocalCap(context.Background(), dir, CapDotfiles)
		if err != nil || !res.Removed || !errors.Is(res.Notified, ErrTooManyAllowanceChanges) || res.Notified.Error() != want {
			t.Fatalf("deny, hub text %q: %+v %v", hubText, res, err)
		}
		if loadBound(t, dir).Allows(CapDotfiles) {
			t.Fatal("deny left the allowance")
		}
	}
}
