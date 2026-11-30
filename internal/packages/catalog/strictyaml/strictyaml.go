// Package strictyaml reads hand-written, untrusted YAML files strictly: the
// catalog source files and the package file of envmgr's package support
// (phase 4 plan, sections 4.1, 4.3-4.5).
//
// Parse accepts one YAML document in UTF-8 (a UTF-8 BOM is allowed) no
// larger than the caller's limit, and refuses, each with an *Error naming
// the line (and key where there is one; a syntax error found by the library
// names the line where the construct it was reading starts):
//
//   - UTF-16 and UTF-32 (a BOM or NUL bytes), with how to re-save as UTF-8;
//     invalid UTF-8; tabs; a carriage return not followed by a line feed;
//     control characters, U+0085, U+2028, U+2029, bidi controls and a BOM
//     inside the file;
//   - an empty file, a file of only comments, a second document (also an
//     empty one after "---");
//   - anchors, aliases, merge keys ("<<"), explicit tags (also "!", "!!str"
//     and "%TAG"/"%YAML" directives), anywhere, keys included;
//   - duplicate keys at any level, and keys that are not strings (null,
//     numbers, true/false, dates, lists, mappings);
//   - block text (| and >) and values, quoted or not, keys included, that
//     continue on the next line: every key and value fits on one line, so
//     text inside quotes can never look like comments or keys to a reader;
//   - decoded values with a control character, a line separator or a bidi
//     control (as escapes in double quotes can write them);
//   - more nesting or more values than Options allows.
//
// The accessors of Node apply the type rules: AsString refuses an unquoted
// value that YAML reads as something other than a string (1.0, true, null,
// 2026-01-01: "quote it"); AsInt accepts only plain decimal digits in a
// range.
//
// Comments are found by this package's own scan, not by the library (which
// drops some, such as those in an empty flow collection or in a file of
// only comments): Document.Comments lists every one. The scan also accounts
// for every byte of the file outside comments and values, so a tag,
// anchor or directive that the library does not report is still refused.
//
// The package imports only the standard library and go.yaml.in/yaml/v3;
// callers never see a yaml.Node.
package strictyaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Size limits of section 4.1 for Options.MaxBytes.
const (
	MaxBytesNormal = 256 << 10 // hand-written files
	MaxBytesPublic = 64 << 10  // files that are published
)

// Defaults for the zero values of Options.MaxDepth and MaxNodes.
const (
	DefaultMaxDepth = 32
	DefaultMaxNodes = 50000
)

// Options limits what Parse accepts.
type Options struct {
	// MaxBytes is the largest accepted input, BOM included. It is required:
	// Parse refuses a value of 0 or less.
	MaxBytes int
	// MaxDepth is the deepest nesting of mappings and lists (the top-level
	// value is depth 0, a key or value inside it depth 1). 0 means
	// DefaultMaxDepth.
	MaxDepth int
	// MaxNodes is the most values (keys, values and list items) in the file.
	// 0 means DefaultMaxNodes.
	MaxNodes int
}

// Comment is one YAML comment: from its '#' to the end of its line.
type Comment struct {
	Line   int // 1-based line
	Offset int // byte offset of the '#' in the input
	End    int // byte offset just after the comment (before the line break)
}

// Document is a parsed file.
type Document struct {
	data       []byte // a copy of the input
	bom        int    // 3 when the input starts with a UTF-8 BOM, else 0
	lineStarts []int  // byte offset where each line starts (line 1 at bom)
	root       *Node
	comments   []Comment
}

// Root returns the top-level value. It is never nil.
func (d *Document) Root() *Node { return d.root }

// Comments returns every comment of the file in file order.
func (d *Document) Comments() []Comment { return append([]Comment(nil), d.comments...) }

// HasBOM reports whether the input starts with a UTF-8 BOM.
func (d *Document) HasBOM() bool { return d.bom > 0 }

// Lines returns the number of lines; a final line break does not start
// another line.
func (d *Document) Lines() int {
	n := len(d.lineStarts)
	if n > 1 && d.lineStarts[n-1] == len(d.data) {
		n--
	}
	return n
}

// LineRange returns the byte offsets of line in the input: start is where
// the line starts (after the BOM for line 1), end is just after its line
// break ("\n" or "\r\n"), or the end of the input on a last line without
// one. So input[:start] + input[end:] removes exactly that line.
func (d *Document) LineRange(line int) (start, end int, ok bool) {
	if line < 1 || line > d.Lines() {
		return 0, 0, false
	}
	start = d.lineStarts[line-1]
	end = len(d.data)
	if line < len(d.lineStarts) {
		end = d.lineStarts[line]
	}
	return start, end, true
}

