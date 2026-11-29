package out

import (
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

const (
	bidiOverride = "\xe2\x80\xae" // U+202E RIGHT-TO-LEFT OVERRIDE
	zeroWidth    = "\xe2\x80\x8b" // U+200B ZERO WIDTH SPACE
	backslashU   = `\` + "u"
)

func TestClean(t *testing.T) {
	cases := map[string]string{
		"plain text, spaces ok":    "plain text, spaces ok",
		"a\nb\r\tc":                `a\nb\r\tc`,
		"\x1b[31mred\x07":          `\x1b[31mred\x07`,
		"rtl" + bidiOverride + "x": "rtl" + backslashU + "202ex",
		"zero" + zeroWidth + "w":   "zero" + backslashU + "200bw",
		"c1\xc2\x9bx":              `c1\x9bx`,
		"bad\xffbyte":              "bad" + backslashU + "fffdbyte",
		"accents: caf\xc3\xa9":     "accents: caf\xc3\xa9",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDescribeQuotes(t *testing.T) {
	r := profile.SecretRef{Provider: profile.ProviderGopass, Path: "a/\x1bb", Field: "f" + bidiOverride}
	if got, want := Describe(r), `gopass "a/\x1bb" field "f`+backslashU+`202e"`; got != want {
		t.Fatalf("Describe = %q, want %q", got, want)
	}
}
