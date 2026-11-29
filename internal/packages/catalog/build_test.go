package catalog

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func buildFiles() map[string]string {
	return map[string]string{
		"bat.yaml": `schema: 1
name: bat
description: cat & friends <with> "quotes"
homepage: https://github.com/sharkdp/bat
repository: https://github.com/sharkdp/bat
binaries: [bat]
sources:
  apt: {id: bat, binaries: [batcat]}
  scoop: {id: bat, bucket: main}
  nix: {id: bat, binaries: []}
  dnf:
    - {id: bat, when: {os: [linux], arch: [amd64], distro: [fedora], minVersion: {fedora: "40"}}}
    - {id: bat2}
manual:
  - when: {distro: [example]}
    note: See the project's installation page.
    url: https://github.com/sharkdp/bat#installation
`,
		"node.yaml": srcFile("node", "  brew: {id: node, sharedWith: [npm]}\n  apt: {id: nodejs}\n"),
		"npm.yaml":  srcFile("npm", "  brew: {id: node, sharedWith: [node]}\n  apt: {id: npm}\n"),
		"tool.yaml": "schema: 1\nname: tool\ndescription: manual only\nhomepage: https://example.org\nbinaries: []\nmanual:\n  - note: build it yourself\n",
	}
}

func TestBuildRoundTrip(t *testing.T) {
	fsys := mapFS(buildFiles())
	data, err := Build(fsys, testMeta, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, warns, err := ParseIndex(bytes.NewReader(data))
	if err != nil || len(warns) > 0 {
		t.Fatalf("%v %v", err, warns)
	}
	if c.ID != "test-catalog" || c.Revision != 3 || len(c.Packages) != 4 {
		t.Fatalf("%+v", c)
	}
	for name, src := range buildFiles() {
		p, err := ParseSourceFile(name, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(c.Packages[p.Name], indexForm(p)) {
			t.Errorf("%s:\n got %+v\nwant %+v", p.Name, c.Packages[p.Name], indexForm(p))
		}
	}
	// nil and empty binaries survive the round trip.
	if c.Packages["bat"].Sources[pkgid.Nix][0].Binaries == nil || c.Packages["bat"].Sources[pkgid.Apt] == nil {
		t.Error("empty source binaries became absent")
	}
	if c.Packages["node"].Binaries != nil || c.Packages["tool"].Binaries == nil {
		t.Error("package binaries: absent and empty are not kept apart")
	}
	// sharedWith is not in the index.
	if bytes.Contains(data, []byte("sharedWith")) {
		t.Error("sharedWith written to the index")
	}
	// Text is written as is (no HTML escaping), and stays valid JSON.
	if !bytes.Contains(data, []byte(`cat & friends <with> \"quotes\"`)) {
		t.Errorf("description not written plainly:\n%s", data)
	}
	if !strings.Contains(string(data), `"generated": "2026-11-29T12:30:00Z"`) || !strings.HasSuffix(string(data), "}\n") {
		t.Errorf("header or ending:\n%s", data)
	}
}

func TestBuildDeterministic(t *testing.T) {
	first, err := Build(mapFS(buildFiles()), testMeta, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		// A fresh map each time: a different iteration order of the inputs.
		again, err := Build(mapFS(buildFiles()), testMeta, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatal("Build is not deterministic")
		}
	}
	// CRLF source files give the same bytes.
	crlf := map[string]string{}
	for k, v := range buildFiles() {
		crlf[k] = strings.ReplaceAll(v, "\n", "\r\n")
	}
	again, err := Build(mapFS(crlf), testMeta, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, again) {
		t.Fatal("CRLF source files change the index")
	}
	// Local times are written in UTC.
	m := testMeta
	m.Generated = testMeta.Generated.In(time.FixedZone("x", 3*3600))
	if again, _ := Build(mapFS(buildFiles()), m, nil); !bytes.Equal(first, again) {
		t.Fatal("the time zone of Generated changes the index")
	}
}

// TestBuildSortedKeys: every JSON object in the output has its keys in
// sorted order.
func TestBuildSortedKeys(t *testing.T) {
	data, err := Build(mapFS(buildFiles()), testMeta, nil)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	type frame struct {
		object, wantKey bool
		last            string
	}
	var stack []*frame
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				if top != nil && top.object {
					top.wantKey = true
				}
				stack = append(stack, &frame{object: v == '{', wantKey: v == '{'})
			default:
				stack = stack[:len(stack)-1]
			}
		case string:
			if top != nil && top.object && top.wantKey {
				if v < top.last {
					t.Fatalf("key %q after %q", v, top.last)
				}
				top.last, top.wantKey = v, false
				continue
			}
			if top != nil && top.object {
				top.wantKey = true
			}
		default:
			if top != nil && top.object {
				top.wantKey = true
			}
		}
	}
}

