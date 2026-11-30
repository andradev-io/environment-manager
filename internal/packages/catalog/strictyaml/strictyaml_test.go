package strictyaml

import (
	"errors"
	"strings"
	"testing"
)

var normal = Options{MaxBytes: MaxBytesNormal}

func mustParse(t *testing.T, src string) *Document {
	t.Helper()
	d, err := Parse([]byte(src), normal)
	if err != nil {
		t.Fatalf("Parse(%q): %v", src, err)
	}
	return d
}

// TestRejected is the table of every rule: each input is refused with an
// *Error on the given line whose text contains want.
func TestRejected(t *testing.T) {
	tests := []struct {
		name string
		src  string
		line int
		want string
	}{
		// Encoding.
		{"utf16 le bom", "\xff\xfea\x00:\x00", 0, "UTF-16"},
		{"utf16 be bom", "\xfe\xff\x00a\x00:", 0, "UTF-16"},
		{"utf16 without bom", "a\x00:\x00 \x001\x00", 1, "NUL bytes"},
		{"utf32 le bom", "\xff\xfe\x00\x00a\x00\x00\x00", 0, "UTF-16"},
		{"utf32 be bom", "\x00\x00\xfe\xffa", 1, "NUL"},
		{"utf16 says how to resave", "\xff\xfea\x00", 0, "Set-Content -Encoding utf8"},
		{"nul on line 2", "a: 1\nb\x00: 2\n", 2, "NUL"},
		{"invalid utf8", "a: 1\nb: \xc3\x28\n", 2, "invalid UTF-8"},
		{"overlong utf8", "a: \xc0\xaf\n", 1, "invalid UTF-8"},
		{"surrogate utf8", "a: \xed\xa0\x80\n", 1, "invalid UTF-8"},
		{"tab indent", "a:\n\tb: 1\n", 2, "tab"},
		{"tab after value", "a: 1\t\n", 1, "tab"},
		{"tab in quotes", "a: \"x\ty\"\n", 1, "tab"},
		{"tab in comment", "a: 1 #\tx\n", 1, "tab"},
		{"lone cr", "a: 1\rb: 2\n", 1, "carriage return"},
		{"cr at end", "a: 1\r", 1, "carriage return"},
		{"nel", "a: x\u0085b: y\n", 1, "line or paragraph separator"},
		{"line separator", "a: x\u2028\n", 1, "line or paragraph separator"},
		{"paragraph separator", "# c\u2029\na: 1\n", 1, "line or paragraph separator"},
		{"escape char", "a: \x1b[31m\n", 1, "control character"},
		{"del", "a: x\x7f\n", 1, "control character"},
		{"c1 control", "a: x\u009b\n", 1, "control character"},
		{"bidi in value", "a: x\u202ey\n", 1, "text-direction"},
		{"bidi in comment", "a: 1 # \u2066x\n", 1, "text-direction"},
		{"bom inside", "a: 1\n\ufeffb: 2\n", 2, "byte order mark"},
		{"escaped control", "a: \"x\\u001by\"\n", 1, "control character"},
		{"escaped bidi", "a: \"\\u202e\"\n", 1, "text-direction"},
		{"escaped newline", "a: \"x\\ny\"\n", 1, "line break"},
		{"escaped tab", "a: \"x\\ty\"\n", 1, "line break or tab"},
		{"quoted folded empty line", "a: \"x\n\n  y\"\n", 1, "quoted value must fit on one line"},
		{"escaped control in key", "\"k\\x01\": 1\n", 1, "control character"},

		// Documents.
		{"empty", "", 0, "empty"},
		{"blank", "  \n\r\n\n", 0, "empty"},
		{"bom only", "\ufeff", 0, "empty"},
		{"only comments", "# one\n  # two\n", 0, "only comments"},
		{"only marker", "---\n", 0, "no content"},
		{"marker and comment", "# x\n---\n# y\n", 0, "no content"},
		{"only end marker", "...\n", 1, "invalid YAML"},
		{"second document", "a: 1\n---\nb: 2\n", 2, "second YAML document"},
		{"second empty document", "a: 1\n---\n", 2, "second YAML document"},
		{"second after end marker", "a: 1\n...\n---\n", 3, "second YAML document"},
		{"two explicit documents", "---\na: 1\n---\n", 3, "second YAML document"},
		{"syntax error in second", "a: 1\n---\n[\n", 3, "invalid YAML"},

		// Syntax errors of the library: scanner errors (1-based already)
		// and parser errors (0-based in the library, corrected here). A
		// parser error names the line where the construct it was reading
		// starts.
		{"scanner line 1 (no line from the library)", "a: b: c\n", 1, "mapping values are not allowed"},
		{"scanner line 2", "a: 1\nb: c: d\n", 2, "mapping values are not allowed"},
		{"scanner end of stream", "a: 1\nb: \"x\n", 2, "found unexpected end of stream"},
		{"scanner bad start", "a: 1\nb: @x\n", 2, "cannot start any token"},
		{"parser line 1 (no line from the library)", "[}\n", 1, "did not find expected node content"},
		{"parser bad flow list", "x1: y\nc: [}\n", 2, "did not find expected node content"},
		{"parser unclosed flow list", "x1: y\nc: [a\nd: e\n", 2, "did not find expected ',' or ']'"},
		{"parser error at the end of the input", "a: 1\nb: [\n", 2, "did not find expected node content"},
		{"parser bad flow mapping", "x1: y\nc: {a: b]\n", 2, "did not find expected ',' or '}'"},
		{"parser unclosed flow", "a: 1\nb: [x, y\n", 2, "did not find expected ',' or ']'"},
		{"parser sequence then mapping", "- a\nb: c\n", 2, "did not find expected '-' indicator"},
		{"parser bad indentation", "c:\n  b: c\n d: e\n", 3, "did not find expected key"},
		{"parser bad indentation line 4", "a: 1\nc:\n  b: c\n d: e\n", 4, "did not find expected key"},
		{"parser dash in flow", "a: 1\nb: [- x]\n", 2, "did not find expected node content"},
		{"parser stray colon", "a: 1\n: x\n", 2, "did not find expected key"},

		// Size.
		{"too large", "a: " + strings.Repeat("x", MaxBytesNormal) + "\n", 0, "limit is 262144 bytes"},

		// Anchors, aliases, merge keys, tags, directives.
		{"anchor", "a: &x 1\n", 1, "anchors"},
		{"anchor on mapping", "a: &x\n  b: 1\n", 1, "anchors"},
		{"anchor on key", "&k a: 1\n", 1, "anchors"},
		{"anchor on empty", "a: &x\nb: 1\n", 1, "anchors"},
		{"alias", "a: &x 1\nb: *x\n", 1, "anchors"},
		{"alias unknown", "b: *x\n", 0, "aliases (*) are not allowed"},
		{"merge key", "a: {x: 1}\nb:\n  <<: {y: 2}\n", 3, "merge keys"},
		{"merge in flow", "{<<: {a: 1}}\n", 1, "merge keys"},
		{"tag str", "a: !!str 1\n", 1, "explicit tags"},
		{"tag int", "a: !!int \"1\"\n", 1, "explicit tags"},
		{"tag local", "a: !foo x\n", 1, "explicit tags"},
		{"tag verbatim", "a: !<tag:x.com,2000:y> z\n", 1, "explicit tags"},
		{"tag non-specific", "a: ! x\n", 1, "explicit tags (!)"},
		{"tag non-specific quoted", "a: ! \"x\"\n", 1, "explicit tags (!)"},
		{"tag non-specific empty", "a: !\nb: 1\n", 1, "explicit tags (!)"},
		{"tag non-specific root", "! a\n", 1, "explicit tags (!)"},
		{"tag on key", "!!str a: 1\n", 1, "explicit tags"},
		{"tag non-specific on key", "! a: 1\n", 1, "explicit tags (!)"},
		{"tag on mapping", "a: !!map\n  b: 1\n", 1, "explicit tags"},
		{"tag on flow list", "a: !!seq [1]\n", 1, "explicit tags"},
		{"tag in flow", "[a, ! b]\n", 1, "explicit tags (!)"},
		{"tag on list item", "- ! a\n", 1, "explicit tags (!)"},
		{"tag binary", "a: !!binary aGk=\n", 1, "explicit tags"},
		{"tag directive", "%TAG !e! tag:e.com,2000:\n---\na: !e!x b\n", 3, "explicit tags"},
		{"tag directive unused", "%TAG !e! tag:e.com,2000:\n---\na: b\n", 1, "directives"},
		{"yaml directive", "%YAML 1.1\n---\na: b\n", 1, "directives"},
		{"yaml directive 1.2", "%YAML 1.2\n---\na: b\n", 0, "invalid YAML"},

		// Keys.
		{"duplicate", "a: 1\nb: 2\na: 3\n", 3, "duplicate key (first at line 1)"},
		{"duplicate quoted", "a: 1\n\"a\": 2\n", 2, "duplicate key"},
		{"duplicate single quoted", "'a': 1\na: 2\n", 2, "duplicate key"},
		{"duplicate nested", "x:\n  a: 1\n  a: 2\n", 3, "duplicate key"},
		{"duplicate in flow", "x: {a: 1, a: 2}\n", 1, "duplicate key"},
		{"duplicate in list item", "- {a: 1, b: 2, a: 3}\n", 1, "duplicate key"},
		{"duplicate empty values", "a:\na:\n", 2, "duplicate key"},
		{"null key", "~: 1\n", 1, "a key must be a name"},
		{"null key word", "null: 1\n", 1, "quote it"},
		{"empty key", ": 1\n", 1, "invalid YAML"},
		{"explicit empty key", "?\n: 1\n", 1, "key is missing"},
		{"int key", "1: a\n", 1, "quote it"},
		{"float key", "1.0: a\n", 1, "quote it"},
		{"bool key", "true: a\n", 1, "quote it"},
		{"date key", "2026-01-01: a\n", 1, "quote it"},
		{"list key", "[a, b]: c\n", 1, "a key must be a name, found a list"},
		{"mapping key", "{a: b}: c\n", 1, "a key must be a name, found a mapping"},
		{"complex key", "? [a]\n: b\n", 1, "found a list"},

		// Scalars.
		{"literal block", "a: |\n  x\n", 1, "block text"},
		{"folded block", "a: >-\n  x\n", 1, "block text"},
		{"literal block in list", "- |\n  x\n", 1, "block text"},
		{"plain on two lines", "a: one\n  two\n", 1, "fit on one line"},
		{"plain list item on two lines", "- one\n  two\n", 1, "fit on one line"},
		{"quoted on two lines", "a: 1\nb: \"x\n  y\"\n", 2, "quoted value must fit on one line"},
		{"single quoted on two lines", "a: 'x\n  y'\n", 1, "quoted value must fit on one line"},
		{"quoted escaped line break", "a: \"x\\\n  y\"\n", 1, "quoted value must fit on one line"},
		{"quoted crlf", "a: \"x\r\n  y\"\r\n", 1, "quoted value must fit on one line"},
		{"quoted key on two lines", "\"a\n  b\": 1\n", 2, "invalid YAML"}, // the library refuses implicit keys over lines
		{"explicit quoted key on two lines", "? \"a\n  b\"\n: 1\n", 1, "quoted value must fit on one line"},
		{"quoted in flow on two lines", "a: [\"x\n  y\"]\n", 1, "quoted value must fit on one line"},
		{"quoted percent on col 0", "a: \"x\n%y\"\n", 1, "quoted value must fit on one line"},
		{"quoted hides comments and keys", "version: 1\ndescription: \"Work laptop\n  # this looks like a comment\n  groups:\n    base: [firefox]\n  \"\ngroups:\n  base: [git]\n", 2, `key "description": a quoted value must fit on one line`},
		{"plain key continues", "a\n b: 1\n", 0, "invalid YAML"},

		// Limits.
		{"too deep", strings.Repeat("[", DefaultMaxDepth+2) + strings.Repeat("]", DefaultMaxDepth+2) + "\n", 1, "nested more than 32"},
		{"too deep block", deepBlock(DefaultMaxDepth + 1), 0, "nested more than 32"},
		{"library depth", strings.Repeat("[", 20000), 0, "invalid YAML"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := Parse([]byte(tc.src), normal)
			if err == nil {
				t.Fatalf("accepted; root %v", d.Root().Kind())
			}
			var e *Error
			if !errors.As(err, &e) || !errors.Is(err, ErrInvalid) {
				t.Fatalf("not an *Error: %T %v", err, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			if tc.line != 0 && e.Line != tc.line {
				t.Fatalf("error %q: line %d, want %d", err, e.Line, tc.line)
			}
			assertSafe(t, err.Error())
		})
	}
}

// deepBlock nests n block mappings.
func deepBlock(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(strings.Repeat(" ", i))
		b.WriteString("k:\n")
	}
	b.WriteString(strings.Repeat(" ", n) + "k: v\n")
	return b.String()
}

