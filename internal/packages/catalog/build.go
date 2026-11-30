package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// maxRevision is the largest revision ParseIndex reads (18 digits).
const maxRevision = 999_999_999_999_999_999

var commitRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// The JSON shape of a schema 1 index (section 4.5). Struct fields are in
// alphabetical order of their JSON names and maps are written with sorted
// keys, so every object in the output has sorted keys. A nil pointer to a
// list means the key is absent; a pointer to an empty list writes [].
type (
	indexFile struct {
		Catalog   string                  `json:"catalog"`
		Commit    string                  `json:"commit"`
		Generated string                  `json:"generated"`
		Packages  map[string]indexPackage `json:"packages"`
		Revision  int64                   `json:"revision"`
		Schema    int                     `json:"schema"`
	}
	indexPackage struct {
		Binaries    *[]string                `json:"binaries,omitempty"`
		Description string                   `json:"description"`
		Homepage    string                   `json:"homepage"`
		Manual      []indexManual            `json:"manual,omitempty"`
		Repository  string                   `json:"repository,omitempty"`
		Sources     map[string][]indexSource `json:"sources,omitempty"`
	}
	indexSource struct {
		Binaries *[]string  `json:"binaries,omitempty"`
		Bucket   string     `json:"bucket,omitempty"`
		ID       string     `json:"id"`
		Requires []string   `json:"requires,omitempty"`
		When     *indexWhen `json:"when,omitempty"`
	}
	indexManual struct {
		Note string     `json:"note"`
		URL  string     `json:"url,omitempty"`
		When *indexWhen `json:"when,omitempty"`
	}
	indexWhen struct {
		Arch       []string          `json:"arch,omitempty"`
		Distro     []string          `json:"distro,omitempty"`
		MinVersion map[string]string `json:"minVersion,omitempty"`
		OS         []string          `json:"os,omitempty"`
	}
)

// Build validates dir (Validate) and returns the index built from it
// (section 4.5): JSON with sorted keys, indented by one space, ending in a
// line break. It is deterministic: the same files, meta and retired list
// give the same bytes; it reads no clock, no git and no environment
// (meta.Generated and meta.Commit are written as given).
//
// meta.ID must be a valid catalog name, meta.Revision from 1 to
// 999999999999999999, meta.Generated a non-zero time in the years 1 to 9999
// (written in UTC, to the second), meta.Commit empty or 7-64 lower-case hex
// digits.
//
// Before returning, Build reads its output back with ParseIndex: it fails
// unless ParseIndex accepts it whole, with no warning, and returns exactly
// the validated packages (without sharedWith, which is not in an index). So
// whatever ParseIndex would reject or skip, the size and package limits
// included, fails Build instead.
func Build(dir fs.FS, meta Meta, retired []Retired) ([]byte, error) {
	if err := checkMeta(meta); err != nil {
		return nil, err
	}
	pkgs, err := loadSources(dir, retired)
	if err != nil {
		return nil, err
	}
	if len(pkgs) > MaxPackages {
		return nil, fmt.Errorf("catalog build: %d packages, more than %d", len(pkgs), MaxPackages)
	}
	data, err := encodeIndex(meta, pkgs)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxIndexBytes {
		return nil, fmt.Errorf("catalog build: the index would be %d bytes, more than the %d an index may have", len(data), MaxIndexBytes)
	}
	if err := checkReadBack(data, meta, pkgs); err != nil {
		return nil, err
	}
	return data, nil
}

func checkMeta(m Meta) error {
	if !pkgid.ValidName(m.ID) {
		return fmt.Errorf("catalog build: catalog id %s is not valid: use 1-64 lower-case letters, digits, '.', '_' and '-'", quote(m.ID))
	}
	if m.Revision < 1 || m.Revision > maxRevision {
		return fmt.Errorf("catalog build: revision %d must be from 1 to %d", m.Revision, int64(maxRevision))
	}
	if m.Generated.IsZero() {
		return errors.New("catalog build: the generated time is required")
	}
	if y := m.Generated.UTC().Year(); y < 1 || y > 9999 {
		return fmt.Errorf("catalog build: the generated time's year %d must be from 1 to 9999", y)
	}
	if m.Commit != "" && !commitRe.MatchString(m.Commit) {
		return fmt.Errorf("catalog build: commit %s must be empty or 7-64 lower-case hex digits", quote(m.Commit))
	}
	return nil
}