// lineOf returns the 1-based line holding byte offset off.
func (d *Document) lineOf(off int) int {
	return sort.Search(len(d.lineStarts), func(i int) bool { return d.lineStarts[i] > off })
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

const resave = "save it as UTF-8: in PowerShell, (Get-Content <file>) | Set-Content -Encoding utf8 <file>; in an editor, choose the UTF-8 encoding when saving"

// Parse reads data as one strict YAML document (see the package comment).
// data is copied; offsets in the result refer to data as passed. Every error
// about the input is an *Error (errors.Is(err, ErrInvalid)).
func Parse(data []byte, opt Options) (*Document, error) {
	if opt.MaxBytes <= 0 {
		return nil, errors.New("strictyaml: Options.MaxBytes must be positive")
	}
	if opt.MaxDepth <= 0 {
		opt.MaxDepth = DefaultMaxDepth
	}
	if opt.MaxNodes <= 0 {
		opt.MaxNodes = DefaultMaxNodes
	}
	if len(data) > opt.MaxBytes {
		return nil, &Error{Msg: fmt.Sprintf("the file is %d bytes; the limit is %d bytes", len(data), opt.MaxBytes)}
	}
	if err := checkEncoding(data); err != nil {
		return nil, err
	}
	d := &Document{data: bytes.Clone(data)}
	if bytes.HasPrefix(d.data, utf8BOM) {
		d.bom = len(utf8BOM)
	}
	if err := checkCharacters(d.data, d.bom); err != nil {
		return nil, err
	}
	if blank(d.data[d.bom:]) {
		return nil, &Error{Msg: "the file is empty"}
	}
	runeOff, lineRune := d.index()

	first, second, err := decode(d.data[d.bom:])
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Line > d.Lines() {
			e.Line = d.Lines() // the library's end-of-input mark sits on a line of its own
		}
		return nil, err
	}
	if first == nil {
		return nil, &Error{Msg: "the file has no content, only comments or document markers"}
	}
	if second != nil {
		return nil, &Error{Line: second.Line, Msg: "a second YAML document starts here; a file holds exactly one (remove the \"---\" and what follows it)"}
	}
	if first.Kind != yaml.DocumentNode || len(first.Content) != 1 {
		return nil, internal(0, "the document has no single top-level value")
	}

	b := &builder{d: d, opt: opt, runeOff: runeOff, lineRune: lineRune}
	root, err := b.build(first.Content[0], 0, "")
	if err != nil {
		return nil, err
	}
	if err := b.scan(); err != nil {
		return nil, err
	}
	if err := b.finish(root); err != nil {
		return nil, err
	}
	if root.kind == Scalar && root.tag == tagNull && root.value == "" {
		return nil, &Error{Msg: "the file has no content, only comments or document markers"}
	}
	d.root = root
	return d, nil
}

// checkEncoding refuses UTF-16 and UTF-32: a UTF-16 BOM, or any NUL byte
// (which UTF-8 text never has).
func checkEncoding(data []byte) error {
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return &Error{Msg: "the file is UTF-16, not UTF-8; " + resave}
	}
	if i := bytes.IndexByte(data, 0); i >= 0 {
		line := bytes.Count(data[:i], []byte{'\n'}) + 1
		return &Error{Line: line, Msg: "the file contains NUL bytes: it looks like UTF-16 or UTF-32, not UTF-8; " + resave}
	}
	return nil
}

// checkCharacters refuses invalid UTF-8 and the characters this format does
// not allow anywhere, comments included. data[bom:] is the text.
func checkCharacters(data []byte, bom int) error {
	line := 1
	for i := bom; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			return &Error{Line: line, Msg: fmt.Sprintf("invalid UTF-8 (byte 0x%02x); %s", data[i], resave)}
		case r == '\n':
			line++
		case r == '\r':
			if i+1 >= len(data) || data[i+1] != '\n' {
				return &Error{Line: line, Msg: "a carriage return without a line feed; save the file with LF or CRLF line endings"}
			}
		case r == '\t':
			return &Error{Line: line, Msg: "a tab character; indent with spaces (tabs are not allowed anywhere in this file)"}
		default:
			if why := badRune(r); why != "" {
				return &Error{Line: line, Msg: fmt.Sprintf("%s (%s) is not allowed", why, strconv.QuoteRune(r))}
			}
		}
		i += size
	}
	return nil
}