// assertSafe fails when s holds anything but printable ASCII and spaces.
func assertSafe(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r < 0x20 || r >= 0x7f {
			t.Fatalf("message has a non-ASCII or control character %q: %q", r, s)
		}
	}
}

func TestAccepted(t *testing.T) {
	tests := []struct{ name, src string }{
		{"mapping", "a: 1\n"},
		{"bom", "\ufeffa: 1\n"},
		{"crlf", "a:\r\n  b: [x, y]\r\n"},
		{"no final newline", "a: 1"},
		{"leading marker", "---\na: 1\n"},
		{"end marker", "a: 1\n...\n"},
		{"comments", "# head\na: 1 # line\n# foot\n"},
		{"flow on lines", "a: [x,\n  y]\n"},
		{"single quote escape", "a: 'it''s'\n"},
		{"quotes inside plain", "a: it's \"fine\"\n"},
		{"hash inside plain", "a: x#y\n"},
		{"hash inside quotes", "a: \"x # y\"\n"},
		{"bang inside plain", "a: hello! world\n"},
		{"ampersand inside plain", "a: R&D\n"},
		{"star inside plain", "a: x*y\n"},
		{"percent inside plain", "a: 100%\n"},
		{"flow list on lines", "a: [\"x\",\n  'y']\n"},
		{"empty values", "a:\nb: []\nc: {}\n"},
		{"explicit key", "? a\n: b\n"},
		{"explicit key without value at the end", "? A\n "},
		{"empty value at the end", "a:"},
		{"empty value after a comment at the end", "a: # c"},
		{"unicode", "a: café ☕\nb: \"日本\"\n"},
		{"top list", "- a\n- b\n"},
		{"top scalar", "hello\n"},
		{"merge quoted", "\"<<\": 1\n"},
		{"deep ok", strings.Repeat("[", DefaultMaxDepth+1) + strings.Repeat("]", DefaultMaxDepth+1) + "\n"},
		{"deep block ok", deepBlock(DefaultMaxDepth - 1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mustParse(t, tc.src)
		})
	}
}

