package strictyaml

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

var fuzzSeeds = []string{
	"a: 1\n",
	"\ufeffversion: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base: [git, ripgrep]\n",
	"version: 1\nprefer:\n  linux: [native, nix]\ngroups:\n  dev:\n    - go\n    - docker: {os: [linux, darwin]}\n",
	"schema: 1\nname: bat\nsources:\n  apt: {id: bat, binaries: [batcat]}\n  scoop: {id: bat, bucket: main}\nmanual:\n  - when: {distro: [example]}\n    note: See the page.\n",
	"# c\n---\n# d\na: [x, # e\n  y] # f\n...\n# g\n",
	"a: \"x\\\"y\"\nb: 'it''s'\nc: \"m\n  n\"\n",
	"a: [\n # c\n]\nb: {\n}\n",
	"? a\n: b\n",
	"a: ! b\n",
	"a: &x 1\nb: *x\n",
	"a: |\n  x\n",
	"%TAG !e! tag:e.com,2000:\n---\na: b\n",
	"a:\r\n  - b\r\n",
	"- - - a\n",
	"{a: {b: [c, {d: e}]}}\n",
}

func FuzzParse(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := Parse(data, Options{MaxBytes: 4096})
		if err != nil {
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("error is %T", err)
			}
			for _, r := range err.Error() {
				if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || badRune(r) != "" {
					t.Fatalf("unsafe character %q in error %q", r, err)
				}
			}
			return
		}
		checkInvariants(t, data, d)
	})
}

// checkInvariants checks what every accepted document must satisfy.
func checkInvariants(t *testing.T, data []byte, d *Document) {
	t.Helper()
	if d.Root() == nil {
		t.Fatal("nil root")
	}
	if !bytes.Contains(data, []byte("#")) && len(d.Comments()) != 0 {
		t.Fatal("comments without '#'")
	}
	var spans [][2]int
	var walk func(n *Node, depth int)
	walk = func(n *Node, depth int) {
		if depth > DefaultMaxDepth {
			t.Fatal("too deep")
		}
		if n.Offset() < 0 || n.Offset() > n.End() || n.End() > len(data) || n.Line() > n.EndLine() || n.Line() < 1 {
			t.Fatalf("bad range %d-%d lines %d-%d", n.Offset(), n.End(), n.Line(), n.EndLine())
		}
		switch n.Kind() {
		case Scalar:
			if why, _ := badValue(n.Raw()); why != "" {
				t.Fatalf("value with %s: %q", why, n.Raw())
			}
			src := string(data[n.Offset():n.End()])
			if n.Quoted() {
				if len(src) < 2 || src[0] != src[len(src)-1] || (src[0] != '"' && src[0] != '\'') || strings.ContainsAny(src, "\r\n") || n.EndLine() != n.Line() {
					t.Fatalf("quoted span %q", src)
				}
			} else if src != n.Raw() || strings.ContainsAny(src, "\r\n") {
				t.Fatalf("plain span %q value %q", src, n.Raw())
			}
			if n.End() > n.Offset() {
				spans = append(spans, [2]int{n.Offset(), n.End()})
			}
		case Mapping:
			seen := map[string]bool{}
			for _, p := range n.Pairs() {
				k, err := p.Key.AsString()
				if err != nil || seen[k] || p.Key.Kind() != Scalar {
					t.Fatalf("bad key %q: %v", k, err)
				}
				seen[k] = true
				walk(p.Key, depth+1)
				walk(p.Value, depth+1)
			}
		case Sequence:
			for _, it := range n.Items() {
				walk(it, depth+1)
			}
		default:
			t.Fatalf("kind %v", n.Kind())
		}
	}
	walk(d.Root(), 0)
	for _, c := range d.Comments() {
		if data[c.Offset] != '#' || c.End < c.Offset || bytes.ContainsAny(data[c.Offset:c.End], "\r\n") {
			t.Fatalf("bad comment %d-%d", c.Offset, c.End)
		}
		for _, s := range spans {
			if c.Offset < s[1] && s[0] < c.End {
				t.Fatalf("comment %d-%d overlaps a value %v", c.Offset, c.End, s)
			}
		}
	}

	// The library sees no property and no comment that scan missed.
	var lib yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&lib); err != nil {
		t.Fatalf("library refuses an accepted file: %v", err)
	}
	libComments := false
	var libWalk func(n *yaml.Node)
	libWalk = func(n *yaml.Node) {
		if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 {
			t.Fatal("library sees a property")
		}
		if n.HeadComment != "" || n.LineComment != "" || n.FootComment != "" {
			libComments = true
		}
		for _, c := range n.Content {
			libWalk(c)
		}
	}
	libWalk(&lib)
	if libComments && len(d.Comments()) == 0 {
		t.Fatal("the library found a comment that scan missed")
	}

	// Blanking every comment changes no value and leaves no comment.
	if len(d.Comments()) > 0 {
		clean := bytes.Clone(data)
		for _, c := range d.Comments() {
			for i := c.Offset; i < c.End; i++ {
				clean[i] = ' '
			}
		}
		d2, err := Parse(clean, Options{MaxBytes: 4096})
		if err != nil {
			t.Fatalf("without comments: %v", err)
		}
		if len(d2.Comments()) != 0 || dump(d.Root()) != dump(d2.Root()) {
			t.Fatalf("without comments the document changed:\n%s\n%s", dump(d.Root()), dump(d2.Root()))
		}
	}
}