// badRune says why r may not appear in the file or in a decoded value, ""
// when it may. Line feeds and tabs are handled by the callers.
func badRune(r rune) string {
	switch {
	case r == 0x85 || r == 0x2028 || r == 0x2029:
		return "a Unicode line or paragraph separator"
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		return "a control character"
	case r == 0xfeff:
		return "a byte order mark inside the text"
	case r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		return "an invisible text-direction character"
	}
	return ""
}

// badValue says why a decoded scalar may not be used, "" when it may.
func badValue(s string) (string, rune) {
	for _, r := range s {
		if r == '\n' || r == '\t' {
			return "a line break or tab", r
		}
		if why := badRune(r); why != "" {
			return why, r
		}
	}
	return "", 0
}

// blank reports whether b holds only spaces and line breaks.
func blank(b []byte) bool {
	for _, c := range b {
		if c != ' ' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// index fills d.lineStarts and returns, for mapping the library's
// positions (line, column in characters) to byte offsets: the byte offset
// of every character of the text plus one for its end, and the character
// index where each line starts.
func (d *Document) index() (runeOff []int, lineRune []int) {
	d.lineStarts = []int{d.bom}
	lineRune = []int{0}
	for i := d.bom; i < len(d.data); {
		_, size := utf8.DecodeRune(d.data[i:])
		runeOff = append(runeOff, i)
		if d.data[i] == '\n' {
			d.lineStarts = append(d.lineStarts, i+1)
			lineRune = append(lineRune, len(runeOff))
		}
		i += size
	}
	runeOff = append(runeOff, len(d.data))
	return runeOff, lineRune
}

// decode runs the library: the first document, and whether another follows.
// A panic in the library becomes an error.
func decode(text []byte) (first, second *yaml.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			first, second = nil, nil
			err = &Error{Msg: "invalid YAML: the parser failed on this file"}
		}
	}()
	dec := yaml.NewDecoder(bytes.NewReader(text))
	var a yaml.Node
	if e := dec.Decode(&a); e != nil {
		if errors.Is(e, io.EOF) {
			return nil, nil, nil
		}
		return nil, nil, libraryError(e)
	}
	var b yaml.Node
	switch e := dec.Decode(&b); {
	case e == nil:
		return &a, &b, nil
	case errors.Is(e, io.EOF):
		return &a, nil, nil
	default:
		return nil, nil, libraryError(e)
	}
}

// internal is an error for a state that the library's output should never
// produce; the file is refused rather than trusted.
func internal(line int, what string) error {
	return &Error{Line: line, Msg: "the file could not be checked (" + what + "); simplify this part"}
}

// span is the byte range of a non-empty scalar.
type span struct{ start, end int }

type builder struct {
	d        *Document
	opt      Options
	runeOff  []int
	lineRune []int
	count    int
	spans    []span
	closeAt  map[int]int // offset of '[' or '{' -> offset of its closing bracket
}

// offsetOf maps a library position to a byte offset in d.data.
func (b *builder) offsetOf(line, col int) (int, bool) {
	if line == len(b.lineRune)+1 && col == 1 {
		// The end of the input: the library moves its end-of-stream mark
		// to a line of its own when the last line has no line break, and
		// an empty value just before it is placed there.
		return len(b.d.data), true
	}
	if line < 1 || line > len(b.lineRune) || col < 1 {
		return 0, false
	}
	ri := b.lineRune[line-1] + col - 1
	if ri >= len(b.runeOff) {
		return 0, false
	}
	off := b.runeOff[ri]
	if line < len(b.d.lineStarts) && off >= b.d.lineStarts[line] {
		return 0, false
	}
	return off, true
}