func TestOptions(t *testing.T) {
	if _, err := Parse([]byte("a: 1\n"), Options{}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("MaxBytes 0: %v, want a non-input error", err)
	}
	src := []byte("a: 12345\n")
	if _, err := Parse(src, Options{MaxBytes: len(src)}); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	if _, err := Parse(src, Options{MaxBytes: len(src) - 1}); err == nil {
		t.Fatal("over the limit accepted")
	}
	pub := []byte("a: " + strings.Repeat("x", MaxBytesPublic) + "\n")
	if _, err := Parse(pub, Options{MaxBytes: MaxBytesPublic}); err == nil || !strings.Contains(err.Error(), "65536") {
		t.Fatalf("public limit: %v", err)
	}
	if _, err := Parse([]byte("[[[a]]]\n"), Options{MaxBytes: 100, MaxDepth: 2}); err == nil {
		t.Fatal("MaxDepth 2 accepted depth 3")
	}
	if _, err := Parse([]byte("[[a]]\n"), Options{MaxBytes: 100, MaxDepth: 2}); err != nil {
		t.Fatalf("MaxDepth 2: %v", err)
	}
	if _, err := Parse([]byte("[a, b, c]\n"), Options{MaxBytes: 100, MaxNodes: 3}); err == nil || !strings.Contains(err.Error(), "more than 3 values") {
		t.Fatalf("MaxNodes 3: %v", err)
	}
	if _, err := Parse([]byte("[a, b]\n"), Options{MaxBytes: 100, MaxNodes: 3}); err != nil {
		t.Fatalf("MaxNodes 3: %v", err)
	}
}