func encodeIndex(meta Meta, pkgs []Package) ([]byte, error) {
	f := indexFile{
		Catalog:   meta.ID,
		Commit:    meta.Commit,
		Generated: meta.Generated.UTC().Format(time.RFC3339),
		Packages:  make(map[string]indexPackage, len(pkgs)),
		Revision:  meta.Revision,
		Schema:    SchemaVersion,
	}
	for _, p := range pkgs {
		ip := indexPackage{
			Binaries:    listPtr(p.Binaries),
			Description: p.Description,
			Homepage:    p.Homepage,
			Repository:  p.Repository,
		}
		for _, e := range p.Manual {
			ip.Manual = append(ip.Manual, indexManual{Note: e.Note, URL: e.URL, When: whenPtr(e.When)})
		}
		if len(p.Sources) > 0 {
			ip.Sources = make(map[string][]indexSource, len(p.Sources))
			for m, list := range p.Sources {
				out := make([]indexSource, 0, len(list))
				for _, s := range list {
					out = append(out, indexSource{
						Binaries: listPtr(s.Binaries),
						Bucket:   s.Bucket,
						ID:       s.ID,
						Requires: s.Requires,
						When:     whenPtr(s.When),
					})
				}
				ip.Sources[string(m)] = out
			}
		}
		f.Packages[p.Name] = ip
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(f); err != nil {
		return nil, fmt.Errorf("catalog build: %w", err)
	}
	return buf.Bytes(), nil
}

// listPtr keeps the difference between an absent list (nil) and an empty
// one.
func listPtr(list []string) *[]string {
	if list == nil {
		return nil
	}
	cp := append(make([]string, 0, len(list)), list...)
	return &cp
}

func whenPtr(w When) *indexWhen {
	if w.OS == nil && w.Arch == nil && w.Distro == nil && w.MinVersion == nil {
		return nil
	}
	return &indexWhen{Arch: w.Arch, Distro: w.Distro, MinVersion: w.MinVersion, OS: w.OS}
}

// checkReadBack reads data with ParseIndex and compares the result with
// the packages it was built from.
func checkReadBack(data []byte, meta Meta, pkgs []Package) error {
	fail := func(format string, a ...any) error {
		return fmt.Errorf("catalog build: the index does not read back as built: "+format, a...)
	}
	c, warns, err := ParseIndex(bytes.NewReader(data))
	if err != nil {
		return fail("%v", err)
	}
	if len(warns) > 0 {
		var parts []string
		for _, w := range warns {
			parts = append(parts, strings.TrimSpace(w.Package+" "+w.Source)+": "+w.Reason)
		}
		sort.Strings(parts)
		return fail("%d warnings: %s", len(warns), strings.Join(parts, "; "))
	}
	if c.ID != meta.ID || c.Revision != meta.Revision || c.Schema != SchemaVersion {
		return fail("catalog %s revision %d", quote(c.ID), c.Revision)
	}
	if len(c.Packages) != len(pkgs) {
		return fail("%d packages instead of %d", len(c.Packages), len(pkgs))
	}
	for _, p := range pkgs {
		got, ok := c.Packages[p.Name]
		if !ok {
			return fail("package %s is missing", p.Name)
		}
		if !reflect.DeepEqual(got, indexForm(p)) {
			return fail("package %s differs", p.Name)
		}
	}
	return nil
}

// indexForm returns p as ParseIndex returns it: without sharedWith, which
// an index does not carry.
func indexForm(p Package) Package {
	out := p.clone()
	for m, list := range out.Sources {
		for i := range list {
			list[i].SharedWith = nil
			if len(list[i].Requires) == 0 {
				list[i].Requires = nil
			}
		}
		out.Sources[m] = list
	}
	return out
}
