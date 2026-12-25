package complete

import (
	"slices"
	"testing"
)

func TestFilter(t *testing.T) {
	got := filter([]string{"a", "ab", "a\x1b[2J", "a\nb", "b", "ac"}, []string{"ac"}, "a")
	if want := []string{"a", "ab"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