func (b *builder) build(n *yaml.Node, depth int, key string) (*Node, error) {
	b.count++
	if b.count > b.opt.MaxNodes {
		return nil, &Error{Line: n.Line, Msg: fmt.Sprintf("the file has more than %d values", b.opt.MaxNodes)}
	}
	if depth > b.opt.MaxDepth {
		return nil, &Error{Line: n.Line, Key: key, Msg: fmt.Sprintf("nested more than %d levels deep", b.opt.MaxDepth)}
	}
	if n.Kind == yaml.AliasNode {
		return nil, &Error{Line: n.Line, Key: key, Msg: fmt.Sprintf("aliases (%s) are not allowed; write the value out", Quote("*"+n.Value))}
	}
	if n.Anchor != "" {
		return nil, &Error{Line: n.Line, Key: key, Msg: fmt.Sprintf("anchors (%s) are not allowed", Quote("&"+n.Anchor))}
	}
	if n.Style&yaml.TaggedStyle != 0 {
		return nil, &Error{Line: n.Line, Key: key, Msg: fmt.Sprintf("explicit tags (%s) are not allowed; remove the tag", Quote(n.Tag))}
	}
	if n.Tag == "!!merge" {
		return nil, &Error{Line: n.Line, Key: key, Msg: "merge keys (<<) are not allowed; write the keys out"}
	}
	off, ok := b.offsetOf(n.Line, n.Column)
	if !ok {
		return nil, internal(n.Line, "a position outside the file")
	}
	if off < len(b.d.data) {
		switch b.d.data[off] {
		case '!':
			return nil, &Error{Line: n.Line, Key: key, Msg: "explicit tags (!) are not allowed; remove the tag"}
		case '&':
			return nil, &Error{Line: n.Line, Key: key, Msg: "anchors (&) are not allowed"}
		case '*':
			return nil, &Error{Line: n.Line, Key: key, Msg: "aliases (*) are not allowed; write the value out"}
		}
	}
	line := n.Line
	if last := b.d.Lines(); line > last {
		line = last // an empty value at the end of the input
	}
	node := &Node{line: line, column: n.Column, off: off, end: off, key: key}
	switch n.Kind {
	case yaml.ScalarNode:
		return node, b.scalar(n, node)
	case yaml.MappingNode:
		return node, b.mapping(n, node, depth)
	case yaml.SequenceNode:
		node.kind = Sequence
		node.flow = n.Style&yaml.FlowStyle != 0
		if node.flow && b.d.data[off] != '[' {
			return nil, internal(n.Line, "a list that does not start with '['")
		}
		for _, c := range n.Content {
			it, err := b.build(c, depth+1, key)
			if err != nil {
				return nil, err
			}
			node.items = append(node.items, it)
		}
		return node, nil
	}
	return nil, internal(n.Line, "an unexpected kind of value")
}

func (b *builder) mapping(n *yaml.Node, node *Node, depth int) error {
	node.kind = Mapping
	node.flow = n.Style&yaml.FlowStyle != 0
	if node.flow && b.d.data[node.off] != '{' {
		return internal(n.Line, "a mapping that does not start with '{'")
	}
	if len(n.Content)%2 != 0 {
		return internal(n.Line, "a key without a value")
	}
	seen := make(map[string]*Node, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		k, err := b.build(n.Content[i], depth+1, node.key)
		if err != nil {
			return err
		}
		switch {
		case k.kind != Scalar:
			return &Error{Line: k.line, Key: node.key, Msg: fmt.Sprintf("a key must be a name, found %s", k.kind)}
		case k.tag == tagNull && !k.quoted && k.value == "":
			return &Error{Line: k.line, Key: node.key, Msg: "a key is missing before ':'"}
		case k.tag != tagStr:
			return &Error{Line: k.line, Key: node.key, Msg: fmt.Sprintf("a key must be a name, found %s; quote it", k.describe())}
		}
		k.key = k.value
		if prev, dup := seen[k.value]; dup {
			return &Error{Line: k.line, Key: k.value, Msg: fmt.Sprintf("duplicate key (first at line %d)", prev.line)}
		}
		seen[k.value] = k
		v, err := b.build(n.Content[i+1], depth+1, k.value)
		if err != nil {
			return err
		}
		node.pairs = append(node.pairs, Pair{Key: k, Value: v})
	}
	return nil
}

func (b *builder) scalar(n *yaml.Node, node *Node) error {
	node.kind = Scalar
	node.value = n.Value
	data, off := b.d.data, node.off
	switch {
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		return &Error{Line: n.Line, Key: node.key, Msg: "block text (| or >) is not supported; write the value on one line, in quotes if needed"}
	case n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		node.quoted = true
		node.tag = tagStr
		q := byte('"')
		if n.Style&yaml.SingleQuotedStyle != 0 {
			q = '\''
		}
		if off >= len(data) || data[off] != q {
			return internal(n.Line, "a quoted value that does not start with a quote")
		}
		end, ok := quotedEnd(data, off, q)
		if !ok {
			return internal(n.Line, "a quoted value without its closing quote")
		}
		if bytes.IndexByte(data[off:end], '\n') >= 0 {
			// A quoted value over several lines can hold text that looks
			// like comments or keys to a reader.
			return &Error{Line: n.Line, Key: node.key, Msg: "a quoted value must fit on one line; close the quote on the line where it opens"}
		}
		node.end = end
		b.spans = append(b.spans, span{off, end})
	default:
		node.tag = n.Tag
		if n.Value != "" {
			end := off + len(n.Value)
			if end > len(data) || string(data[off:end]) != n.Value {
				return &Error{Line: n.Line, Key: node.key, Msg: "an unquoted value must fit on one line; join the lines, or put the value in quotes"}
			}
			node.end = end
			b.spans = append(b.spans, span{off, end})
		}
	}
	if why, r := badValue(n.Value); why != "" {
		return &Error{Line: n.Line, Key: node.key, Msg: fmt.Sprintf("the value contains %s (%s); remove it", why, strconv.QuoteRune(r))}
	}
	return nil
}

