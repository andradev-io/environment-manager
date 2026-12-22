package mcpview

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEscape(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello world", "hello world"},
		{"ansi", "\x1b[31mred\x1b[0m text", "red text"},
		{"ansi unterminated", "a\x1b[31", "a"},
		{"bidi", "abc\u202edef\u2066x\u2069", "abcdefx"},
		{"zero width", "a\u200bb\u200dc\ufeffd", "abcd"},
		{"control", "a\x00b\x07c\x7fd", "abcd"},
		{"whitespace", "  a \n\t b\r\n", "a b"},
		{"invalid utf8", "a\xffb", "ab"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		if got := Escape(c.in, 0); got != c.want {
			t.Errorf("%s: Escape(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestEscapeCap(t *testing.T) {
	long := strings.Repeat("é", MaxTextRunes+50)
	if got := Escape(long, 0); utf8.RuneCountInString(got) != MaxTextRunes {
		t.Errorf("default cap: got %d runes, want %d", utf8.RuneCountInString(got), MaxTextRunes)
	}
	if got := Escape("abcdefgh", 5); got != "abcde" {
		t.Errorf("cap 5: got %q", got)
	}
}

func TestEscapeCapWithSpaces(t *testing.T) {
	got := Escape("ab cd ef", 5)
	if utf8.RuneCountInString(got) > 5 || strings.HasSuffix(got, " ") {
		t.Errorf("cap with spaces: got %q", got)
	}
	if got != "ab cd" {
		t.Errorf("got %q, want %q", got, "ab cd")
	}
}

func TestPage(t *testing.T) {
	start, end, next, err := Page(5, 2, "")
	if err != nil || start != 0 || end != 2 || next == "" {
		t.Fatalf("page 1: %d %d %q %v", start, end, next, err)
	}
	start, end, next2, err := Page(5, 2, next)
	if err != nil || start != 2 || end != 4 || next2 == "" {
		t.Fatalf("page 2: %d %d %q %v", start, end, next2, err)
	}
	start, end, next3, err := Page(5, 2, next2)
	if err != nil || start != 4 || end != 5 || next3 != "" {
		t.Fatalf("page 3: %d %d %q %v", start, end, next3, err)
	}
	if start, end, next, err := Page(5, 0, ""); err != nil || start != 0 || end != 5 || next != "" {
		t.Errorf("default limit: %d %d %q %v", start, end, next, err)
	}
	if start, end, next, err := Page(0, 0, ""); err != nil || start != 0 || end != 0 || next != "" {
		t.Errorf("empty list: %d %d %q %v", start, end, next, err)
	}
	if _, _, _, err := Page(5, 2, encodeCursor(5)); err != nil {
		t.Errorf("cursor at the end must be accepted: %v", err)
	}
}

func TestPageInvalid(t *testing.T) {
	for _, limit := range []int{-1, MaxLimit + 1} {
		if _, _, _, err := Page(5, limit, ""); err == nil || err.Code != CodeInvalidArgument {
			t.Errorf("limit %d: got %v, want invalid_argument", limit, err)
		}
	}
	for _, c := range []string{"zzz", "!!", encodeCursor(6), "eDE" /* "x1" */, "by0x" /* "o-1" */, "b2E" /* "oa" */} {
		if _, _, _, err := Page(5, 2, c); err == nil || err.Code != CodeInvalidArgument {
			t.Errorf("cursor %q: got %v, want invalid_argument", c, err)
		}
	}
}