// dump renders a tree for comparisons.
func dump(n *Node) string {
	var b strings.Builder
	var w func(n *Node)
	w = func(n *Node) {
		switch n.Kind() {
		case Scalar:
			b.WriteString(Quote(n.Raw()))
			if n.Quoted() {
				b.WriteString("q")
			}
			b.WriteString(n.tag)
		case Mapping:
			b.WriteString("{")
			for _, p := range n.Pairs() {
				w(p.Key)
				b.WriteString(":")
				w(p.Value)
				b.WriteString(",")
			}
			b.WriteString("}")
		case Sequence:
			b.WriteString("[")
			for _, it := range n.Items() {
				w(it)
				b.WriteString(",")
			}
			b.WriteString("]")
		}
	}
	w(n)
	return b.String()
}

func TestSeedsInvariants(t *testing.T) {
	for _, s := range fuzzSeeds {
		if d, err := Parse([]byte(s), Options{MaxBytes: 4096}); err == nil {
			checkInvariants(t, []byte(s), d)
		}
	}
}

// TestHostile feeds inputs at the size limit that stress the parser; each
// must finish quickly, without a panic, accepted or refused as listed.
func TestHostile(t *testing.T) {
	max := MaxBytesNormal
	fit := func(prefix, unit, suffix string) string {
		n := (max - len(prefix) - len(suffix)) / len(unit)
		return prefix + strings.Repeat(unit, n) + suffix
	}
	tests := []struct {
		name string
		src  string
		ok   bool
	}{
		{"deep flow lists", fit("", "[", ""), false},
		{"deep flow mappings", fit("a: ", "{", ""), false},
		{"deep block lists on one line", fit("", "- ", "a\n"), false},
		{"deep closed flow lists", strings.Repeat("[", 9000) + strings.Repeat("]", 9000), false},
		{"huge flow list", fit("[", "a,", "a]\n"), false},
		{"huge flow mapping", fit("{", "a: b, ", "}\n"), false},
		{"long plain line", fit("a: ", "x", "\n"), true},
		{"long quoted line", fit("a: \"", "x", "\"\n"), true},
		{"long escapes", fit("a: \"", "\\\\", "\"\n"), true},
		{"long comment", fit("a: 1 #", "x", "\n"), true},
		{"many comment lines", fit("a: 1\n", "#\n", ""), true},
		{"many blank lines", fit("a: 1", "\n", ""), true},
		{"long key", fit("", "k", ": 1\n"), false}, // the library limits implicit keys to 1024 characters
		{"many keys", manyKeys(5000), true},
		{"alias bomb", "a: &a [x, x, x, x, x, x, x, x, x]\nb: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a]\nc: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b]\nd: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c]\ne: [*d, *d, *d, *d, *d, *d, *d, *d, *d]\n", false},
		{"many aliases", fit("a: &a x\nb: [", "*a, ", "*a]\n"), false},
		{"unclosed quote", fit("a: \"", "x", ""), false},
		{"many simple key candidates", fit("", "a ", ": b\n"), false},
		{"deep block mappings", deepBlock(600), false},
		{"many lines of nested lists", strings.Repeat("- [[[[[[[[[[a]]]]]]]]]]\n", 3000), true},
		{"too many values", fit("", "- [[[[[[[[[[a]]]]]]]]]]\n", ""), false},
		{"wide unicode", fit("a: ", "日", "\n"), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.src) > max {
				t.Fatalf("input is %d bytes", len(tc.src))
			}
			start := time.Now()
			d, err := Parse([]byte(tc.src), normal)
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("took %v", took)
			}
			if (err == nil) != tc.ok {
				t.Fatalf("ok=%v, error %v", err == nil, err)
			}
			if err != nil {
				for _, r := range err.Error() {
					if r < 0x20 || r >= 0x7f {
						t.Fatalf("unsafe error %q", err)
					}
				}
			} else {
				_ = d.Root()
			}
		})
	}
}

func manyKeys(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("key")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString(itoa(i))
		b.WriteString(": v\n")
	}
	return b.String()
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var s []byte
	for ; i > 0; i /= 10 {
		s = append([]byte{byte('0' + i%10)}, s...)
	}
	return string(s)
}
