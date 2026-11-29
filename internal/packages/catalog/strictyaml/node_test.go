package strictyaml

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestAsString(t *testing.T) {
	tests := []struct {
		src, want, err string
	}{
		{`v: hello`, "hello", ""},
		{`v: "1.0"`, "1.0", ""},
		{`v: '1.0'`, "1.0", ""},
		{`v: yes`, "yes", ""}, // YAML 1.2: a string
		{`v: 1.0.0`, "1.0.0", ""},
		{`v: v1`, "v1", ""},
		{`v: 1.0`, "", "a number (\"1.0\" unquoted); quote it"},
		{`v: 24.04`, "", "quote it"},
		{`v: 13`, "", "quote it"},
		{`v: 0x10`, "", "quote it"},
		{`v: 1_000`, "", "quote it"},
		{`v: .inf`, "", "quote it"},
		{`v: .nan`, "", "quote it"},
		{`v: 1e3`, "", "quote it"},
		{`v: true`, "", "true/false (\"true\" unquoted); quote it"},
		{`v: False`, "", "quote it"},
		{`v: null`, "", "null (\"null\" unquoted); quote it"},
		{`v: ~`, "", "quote it"},
		{`v: 2026-01-01`, "", "a date (\"2026-01-01\" unquoted); quote it"},
		{`v:`, "", "a value is required"},
		{`v: ""`, "", ""},
		{`v: [a]`, "", "expected text, found a list"},
		{`v: {a: b}`, "", "expected text, found a mapping"},
	}
	for _, tc := range tests {
		v := mustParse(t, tc.src+"\n").Root().Get("v")
		got, err := v.AsString()
		if tc.err == "" {
			if err != nil || got != tc.want {
				t.Errorf("%s: got %q, %v", tc.src, got, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.HasPrefix(err.Error(), `line 1: key "v": `) {
			t.Errorf("%s: error %v, want %q", tc.src, err, tc.err)
		}
	}
}

func TestAsInt(t *testing.T) {
	tests := []struct {
		src    string
		lo, hi int64
		want   int64
		err    string
	}{
		{`v: 1`, 1, 1, 1, ""},
		{`v: 0`, 0, 10, 0, ""},
		{`v: -5`, -10, 10, -5, ""},
		{`v: 123`, 1, math.MaxInt64, 123, ""},
		{`v: 9223372036854775807`, 1, math.MaxInt64, math.MaxInt64, ""},
		{`v: 9223372036854775808`, 1, math.MaxInt64, 0, "out of range"},
		{`v: 99999999999999999999`, 1, math.MaxInt64, 0, "decimal digits"},
		{`v: 2`, 1, 1, 0, "from 1 to 1"},
		{`v: 0`, 1, 10, 0, "out of range"},
		{`v: +5`, 1, 10, 0, "decimal digits"},
		{`v: 007`, 1, 10, 0, "decimal digits"},
		{`v: -0`, -1, 10, 0, "decimal digits"},
		{`v: 0x10`, 1, 100, 0, "decimal digits"},
		{`v: 0o10`, 1, 100, 0, "decimal digits"},
		{`v: 0b10`, 1, 100, 0, "decimal digits"},
		{`v: 1_0`, 1, 100, 0, "decimal digits"},
		{`v: 1e2`, 1, 1000, 0, "decimal digits"},
		{`v: 1.0`, 1, 10, 0, "decimal digits"},
		{`v: "1"`, 1, 10, 0, "without quotes"},
		{`v: '1'`, 1, 10, 0, "without quotes"},
		{`v: one`, 1, 10, 0, "decimal digits"},
		{`v: true`, 1, 10, 0, "decimal digits"},
		{`v:`, 1, 10, 0, "is required"},
		{`v: [1]`, 1, 10, 0, "found a list"},
	}
	for _, tc := range tests {
		v := mustParse(t, tc.src+"\n").Root().Get("v")
		got, err := v.AsInt(tc.lo, tc.hi)
		if tc.err == "" {
			if err != nil || got != tc.want {
				t.Errorf("%s: got %d, %v", tc.src, got, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: error %v, want %q", tc.src, err, tc.err)
		}
	}
}

func TestAsStringsAndShapes(t *testing.T) {
	d := mustParse(t, "a: [x, \"y\"]\nb: []\nc: [x, 1]\nd: x\ne:\n  - p\n  - q\n")
	r := d.Root()
	if got, err := r.Get("a").AsStrings(); err != nil || !reflect.DeepEqual(got, []string{"x", "y"}) {
		t.Fatalf("a: %v %v", got, err)
	}
	if got, err := r.Get("b").AsStrings(); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("b: %#v %v", got, err)
	}
	if _, err := r.Get("c").AsStrings(); err == nil || !strings.Contains(err.Error(), "quote it") {
		t.Fatalf("c: %v", err)
	}
	if _, err := r.Get("d").AsStrings(); err == nil || !strings.Contains(err.Error(), `expected a list`) || !strings.Contains(err.Error(), `key "d"`) {
		t.Fatalf("d: %v", err)
	}
	if _, err := r.Get("d").AsMapping(); err == nil || !strings.Contains(err.Error(), "expected a mapping") {
		t.Fatalf("d mapping: %v", err)
	}
	if got, err := r.Get("e").AsStrings(); err != nil || !reflect.DeepEqual(got, []string{"p", "q"}) {
		t.Fatalf("e: %v %v", got, err)
	}
	// Items of a list carry the list's key in their errors.
	if _, err := r.Get("c").Items()[1].AsString(); err == nil || !strings.HasPrefix(err.Error(), `line 3: key "c": `) {
		t.Fatalf("item error: %v", err)
	}
	if r.Get("zz") != nil || r.Get("a").Get("x") != nil || r.Get("d").Pairs() != nil || r.Get("d").Items() != nil {
		t.Fatal("lookups on the wrong kind returned something")
	}
	if !r.Get("b").Flow() || r.Get("e").Flow() {
		t.Fatal("Flow")
	}
}

func TestFileOrderAndLines(t *testing.T) {
	src := "version: 1\ngroups:\n  zeta: [a]\n  alpha:\n    - b\n    - c: {os: [linux]}\n  mid: [d]\n"
	d := mustParse(t, src)
	groups := d.Root().Get("groups")
	var names []string
	var lines []int
	for _, p := range groups.Pairs() {
		names = append(names, p.Key.Raw())
		lines = append(lines, p.Key.Line())
	}
	if !reflect.DeepEqual(names, []string{"zeta", "alpha", "mid"}) || !reflect.DeepEqual(lines, []int{3, 4, 7}) {
		t.Fatalf("order %v lines %v", names, lines)
	}
	items := groups.Get("alpha").Items()
	if items[0].Line() != 5 || items[1].Line() != 6 || items[1].Kind() != Mapping {
		t.Fatalf("items: %d %d %v", items[0].Line(), items[1].Line(), items[1].Kind())
	}
	c := items[1].Pairs()[0]
	if c.Key.Raw() != "c" || c.Key.Key() != "c" || c.Value.Key() != "c" || c.Value.Get("os").Key() != "os" {
		t.Fatal("keys")
	}
	if c.Key.Column() != 7 {
		t.Fatalf("column %d", c.Key.Column())
	}
}

func TestPositions(t *testing.T) {
	// The BOM and a multi-byte character before the values move byte
	// offsets but not columns.
	src := "\ufeffé: x\norigin: {ref: \"hub:ana/work\", ownerId: 123}   \nb: [1,\n  2]\nc: \"q\n  r\"\nd:\n  - z\n"
	d := mustParse(t, src)
	if !d.HasBOM() || d.Lines() != 8 {
		t.Fatalf("bom %v lines %d", d.HasBOM(), d.Lines())
	}
	r := d.Root()
	e := r.Get("é")
	if e.Column() != 4 || src[e.Offset():e.End()] != "x" || e.Offset() != 7 {
		t.Fatalf("é: col %d off %d", e.Column(), e.Offset())
	}
	o, _ := r.Lookup("origin")
	if got := src[o.Value.Offset():o.Value.End()]; got != `{ref: "hub:ana/work", ownerId: 123}` {
		t.Fatalf("origin value %q", got)
	}
	if o.Key.Line() != 2 || o.Value.EndLine() != 2 {
		t.Fatalf("origin lines %d %d", o.Key.Line(), o.Value.EndLine())
	}
	ref := o.Value.Get("ref")
	if !ref.Quoted() || src[ref.Offset():ref.End()] != `"hub:ana/work"` {
		t.Fatal("ref")
	}
	start, end, ok := d.LineRange(2)
	if !ok || src[start:end] != "origin: {ref: \"hub:ana/work\", ownerId: 123}   \n" {
		t.Fatalf("line 2 %q", src[start:end])
	}
	if b := r.Get("b"); b.Line() != 3 || b.EndLine() != 4 || src[b.Offset():b.End()] != "[1,\n  2]" {
		t.Fatalf("b: %d-%d", b.Line(), b.EndLine())
	}
	if c := r.Get("c"); c.EndLine() != 6 || src[c.Offset():c.End()] != "\"q\n  r\"" {
		t.Fatal("c")
	}
	if dd := r.Get("d"); dd.Line() != 8 || dd.EndLine() != 8 {
		t.Fatalf("d: %d-%d", dd.Line(), dd.EndLine())
	}
	if r.Line() != 1 || r.EndLine() != 8 || r.Offset() != 3 || r.End() != len(src)-1 {
		t.Fatalf("root: %d-%d %d-%d", r.Line(), r.EndLine(), r.Offset(), r.End())
	}
	// Line 1 starts after the BOM; removing it keeps the BOM.
	start, end, _ = d.LineRange(1)
	if start != 3 || src[:start]+src[end:] != "\ufefforigin"+src[end+len("origin"):] {
		t.Fatal("line 1 range")
	}
	if _, _, ok := d.LineRange(9); ok {
		t.Fatal("line 9 exists")
	}
	if _, _, ok := d.LineRange(0); ok {
		t.Fatal("line 0 exists")
	}
}

func TestLineRangeCRLFAndLastLine(t *testing.T) {
	src := "version: 1\r\norigin: {ref: \"x\"}\r\ngroups: {}"
	d := mustParse(t, src)
	start, end, _ := d.LineRange(2)
	if got := src[:start] + src[end:]; got != "version: 1\r\ngroups: {}" {
		t.Fatalf("removed: %q", got)
	}
	start, end, _ = d.LineRange(3)
	if got := src[:start] + src[end:]; got != "version: 1\r\norigin: {ref: \"x\"}\r\n" {
		t.Fatalf("removed last: %q", got)
	}
	if d.Lines() != 3 {
		t.Fatalf("lines %d", d.Lines())
	}
}

func TestComments(t *testing.T) {
	tests := []struct {
		src   string
		lines []int
	}{
		{"a: 1\n", nil},
		{"a: x#y\nb: \"# no\"\nc: 'x # no'\n", nil},
		{"# head\na: 1 # line\n# foot\n", []int{1, 2, 3}},
		{"# before\n---\n# after dash\na: 1\n...\n# after end\n", []int{1, 3, 6}},
		{"--- # on marker\na: 1\n", []int{1}},
		{"a: [x, # in flow\n  y]\n", []int{1}},
		{"a: [\n  # only comment in an empty flow list\n]\n", []int{2}},
		{"a: {\n  # c\n}\n", []int{2}},
		{"a: # on an empty value\nb: 1\n", []int{1}},
		{"a:\n  # head of nothing\nb: 1\n", []int{2}},
		{"- a\n  # between\n- b\n", []int{2}},
		{"a: 1\n#\n", []int{2}},
		{"a: \"x\n  # inside quotes\n  y\"\n", nil},
		{"? a # k\n: b # v\n", []int{1, 2}},
		{"a: [x,#tight\n y]\n", []int{1}},
	}
	for _, tc := range tests {
		d, err := Parse([]byte(tc.src), normal)
		if err != nil {
			t.Errorf("%q: %v", tc.src, err)
			continue
		}
		var got []int
		for _, c := range d.Comments() {
			got = append(got, c.Line)
			if tc.src[c.Offset] != '#' || strings.ContainsAny(tc.src[c.Offset:c.End], "\r\n") {
				t.Errorf("%q: comment range %d-%d", tc.src, c.Offset, c.End)
			}
		}
		if !reflect.DeepEqual(got, tc.lines) {
			t.Errorf("%q: comment lines %v, want %v", tc.src, got, tc.lines)
		}
	}
}

func TestCheckKeysAndSuggest(t *testing.T) {
	d := mustParse(t, "version: 1\nperfer: {}\n")
	err := d.Root().CheckKeys("version", "description", "prefer", "groups")
	want := `line 2: key "perfer": unknown key; did you mean "prefer"? (a newer envmgr may support it)`
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
	err = mustParse(t, "Groups: {}\n").Root().CheckKeys("version", "groups")
	if err == nil || !strings.Contains(err.Error(), `did you mean "groups"?`) {
		t.Fatalf("Groups: %v", err)
	}
	err = mustParse(t, "zzzzzz: 1\n").Root().CheckKeys("version", "groups")
	if err == nil || strings.Contains(err.Error(), "did you mean") || !strings.Contains(err.Error(), "a newer envmgr may support it") {
		t.Fatalf("zzzzzz: %v", err)
	}
	if err := mustParse(t, "version: 1\n").Root().CheckKeys("version"); err != nil {
		t.Fatal(err)
	}
	if err := mustParse(t, "- a\n").Root().CheckKeys("version"); err == nil || !strings.Contains(err.Error(), "expected a mapping") {
		t.Fatalf("list: %v", err)
	}
	for _, tc := range []struct{ in, want string }{
		{"perfer", "prefer"},
		{"grups", "groups"},
		{"GROUPS", "groups"},
		{"binarys", "binaries"},
		{"binary", ""},
		{"ownerid", "ownerId"},
		{"x", ""},
		{"descriptoin", "description"},
		{"versions", "version"},
		{"", ""},
	} {
		if got := Suggest(tc.in, []string{"version", "description", "prefer", "groups", "binaries", "ownerId"}); got != tc.want {
			t.Errorf("Suggest(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestErrorf(t *testing.T) {
	n := mustParse(t, "a:\n  b: x\n").Root().Get("a").Get("b")
	err := n.Errorf("bad id %s", Quote("x\x1b"))
	if err.Error() != `line 2: key "b": bad id "x\x1b"` || !errors.Is(err, ErrInvalid) {
		t.Fatalf("%v", err)
	}
	if got := ErrorAt(0, "", "whole file").Error(); got != "whole file" {
		t.Fatal(got)
	}
	if got := Quote(strings.Repeat("é", 40)); !strings.HasSuffix(got, `... (80 bytes)`) || strings.Contains(got, `\x`) {
		t.Fatalf("Quote cut a character: %s", got)
	}
}