func TestInputNotRetained(t *testing.T) {
	src := []byte("a: xyz\n")
	d, err := Parse(src, normal)
	if err != nil {
		t.Fatal(err)
	}
	src[3] = 'Q'
	if s, _ := d.Root().Get("a").AsString(); s != "xyz" {
		t.Fatalf("value changed with the input: %q", s)
	}
}

func TestErrorQuoting(t *testing.T) {
	long := strings.Repeat("k", 300)
	_, err := Parse([]byte(long+": 1\n"+long+": 2\n"), normal)
	if err == nil {
		t.Fatal("accepted")
	}
	if len(err.Error()) > 200 || !strings.Contains(err.Error(), "(300 bytes)") {
		t.Fatalf("long key not shortened: %q", err)
	}
	_, err = Parse([]byte("\"é\\u00a0\": 1\n\"é\\u00a0\": 2\n"), normal)
	if err == nil || !strings.Contains(err.Error(), `"é\u00a0"`) {
		t.Fatalf("key not quoted: %v", err)
	}
	// A library message that repeats file text is sanitized.
	_, err = Parse([]byte("b: *café\n"), normal)
	if err == nil {
		t.Fatal("accepted")
	}
	assertSafe(t, err.Error())
}

func TestLibraryErrorParsing(t *testing.T) {
	e := libraryError(errors.New("yaml: line 7: did not find expected key\x1b[2J")).(*Error)
	if e.Line != 7 || e.Msg != `invalid YAML: did not find expected key\u001b[2J` {
		t.Fatalf("got %d %q", e.Line, e.Msg)
	}
	e = libraryError(errors.New("yaml: something é" + strings.Repeat("x", 500))).(*Error)
	// No line from the library means its first line.
	if e.Line != 1 || len(e.Msg) > 240 || !strings.HasSuffix(e.Msg, "...") {
		t.Fatalf("got %d %q", e.Line, e.Msg)
	}
	assertSafe(t, e.Msg)
	e = libraryError(errors.New("yaml: unknown anchor 'x\x1b' referenced")).(*Error)
	if e.Line != 0 || strings.Contains(e.Msg, "x") && strings.Contains(e.Msg, "\x1b") {
		t.Fatalf("got %d %q", e.Line, e.Msg)
	}
}
