package strictyaml

import (
	"fmt"
	"regexp"
	"strconv"
)

// Kind is what a node holds.
type Kind int

// The node kinds. A null (an empty value, "null" or "~" unquoted) is a
// Scalar for which IsNull is true.
const (
	Scalar Kind = iota + 1
	Mapping
	Sequence
)

// String returns a phrase for messages: "a value", "a mapping", "a list".
func (k Kind) String() string {
	switch k {
	case Scalar:
		return "a value"
	case Mapping:
		return "a mapping"
	case Sequence:
		return "a list"
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// The resolved tags of plain scalars (YAML core schema, as the library
// resolves them).
const (
	tagStr       = "!!str"
	tagNull      = "!!null"
	tagBool      = "!!bool"
	tagInt       = "!!int"
	tagFloat     = "!!float"
	tagTimestamp = "!!timestamp"
)

// Node is one value of a parsed document. It is read-only; its accessors
// return copies.
type Node struct {
	kind   Kind
	tag    string // resolved tag of a scalar: tagStr, tagInt, ...
	value  string // decoded text of a scalar
	quoted bool   // single- or double-quoted scalar
	flow   bool   // flow mapping or sequence ({...} or [...])

	line, column int
	off, end     int // byte offsets in the input (BOM included)
	endLine      int

	key   string // the key this node is, or sits under; "" at the top
	pairs []Pair
	items []*Node
}

// Pair is one entry of a mapping. Key is a string scalar.
type Pair struct {
	Key   *Node
	Value *Node
}

// Kind returns what the node holds.
func (n *Node) Kind() Kind { return n.kind }

// Line returns the 1-based line where the node starts.
func (n *Node) Line() int { return n.line }

// Column returns the 1-based column (in characters) where the node starts.
func (n *Node) Column() int { return n.column }

// EndLine returns the line where the node ends: Line for a one-line node.
func (n *Node) EndLine() int { return n.endLine }

// Offset returns the byte offset in the input where the node starts.
func (n *Node) Offset() int { return n.off }

// End returns the byte offset in the input just after the node: after the
// closing quote or bracket, after the last character of a plain value,
// after the last child of a block mapping or list. It equals Offset for an
// empty value.
func (n *Node) End() int { return n.end }

// Key returns the mapping key this node is, or the key whose value it is or
// sits in (for list items, the list's key); "" for the top level.
func (n *Node) Key() string { return n.key }

// Flow reports whether a mapping or list is written in flow form ({...} or
// [...]).
func (n *Node) Flow() bool { return n.flow }

// Quoted reports whether a scalar is single- or double-quoted.
func (n *Node) Quoted() bool { return n.quoted }

// IsNull reports whether the node is a null: an empty value, or null or ~
// unquoted.
func (n *Node) IsNull() bool { return n.kind == Scalar && n.tag == tagNull }

// Raw returns a scalar's decoded text whatever its type ("1.0" for an
// unquoted 1.0), "" for a mapping or list. It is file text: quote it.
func (n *Node) Raw() string {
	if n.kind != Scalar {
		return ""
	}
	return n.value
}

// Pairs returns a mapping's entries in file order, nil for other kinds.
func (n *Node) Pairs() []Pair {
	if n.kind != Mapping {
		return nil
	}
	return append([]Pair(nil), n.pairs...)
}

// Items returns a list's items in file order, nil for other kinds.
func (n *Node) Items() []*Node {
	if n.kind != Sequence {
		return nil
	}
	return append([]*Node(nil), n.items...)
}

// Get returns the value of key in a mapping, nil when the key is absent or
// the node is not a mapping. Keys are unique, so there is at most one.
func (n *Node) Get(key string) *Node {
	if p, ok := n.Lookup(key); ok {
		return p.Value
	}
	return nil
}

// Lookup returns the entry of key in a mapping.
func (n *Node) Lookup(key string) (Pair, bool) {
	if n.kind != Mapping {
		return Pair{}, false
	}
	for _, p := range n.pairs {
		if p.Key.value == key {
			return p, true
		}
	}
	return Pair{}, false
}

// Errorf returns an *Error at the node's line and key. File text in args
// must be passed through Quote.
func (n *Node) Errorf(format string, args ...any) error {
	return &Error{Line: n.line, Key: n.key, Msg: fmt.Sprintf(format, args...)}
}

// describe names what the node is, for "expected X, found Y" messages.
func (n *Node) describe() string {
	if n.kind != Scalar {
		return n.kind.String()
	}
	if n.quoted {
		return "the text " + Quote(n.value)
	}
	switch n.tag {
	case tagNull:
		if n.value == "" {
			return "no value"
		}
		return "null (" + Quote(n.value) + " unquoted)"
	case tagBool:
		return "true/false (" + Quote(n.value) + " unquoted)"
	case tagInt, tagFloat:
		return "a number (" + Quote(n.value) + " unquoted)"
	case tagTimestamp:
		return "a date (" + Quote(n.value) + " unquoted)"
	}
	return Quote(n.value)
}

// AsMapping returns a mapping's entries, or an error naming what was found.
func (n *Node) AsMapping() ([]Pair, error) {
	if n.kind != Mapping {
		return nil, n.Errorf("expected a mapping (key: value), found %s", n.describe())
	}
	return n.Pairs(), nil
}

// AsSequence returns a list's items, or an error naming what was found.
func (n *Node) AsSequence() ([]*Node, error) {
	if n.kind != Sequence {
		return nil, n.Errorf("expected a list ([a, b] or lines starting with \"- \"), found %s", n.describe())
	}
	return n.Items(), nil
}

// AsString returns a scalar's text when it is a YAML string: quoted, or
// unquoted and not read as a number, true/false, null or a date. Anything
// else is an error; for an unquoted value of another type the error says
// to quote it.
func (n *Node) AsString() (string, error) {
	if n.kind != Scalar {
		return "", n.Errorf("expected text, found %s", n.describe())
	}
	if n.tag == tagStr {
		return n.value, nil
	}
	if n.tag == tagNull && n.value == "" {
		return "", n.Errorf("a value is required here")
	}
	return "", n.Errorf("expected text, found %s; quote it", n.describe())
}

// AsStrings returns the texts of a list whose items are all strings
// (AsString). An empty list gives an empty, non-nil slice.
func (n *Node) AsStrings() ([]string, error) {
	items, err := n.AsSequence()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, err := it.AsString()
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

var decimalRe = regexp.MustCompile(`^(0|-?[1-9][0-9]{0,18})$`)

// AsInt returns an unquoted whole number written in plain decimal digits
// (an optional '-', no '+', no leading zero, no '_', no 0x, 0o or 0b, no
// exponent) that lies in [lo, hi]. Anything else is an error.
func (n *Node) AsInt(lo, hi int64) (int64, error) {
	if n.kind != Scalar {
		return 0, n.Errorf("expected a whole number, found %s", n.describe())
	}
	if n.quoted {
		return 0, n.Errorf("expected a whole number, found the text %s; write it without quotes", Quote(n.value))
	}
	if n.tag == tagNull && n.value == "" {
		return 0, n.Errorf("a whole number is required here")
	}
	if n.tag != tagInt || !decimalRe.MatchString(n.value) {
		return 0, n.Errorf("expected a whole number in decimal digits (no '+', leading zero, '_', 0x or exponent), found %s", Quote(n.value))
	}
	v, err := strconv.ParseInt(n.value, 10, 64)
	if err != nil || v < lo || v > hi {
		return 0, n.Errorf("the number %s is out of range: it must be from %d to %d", Quote(n.value), lo, hi)
	}
	return v, nil
}

// CheckKeys returns an UnknownKey error for the first key of a mapping (in
// file order) that is not in known, or an error when the node is not a
// mapping.
func (n *Node) CheckKeys(known ...string) error {
	pairs, err := n.AsMapping()
	if err != nil {
		return err
	}
	for _, p := range pairs {
		found := false
		for _, k := range known {
			if p.Key.value == k {
				found = true
				break
			}
		}
		if !found {
			return UnknownKey(p.Key, known)
		}
	}
	return nil
}
