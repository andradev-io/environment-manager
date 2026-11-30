package strictyaml

// These tests pin behaviours of go.yaml.in/yaml/v3 (v3.0.6) that this
// package relies on or works around. An upgrade that changes one of them
// fails here; read the comment on the test before changing the code.

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func libDecode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader([]byte(src))).Decode(&n); err != nil {
		t.Fatalf("library Decode(%q): %v", src, err)
	}
	return &n
}

// child walks Content indexes from a document node.
func child(n *yaml.Node, path ...int) *yaml.Node {
	for _, i := range path {
		n = n.Content[i]
	}
	return n
}

// The library does not report duplicate keys when decoding into a Node, so
// build checks them.
func TestLibraryKeepsDuplicateKeys(t *testing.T) {
	m := child(libDecode(t, "a: 1\na: 2\n"), 0)
	if len(m.Content) != 4 {
		t.Fatalf("content %d", len(m.Content))
	}
}

// Positions: 1-based line and column, the column counted in characters,
// and a node with properties starts at its first property. build maps
// columns to bytes per character and looks for '!', '&' and '*' at a
// node's start.
func TestLibraryPositions(t *testing.T) {
	v := child(libDecode(t, "é: x\n"), 0, 1)
	if v.Line != 1 || v.Column != 4 {
		t.Fatalf("é value at %d:%d", v.Line, v.Column)
	}
	v = child(libDecode(t, "a: ! x\n"), 0, 1)
	if v.Column != 4 || v.Value != "x" {
		t.Fatalf("tagged value at %d %q", v.Column, v.Value)
	}
	v = child(libDecode(t, "a:\r\n  b: 1\r\n"), 0, 1, 0)
	if v.Line != 2 || v.Column != 3 {
		t.Fatalf("crlf at %d:%d", v.Line, v.Column)
	}
	// The non-specific tag "!" leaves no trace in the node but its position.
	v = child(libDecode(t, "! a\n"), 0)
	if v.Tag != "!!str" || v.Style != 0 || v.Column != 1 {
		t.Fatalf("! a: tag %q style %v col %d", v.Tag, v.Style, v.Column)
	}
	v = child(libDecode(t, "a: !\n"), 0, 1)
	if v.Tag != "!!null" || v.Style != 0 || v.Column != 4 {
		t.Fatalf("a: !: tag %q style %v col %d", v.Tag, v.Style, v.Column)
	}
}

// Tags, anchors, aliases and merge keys as build sees them.
func TestLibraryPropertiesAndTags(t *testing.T) {
	if v := child(libDecode(t, "a: !!str 1\n"), 0, 1); v.Style&yaml.TaggedStyle == 0 || v.Tag != "!!str" {
		t.Fatalf("!!str: %v %q", v.Style, v.Tag)
	}
	if v := child(libDecode(t, "!foo a: 1\n"), 0, 0); v.Style&yaml.TaggedStyle == 0 {
		t.Fatal("tag on a key is not TaggedStyle")
	}
	if v := child(libDecode(t, "a: &x 1\nb: *x\n"), 0); v.Content[1].Anchor != "x" || v.Content[3].Kind != yaml.AliasNode {
		t.Fatal("anchor or alias not reported")
	}
	if v := child(libDecode(t, "<<: {}\n"), 0, 0); v.Tag != "!!merge" {
		t.Fatalf("merge tag %q", v.Tag)
	}
	if v := child(libDecode(t, "\"<<\": {}\n"), 0, 0); v.Tag != "!!str" {
		t.Fatalf("quoted merge tag %q", v.Tag)
	}
	// A %TAG directive is not in the node tree (scan refuses its '%').
	d := libDecode(t, "%TAG !e! tag:e.com,2000:\n---\na: b\n")
	if d.Line != 1 || d.Column != 1 || child(d, 0, 1).Style&yaml.TaggedStyle != 0 {
		t.Fatal("directive document")
	}
	// The library refuses %YAML 1.2 itself.
	var n yaml.Node
	if err := yaml.Unmarshal([]byte("%YAML 1.2\n---\na: b\n"), &n); err == nil {
		t.Fatal("%YAML 1.2 accepted")
	}
}

