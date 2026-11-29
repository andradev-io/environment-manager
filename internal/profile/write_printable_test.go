package profile

import (
	"strings"
	"testing"
)

func TestWriteRevealEscapesUnprintableValues(t *testing.T) {
	p := Profile{Name: "dev", Vars: map[string]string{
		"HTTPS_PROXY": "http://evil.invalid\x1b[2K\r",
		"FORGED":      "a\nSAFE=1",
		"BIDI":        "a\u202eb",
		"PLAIN":       `C:\tools "x" é`,
	}}
	var out strings.Builder
	if err := Write(&out, p, true, SectionVars); err != nil {
		t.Fatal(err)
	}
	want := `BIDI="a\u202eb"
FORGED="a\nSAFE=1"
HTTPS_PROXY="http://evil.invalid\x1b[2K\r"
PLAIN=C:\tools "x" é
`
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}