func TestBuildMeta(t *testing.T) {
	files := mapFS(buildFiles())
	bad := []struct {
		name string
		meta func(Meta) Meta
		want string
	}{
		{"id empty", func(m Meta) Meta { m.ID = ""; return m }, "catalog id"},
		{"id upper", func(m Meta) Meta { m.ID = "Builtin"; return m }, "catalog id"},
		{"revision 0", func(m Meta) Meta { m.Revision = 0; return m }, "revision"},
		{"revision negative", func(m Meta) Meta { m.Revision = -1; return m }, "revision"},
		{"revision 19 digits", func(m Meta) Meta { m.Revision = 1_000_000_000_000_000_000; return m }, "revision"},
		{"no time", func(m Meta) Meta { m.Generated = time.Time{}; return m }, "generated time is required"},
		{"year 10000", func(m Meta) Meta { m.Generated = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC); return m }, "year"},
		{"commit upper", func(m Meta) Meta { m.Commit = "ABCDEF1"; return m }, "commit"},
		{"commit short", func(m Meta) Meta { m.Commit = "abc"; return m }, "commit"},
		{"commit text", func(m Meta) Meta { m.Commit = "main\n"; return m }, "commit"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(files, tc.meta(testMeta), nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || hasRawControl(err.Error()) {
				t.Fatalf("%v", err)
			}
		})
	}
	m := testMeta
	m.Revision = 999_999_999_999_999_999
	m.Commit = "0123456789abcdef0123456789abcdef01234567"
	data, err := Build(files, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ParseIndex(bytes.NewReader(data))
	if err != nil || c.Revision != m.Revision {
		t.Fatalf("%v %+v", err, c)
	}
}

func TestBuildRefusesInvalidCatalog(t *testing.T) {
	files := buildFiles()
	files["rip-grep.yaml"] = srcFile("rip-grep", "  apt: {id: rg1}\n")
	files["ripgrep.yaml"] = srcFile("ripgrep", "  apt: {id: rg2}\n")
	if _, err := Build(mapFS(files), testMeta, nil); err == nil || !strings.Contains(err.Error(), "lookalike") {
		t.Fatalf("%v", err)
	}
	if _, err := Build(mapFS(buildFiles()), testMeta, []Retired{{Name: "tool", Reason: "gone"}}); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Fatalf("%v", err)
	}
}

// TestBuildSizeLimit: an index that would be larger than ParseIndex reads
// fails Build. 400 packages of 200 variants with long ids pass the per-file
// limit but not the index limit.
func TestBuildSizeLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a large catalog")
	}
	fsys := fstest.MapFS{}
	id := strings.Repeat("a", 120)
	for i := 0; i < 400; i++ {
		name := "pkg" + itoa(i)
		var b strings.Builder
		b.WriteString("  dnf:\n")
		for j := 0; j < 200; j++ {
			b.WriteString("    - {id: " + id + itoa(i) + "x" + itoa(j) + ", when: {distro: [d" + itoa(j) + "]}}\n")
		}
		fsys[name+".yaml"] = &fstest.MapFile{Data: []byte(srcFile(name, b.String()))}
	}
	_, err := Build(fsys, testMeta, nil)
	if err == nil || !strings.Contains(err.Error(), "more than the 8388608") {
		t.Fatalf("%v", err)
	}
}

// TestCheckReadBackCatchesDifferences: the read-back check fails on any
// difference between what was validated and what the index says.
func TestCheckReadBackCatchesDifferences(t *testing.T) {
	pkgs := []Package{pkg("bat", one(pkgid.Apt, Source{ID: "bat"}))}
	data, err := encodeIndex(testMeta, pkgs)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkReadBack(data, testMeta, pkgs); err != nil {
		t.Fatal(err)
	}
	other := []Package{pkg("bat", one(pkgid.Apt, Source{ID: "bat2"}))}
	if err := checkReadBack(data, testMeta, other); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("%v", err)
	}
	if err := checkReadBack(data, Meta{ID: "x1", Revision: 3}, pkgs); err == nil {
		t.Fatal("meta difference accepted")
	}
	// Anything ParseIndex would skip fails, here a source it refuses.
	skipped := []Package{pkg("bat", one(pkgid.Apt, Source{ID: "-x"}))}
	data, _ = encodeIndex(testMeta, skipped)
	if err := checkReadBack(data, testMeta, skipped); err == nil || !strings.Contains(err.Error(), "warnings") {
		t.Fatalf("%v", err)
	}
}