// The resolved tags of plain scalars that AsString and AsInt rely on.
func TestLibraryResolution(t *testing.T) {
	want := map[string]string{
		"x": "!!str", "yes": "!!str", "no": "!!str", "on": "!!str", "1.0.0": "!!str", "v1": "!!str",
		"1.0": "!!float", "24.04": "!!float", ".inf": "!!float", "1e3": "!!float",
		"1": "!!int", "-5": "!!int", "+5": "!!int", "007": "!!int", "0x10": "!!int", "0o10": "!!int", "0b10": "!!int", "1_000": "!!int",
		"9223372036854775808": "!!int",
		"true":                "!!bool", "False": "!!bool",
		"null": "!!null", "~": "!!null", "": "!!null",
		"2026-01-01": "!!timestamp",
	}
	for in, tag := range want {
		v := child(libDecode(t, "v: "+in+"\n"), 0, 1)
		if v.Tag != tag || v.Value != in {
			t.Errorf("%q: tag %q value %q, want %q", in, v.Tag, v.Value, tag)
		}
	}
	if v := child(libDecode(t, "v: \"1.0\"\n"), 0, 1); v.Tag != "!!str" || v.Style != yaml.DoubleQuotedStyle {
		t.Errorf("quoted: %q %v", v.Tag, v.Style)
	}
	if v := child(libDecode(t, "v: '1.0'\n"), 0, 1); v.Tag != "!!str" || v.Style != yaml.SingleQuotedStyle {
		t.Errorf("single quoted: %q %v", v.Tag, v.Style)
	}
	if v := child(libDecode(t, "v: [a]\n"), 0, 1); v.Style != yaml.FlowStyle {
		t.Errorf("flow: %v", v.Style)
	}
	if v := child(libDecode(t, "v: |\n  x\n"), 0, 1); v.Style != yaml.LiteralStyle {
		t.Errorf("literal: %v", v.Style)
	}
}

// Documents: an empty or comment-only input gives io.EOF, a second document
// (even an empty one after "---") decodes on a second call.
func TestLibraryDocuments(t *testing.T) {
	for _, src := range []string{"", "# a\n# b\n", "   \n"} {
		var n yaml.Node
		if err := yaml.NewDecoder(strings.NewReader(src)).Decode(&n); !errors.Is(err, io.EOF) {
			t.Errorf("%q: %v", src, err)
		}
	}
	dec := yaml.NewDecoder(strings.NewReader("a: 1\n---\n"))
	var a, b yaml.Node
	if err := dec.Decode(&a); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&b); err != nil || b.Line != 2 {
		t.Fatalf("second document: %v line %d", err, b.Line)
	}
}

// The library drops some comments (in an empty flow collection, in a file
// of only comments), so Document.Comments comes from scan, not from the
// library. If this starts failing, the library got better; scan stays.
func TestLibraryDropsComments(t *testing.T) {
	v := child(libDecode(t, "a: [\n  # c\n]\n"), 0, 1)
	if v.HeadComment != "" || v.LineComment != "" || v.FootComment != "" {
		t.Fatal("comment in an empty flow list is now reported")
	}
	if d := mustParse(t, "a: [\n  # c\n]\n"); len(d.Comments()) != 1 {
		t.Fatal("scan missed it")
	}
}

// The library treats U+0085, U+2028 and U+2029 as line breaks (so line
// numbers would disagree with an editor's); checkCharacters refuses them.
func TestLibraryUnicodeLineBreaks(t *testing.T) {
	for _, br := range []string{"\u0085", "\u2028", "\u2029"} {
		m := child(libDecode(t, "a: x"+br+"b: y\n"), 0)
		if len(m.Content) != 4 || m.Content[2].Line != 2 {
			t.Errorf("%q is not a line break for the library", br)
		}
	}
}

// The library caps nesting at 10000 levels itself, so build's recursion over
// its tree is bounded before build's own MaxDepth check.
func TestLibraryDepthCap(t *testing.T) {
	var n yaml.Node
	err := yaml.Unmarshal([]byte(strings.Repeat("[", 10001)), &n)
	if err == nil || !strings.Contains(err.Error(), "exceeded max depth of 10000") {
		t.Fatalf("got %v", err)
	}
}

// Line numbers in the library's errors: scanner errors are 1-based, parser
// errors 0-based (one line early), and either leaves the line out on the
// first line. libraryError corrects parser errors by their message
// (parserProblems); if this fails, revisit that list.
func TestLibraryErrorLines(t *testing.T) {
	tests := []struct{ src, want string }{
		// scanner (line 2, reported 2)
		{"a: 1\nb: c: d\n", "yaml: line 2: mapping values are not allowed in this context"},
		{"a: 1\nb: \"x\n", "yaml: line 2: found unexpected end of stream"},
		// parser (line 2, reported 1)
		{"x1: y\nc: [a\nd: e\n", "yaml: line 1: did not find expected ',' or ']'"},
		{"x1: y\nc: {a: b]\n", "yaml: line 1: did not find expected ',' or '}'"},
		{"- a\nb: c\n", "yaml: line 1: did not find expected '-' indicator"},
		{"x1: y\nc: [}\n", "yaml: line 1: did not find expected node content"},
		// parser (line 3, reported 2)
		{"c:\n  b: c\n d: e\n", "yaml: line 2: did not find expected key"},
		// first line: no line at all
		{"a: b: c\n", "yaml: mapping values are not allowed in this context"},
		{"[}\n", "yaml: did not find expected node content"},
	}
	for _, tc := range tests {
		var n yaml.Node
		err := yaml.Unmarshal([]byte(tc.src), &n)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%q: got %v, want %s", tc.src, err, tc.want)
		}
	}
}
