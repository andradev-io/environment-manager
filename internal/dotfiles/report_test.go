package dotfiles

import "testing"

func TestPrintableEscapesLineAndParagraphSeparators(t *testing.T) {
	in := "a\u2028b\u2029c"
	if got, want := Printable(in), `a\u2028b\u2029c`; got != want {
		t.Fatalf("Printable(%q) = %q, want %q", in, got, want)
	}
}
