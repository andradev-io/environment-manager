package catalog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// FuzzParseIndex checks, for any input, that ParseIndex never panics, that a
// whole-file rejection matches ErrInvalidIndex and returns nothing else, and
// that whatever survives is safe to print and every id passes CheckID
// (section 9). Run it bounded, for example:
//
//	go test ./internal/packages/catalog -run '^$' -fuzz '^FuzzParseIndex$' -fuzztime 30s
func FuzzParseIndex(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "index", "*.json"))
	for _, name := range files {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, s := range []string{
		``, `{}`, `[]`, `null`, index(""),
		index(`"tool": ` + okPkg("")),
		index(`"tool": ` + okPkg(`"manual": [{"note": "n", "url": "https://example.org/"}]`)),
		index(`"con": ` + okPkg("")),
		index(`"a": ` + okPkg("") + `, "a": 1`),
		index(`"tool": {"description": "d", "homepage": "https://example.org/", "sources": {"scoop": [{"id": "x", "bucket": "main", "when": {"os": ["windows"]}}], "zypper": 1}}`),
		`{"schema": 1, "catalog": "t", "revision": 1, "packages": {}, "x": "\ud800"}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c, warns, err := ParseIndex(bytes.NewReader(data))
		if err != nil {
			if !errors.Is(err, ErrInvalidIndex) {
				t.Fatalf("error %v does not match ErrInvalidIndex", err)
			}
			if c != nil || warns != nil {
				t.Fatal("rejected index returned a catalog or warnings")
			}
			if hasRawControl(err.Error()) {
				t.Fatalf("raw control character in error %q", err.Error())
			}
			return
		}
		if c.Schema != SchemaVersion || c.Revision < 1 || len(c.Packages) > MaxPackages {
			t.Fatalf("header %+v", c)
		}
		assertSafe(t, c, warns)
	})
}
