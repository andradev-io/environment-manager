package catalog

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
)

// srcFile returns a valid source file for name with the given sources block
// (YAML lines under "sources:").
func srcFile(name, sources string) string {
	return "schema: 1\nname: " + name + "\ndescription: the " + name + " tool\nhomepage: https://example.org/" + name + "\nsources:\n" + sources
}

func mapFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, data := range files {
		m[name] = &fstest.MapFile{Data: []byte(data), Mode: 0o644}
	}
	return m
}

func TestParseRetired(t *testing.T) {
	got, err := ParseRetired([]byte("# retired\nschema: 1\nretired:\n  - {name: oldtool, reason: abandoned upstream}\n  - name: other\n    reason: renamed to newer\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Retired{{Name: "oldtool", Reason: "abandoned upstream"}, {Name: "other", Reason: "renamed to newer"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	empty, err := ParseRetired([]byte("schema: 1\nretired: []\n"))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("%v %v", empty, err)
	}

	bad := []struct{ name, src, want string }{
		{"empty", "", "empty"},
		{"no schema", "retired: []\n", `"schema" is required`},
		{"schema capital", "Schema: 1\nretired: []\n", `line 1: key "Schema": unknown key; did you mean "schema"?`},
		{"schema 2", "schema: 2\nretired: []\nnew: 1\n", "schema 2 is not supported"},
		{"no retired", "schema: 1\n", `"retired" is required`},
		{"retired map", "schema: 1\nretired: {a: b}\n", "expected a list"},
		{"unknown key", "schema: 1\nretired: []\nextra: 1\n", `key "extra"`},
		{"item unknown key", "schema: 1\nretired:\n  - {name: a1, reason: x, when: y}\n", `key "when"`},
		{"no name", "schema: 1\nretired:\n  - {reason: x}\n", `"name" is required`},
		{"no reason", "schema: 1\nretired:\n  - {name: a1}\n", `"reason" is required`},
		{"empty reason", "schema: 1\nretired:\n  - {name: a1, reason: \"\"}\n", "reason is required"},
		{"bad name", "schema: 1\nretired:\n  - {name: A1, reason: x}\n", "line 3"},
		{"device name", "schema: 1\nretired:\n  - {name: con, reason: x}\n", "device name"},
		{"twice", "schema: 1\nretired:\n  - {name: a1, reason: x}\n  - {name: a1, reason: y}\n", "listed twice (first at line 3)"},
		{"anchor", "schema: 1\nretired: &x []\n", "anchors"},
		{"reason control", "schema: 1\nretired:\n  - {name: a1, reason: \"x\\u0001\"}\n", "control character"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ParseRetired([]byte(tc.src))
			if err == nil {
				t.Fatalf("accepted %+v", r)
			}
			if !strings.HasPrefix(err.Error(), "retired list: ") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
			if !errors.Is(err, ErrInvalidSource) || !errors.Is(err, strictyaml.ErrInvalid) {
				t.Errorf("sentinels: %v", err)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	ok := map[string]string{
		"bat.yaml":     srcFile("bat", "  apt: {id: bat}\n"),
		"ripgrep.yaml": srcFile("ripgrep", "  apt: {id: ripgrep}\n"),
	}
	cases := []struct {
		name    string
		files   map[string]string
		dirs    []string
		retired []Retired
		want    []string // substrings; nil means valid
	}{
		{name: "valid", files: ok},
		{name: "empty folder", files: map[string]string{}, want: []string{"no package files"}},
		{name: "subfolder", files: ok, dirs: []string{"extra"}, want: []string{"extra: unexpected folder"}},
		{name: "readme", files: merge(ok, map[string]string{"README.md": "x"}), want: []string{"README.md: unexpected file"}},
		{name: "yml", files: merge(ok, map[string]string{"fd.yml": srcFile("fd", "  apt: {id: fd-find}\n")}), want: []string{"fd.yml: unexpected file", "not .yml"}},
		{name: "upper ext", files: merge(ok, map[string]string{"fd.YAML": srcFile("fd", "  apt: {id: fd-find}\n")}), want: []string{"fd.YAML: unexpected file"}},
		{name: "hidden", files: merge(ok, map[string]string{".gitkeep": ""}), want: []string{".gitkeep: unexpected file"}},
		{name: "device file", files: merge(ok, map[string]string{"con.yaml": srcFile("con", "  apt: {id: con-tool}\n")}), want: []string{"con.yaml", "device name"}},
		{name: "name mismatch", files: merge(ok, map[string]string{"fd.yaml": srcFile("fdx", "  apt: {id: fd-find}\n")}), want: []string{"fd.yaml: line 2", "does not match"}},
		{name: "lookalike", files: merge(ok, map[string]string{"rip-grep.yaml": srcFile("rip-grep", "  apt: {id: rip-grep}\n")}), want: []string{`lookalike package names "rip-grep", "ripgrep"`}},
		{name: "retired", files: ok, retired: []Retired{{Name: "bat", Reason: "gone"}}, want: []string{"package bat: the name bat is retired (gone)"}},
		{name: "retired folded", files: ok, retired: []Retired{{Name: "rip-grep", Reason: "gone"}}, want: []string{"package ripgrep: the name rip-grep is retired"}},
		{name: "retired dotted", files: ok, retired: []Retired{{Name: "b.a_t", Reason: "gone"}}, want: []string{"package bat: the name b.a_t is retired"}},
		{name: "retired invalid", files: ok, retired: []Retired{{Name: "B", Reason: "gone"}}, want: []string{"retired name"}},
		{name: "same id", files: merge(ok, map[string]string{"batcat.yaml": srcFile("batcat", "  apt: {id: bat}\n")}), want: []string{"package bat: apt id bat is also used by batcat", "package batcat: apt id bat is also used by bat"}},
		{name: "winget case", files: map[string]string{
			"a1.yaml": srcFile("a1", "  winget: {id: Foo.Bar}\n"),
			"b1.yaml": srcFile("b1", "  winget: {id: foo.BAR}\n"),
		}, want: []string{"winget id foo.bar is also used"}},
		{name: "scoop case", files: map[string]string{
			"a1.yaml": srcFile("a1", "  scoop: {id: Tool, bucket: main}\n"),
			"b1.yaml": srcFile("b1", "  scoop: {id: tool, bucket: main}\n"),
		}, want: []string{"scoop id main/tool is also used"}},
		{name: "choco case", files: map[string]string{
			"a1.yaml": srcFile("a1", "  choco: {id: Tool}\n"),
			"b1.yaml": srcFile("b1", "  choco: {id: tool}\n"),
		}, want: []string{"choco id tool is also used"}},
		{name: "scoop two buckets", files: map[string]string{
			"a1.yaml": srcFile("a1", "  scoop: {id: tool, bucket: main}\n"),
			"b1.yaml": srcFile("b1", "  scoop: {id: tool, bucket: extras}\n"),
		}},
		{name: "apt case not folded", files: map[string]string{
			"a1.yaml": srcFile("a1", "  dnf: {id: Tool}\n"),
			"b1.yaml": srcFile("b1", "  dnf: {id: tool}\n"),
		}},
		{name: "brew and cask", files: map[string]string{
			"a1.yaml": srcFile("a1", "  brew: {id: tool}\n"),
			"b1.yaml": srcFile("b1", "  brew-cask: {id: tool}\n"),
		}},
		{name: "variants repeat", files: map[string]string{
			"fd.yaml": srcFile("fd", "  apt:\n    - {id: fd-find, when: {distro: [debian]}}\n    - {id: fd-find}\n"),
		}},
		{name: "shared both sides", files: map[string]string{
			"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [npm]}\n"),
			"npm.yaml":  srcFile("npm", "  brew: {id: node, sharedWith: [node]}\n  apt: {id: npm}\n"),
		}},
		{name: "shared one-sided", files: map[string]string{
			"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [npm]}\n"),
			"npm.yaml":  srcFile("npm", "  brew: {id: node}\n"),
		}, want: []string{"package npm: brew id node is also used by node"}},
		{name: "shared unknown", files: map[string]string{
			"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [ghost]}\n"),
		}, want: []string{`sharedWith names "ghost", which is not a package`}},
		{name: "shared unused", files: map[string]string{
			"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [npm]}\n"),
			"npm.yaml":  srcFile("npm", "  brew: {id: npm}\n"),
		}, want: []string{"sharedWith names npm, but npm has no source with brew id node"}},
		{name: "shared self", files: map[string]string{
			"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [node]}\n"),
		}, want: []string{"lists the package itself"}},
		{name: "every problem", files: map[string]string{
			"a1.yaml":   srcFile("a1", "  apt: {id: -x}\n"),
			"b1.yaml":   srcFile("b1", "  scoop: {id: x, bucket: versions}\n"),
			"notes.txt": "x",
			"c1.yaml":   srcFile("c1", "  apt: {id: same}\n"),
			"c-1.yaml":  srcFile("c-1", "  apt: {id: same2}\n"),
		}, want: []string{"4 problems", "a1.yaml: line 6", "b1.yaml: line 6", "notes.txt", "lookalike"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys := mapFS(tc.files)
			for _, d := range tc.dirs {
				fsys[d] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
			}
			err := Validate(fsys, tc.retired)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			if !errors.Is(err, ErrInvalidSource) {
				t.Errorf("does not match ErrInvalidSource: %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
			if hasRawControl(strings.ReplaceAll(err.Error(), "\n", " ")) {
				t.Errorf("raw control character in %q", err)
			}
			// Deterministic.
			for i := 0; i < 5; i++ {
				if again := Validate(fsys, tc.retired); again.Error() != err.Error() {
					t.Fatalf("order changed:\n%v\n%v", err, again)
				}
			}
		})
	}
}

func merge(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func TestValidateHostileFolder(t *testing.T) {
	if err := Validate(nil, nil); err == nil {
		t.Fatal("nil folder accepted")
	}
	// A link and an oversized file are refused without being parsed.
	fsys := mapFS(map[string]string{"bat.yaml": srcFile("bat", "  apt: {id: bat}\n")})
	fsys["link.yaml"] = &fstest.MapFile{Data: []byte("x"), Mode: fs.ModeSymlink}
	fsys["big.yaml"] = &fstest.MapFile{Data: make([]byte, strictyaml.MaxBytesNormal+1)}
	err := Validate(fsys, nil)
	if err == nil || !strings.Contains(err.Error(), "link.yaml: not a regular file") || !strings.Contains(err.Error(), "big.yaml: the file is 262145 bytes") {
		t.Fatalf("%v", err)
	}
	// A control character in a file name is quoted.
	fsys = mapFS(map[string]string{"b\x1b[31m.yaml": "x"})
	err = Validate(fsys, nil)
	if err == nil || hasRawControl(strings.ReplaceAll(err.Error(), "\n", " ")) || !strings.Contains(err.Error(), `"b\x1b[31m.yaml"`) {
		t.Fatalf("%q", err)
	}
	// More entries than an index may hold is refused before reading them.
	many := fstest.MapFS{}
	for i := 0; i <= MaxPackages; i++ {
		many["p"+itoa(i)+".yaml"] = &fstest.MapFile{}
	}
	if err := Validate(many, nil); err == nil || !strings.Contains(err.Error(), "more than the 20000") {
		t.Fatalf("%v", err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

var testMeta = Meta{ID: "test-catalog", Revision: 3, Generated: time.Date(2026, 11, 29, 12, 30, 0, 0, time.UTC)}