// quotedEnd returns the offset just after the closing quote of the quoted
// scalar starting at data[off] == q. In double quotes a backslash escapes
// the next byte; in single quotes a doubled quote is a quote.
func quotedEnd(data []byte, off int, q byte) (int, bool) {
	for i := off + 1; i < len(data); i++ {
		c := data[i]
		if q == '"' && c == '\\' {
			i++
			continue
		}
		if c == q {
			if q == '\'' && i+1 < len(data) && data[i+1] == '\'' {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return 0, false
}

// scan walks every byte of the text outside the values found by build.
// What remains must be YAML structure (spaces, line breaks, "-", ":", "?",
// ",", brackets, the "---" and "..." markers) or a comment; a '#' there
// always starts a comment, so a comment is never missed. A '!', '&', '*',
// '%', '|' or '>' there is a tag, anchor, alias, directive or block text
// that the library did not report as such. It also pairs flow brackets.
func (b *builder) scan() error {
	data := b.d.data
	sort.Slice(b.spans, func(i, j int) bool { return b.spans[i].start < b.spans[j].start })
	b.closeAt = make(map[int]int)
	var stack []int
	k := 0
	for i := b.d.bom; i < len(data); {
		if k < len(b.spans) && b.spans[k].start < i {
			return internal(b.d.lineOf(i), "overlapping values")
		}
		if k < len(b.spans) && b.spans[k].start == i {
			i = b.spans[k].end
			k++
			continue
		}
		line := b.d.lineOf(i)
		switch c := data[i]; c {
		case '#':
			end := i
			for end < len(data) && data[end] != '\n' && data[end] != '\r' {
				end++
			}
			if k < len(b.spans) && b.spans[k].start < end {
				return internal(line, "a value inside a comment")
			}
			b.d.comments = append(b.d.comments, Comment{Line: line, Offset: i, End: end})
			i = end
			continue
		case ' ', '\n', '\r', '-', ':', '?', ',', '.':
		case '[', '{':
			stack = append(stack, i)
		case ']', '}':
			if len(stack) == 0 {
				return internal(line, "an unmatched bracket")
			}
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if (data[open] == '[') != (c == ']') {
				return internal(line, "mismatched brackets")
			}
			b.closeAt[open] = i
		case '!':
			return &Error{Line: line, Msg: "explicit tags (!) are not allowed; remove the tag"}
		case '&':
			return &Error{Line: line, Msg: "anchors (&) are not allowed"}
		case '*':
			return &Error{Line: line, Msg: "aliases (*) are not allowed; write the value out"}
		case '%':
			return &Error{Line: line, Msg: "directives (%YAML, %TAG) are not allowed"}
		case '|', '>':
			return &Error{Line: line, Msg: "block text (| or >) is not supported; write the value on one line, in quotes if needed"}
		default:
			return internal(line, fmt.Sprintf("unexpected character %s", strconv.QuoteRune(rune(c))))
		}
		i++
	}
	if k != len(b.spans) || len(stack) != 0 {
		return internal(0, "unpaired values or brackets")
	}
	return nil
}

// finish sets the end of every collection (a flow one ends at its closing
// bracket, a block one with its last child) and every end line.
func (b *builder) finish(n *Node) error {
	children := n.items
	if n.kind == Mapping {
		children = make([]*Node, 0, 2*len(n.pairs))
		for _, p := range n.pairs {
			children = append(children, p.Key, p.Value)
		}
	}
	for _, c := range children {
		if err := b.finish(c); err != nil {
			return err
		}
		if !n.flow && c.end > n.end {
			n.end = c.end
		}
	}
	if n.flow {
		c, ok := b.closeAt[n.off]
		if !ok {
			return internal(n.line, "a bracket without its closing bracket")
		}
		n.end = c + 1
	}
	n.endLine = n.line
	if n.end > n.off {
		n.endLine = b.d.lineOf(n.end - 1)
	}
	return nil
}
