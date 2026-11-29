package catalog

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// FuzzParseSourceFile: ParseSourceFile never panics; whatever it accepts
// passes every per-package rule (every id passes CheckID and the deny list),
// and, when it shares no id, builds into an index that ParseIndex reads back
// with no warning.
//
//	go test ./internal/packages/catalog -run '^$' -fuzz FuzzParseSourceFile -fuzztime 60s
func FuzzParseSourceFile(f *testing.F) {
	dir := filepath.Join("builtin", "packages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		f.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(e.Name(), data)
	}
	for name, src := range buildFiles() {
		f.Add(name, []byte(src))
	}
	f.Add("bat.yaml", []byte(head+"sources:\n  apt: {id: \"-y\"}\n"))
	f.Add("bat.yaml", []byte(head+"sources:\n  release: {x: 1}\n"))
	f.Add("bat.yaml", []byte(head+"sources:\n  scoop: [{id: a, bucket: main}, {id: b, bucket: extras}]\n"))
	f.Add("bat.yaml", []byte(head+"manual:\n  - {note: \"x\", url: \"https://a.b/c\", when: {os: [linux], minVersion: {debian: \"13\"}}}\n"))
	f.Add("con.yaml", []byte(strings.Replace(head, "bat", "con", 1)+"sources:\n  apt: {id: x1}\n"))

	f.Fuzz(func(t *testing.T, name string, data []byte) {
		p, err := ParseSourceFile(name, data)
		if err != nil {
			if hasRawControl(err.Error()) {
				t.Fatalf("raw control character in %q", err)
			}
			if p.Name != "" || p.Sources != nil || p.Manual != nil {
				t.Fatalf("partial package returned with an error: %+v", p)
			}
			return
		}
		if name != p.Name+SourceFileExt {
			t.Fatalf("file %q holds package %q", name, p.Name)
		}
		if err := checkPackage(p); err != nil {
			t.Fatalf("accepted package fails checkPackage: %v", err)
		}
		shared := false
		for m, list := range p.Sources {
			if len(list) == 0 {
				t.Fatalf("empty %s list", m)
			}
			for _, s := range list {
				if err := pkgid.CheckID(m, s.ID); err != nil {
					t.Fatalf("accepted id: %v", err)
				}
				if _, denied := pkgid.Denied(m, s.ID); denied {
					t.Fatalf("accepted denied %s id %q", m, s.ID)
				}
				if strings.HasPrefix(s.ID, "-") {
					t.Fatalf("id %q starts with '-'", s.ID)
				}
				if m == pkgid.Scoop && !allowedBuckets[s.Bucket] {
					t.Fatalf("bucket %q", s.Bucket)
				}
				if len(s.Requires) != 0 {
					t.Fatalf("requires kept: %v", s.Requires)
				}
				shared = shared || len(s.SharedWith) > 0
			}
		}
		if hasRawControl(p.Description) {
			t.Fatalf("description %q", p.Description)
		}
		if shared {
			return // sharedWith needs the other package; Validate's job
		}
		out, err := Build(fstest.MapFS{name: &fstest.MapFile{Data: data}}, testMeta, nil)
		if err != nil {
			t.Fatalf("accepted file does not build: %v", err)
		}
		c, warns, err := ParseIndex(bytes.NewReader(out))
		if err != nil || len(warns) != 0 || len(c.Packages) != 1 {
			t.Fatalf("built index: %v %v", err, warns)
		}
		assertSafe(t, c, warns)
	})
}
