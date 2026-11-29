package catalog

import (
	"errors"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// SourceFileExt is the extension of a catalog source file: packages/<name>.yaml.
const SourceFileExt = ".yaml"

// SourceSchema is the only catalog source file schema this envmgr reads.
const SourceSchema = 1

// ErrInvalidSource is matched (errors.Is) by every error ParseSourceFile,
// ParseRetired and Validate return about their input, and by Build's errors
// about the source files. The errors of ParseSourceFile and ParseRetired also
// match strictyaml.ErrInvalid.
var ErrInvalidSource = errors.New("invalid catalog source")

// sourceError is an error about one source file (or the retired list).
type sourceError struct {
	file string // safe for a terminal (displayName)
	err  error
}

func (e *sourceError) Error() string        { return e.file + ": " + e.err.Error() }
func (e *sourceError) Unwrap() error        { return e.err }
func (e *sourceError) Is(target error) bool { return target == ErrInvalidSource }

// The keys of section 4.3. Anything else is an error: a strict reader never
// ignores a key it does not know.
var (
	packageKeys = []string{"schema", "name", "description", "homepage", "repository", "binaries", "sources", "manual"}
	sourceKeys  = []string{"id", "bucket", "binaries", "when", "requires", "sharedWith"}
	whenKeys    = []string{"os", "arch", "distro", "minVersion"}
	manualKeys  = []string{"when", "note", "url"}
)

// managerKeys returns the manager keys as strings, for "did you mean".
func managerKeys() []string {
	all := pkgid.All()
	out := make([]string, len(all))
	for i, m := range all {
		out[i] = string(m)
	}
	return out
}

// ParseSourceFile reads one catalog source file strictly (section 4.3). name
// is the file's base name, "<name>.yaml": no folder, the extension exactly
// ".yaml", and the stem equal to the file's name key. data is the file.
//
// The file must pass strictyaml (UTF-8, one document, at most 256 KiB, no
// anchors, aliases, merge keys, tags or duplicate keys, every text a YAML
// string) and every rule of sections 4.1-4.3 that applies to one package:
// schema 1; required name, description and homepage; every key known; ids
// that pass pkgid.CheckID and are not on the deny list; scoop sources with a
// bucket, main or extras only; valid binaries, platform values, minVersion,
// display text and URLs; no requires token (this version knows none); at
// least one source or manual entry. A sources value is one source object or
// a non-empty list of them (first match wins). The reserved keys zypper, apk
// and release are refused. sharedWith is kept in Source.SharedWith for
// Validate; whether its names exist and share an id is a whole-catalog rule.
//
// Every error names the file, and the line and key where there is one; file
// text in it is quoted. It matches ErrInvalidSource and strictyaml.ErrInvalid.
func ParseSourceFile(name string, data []byte) (Package, error) {
	p, err := parseSourceFile(name, data)
	if err != nil {
		return Package{}, &sourceError{file: displayName(name), err: err}
	}
	return p, nil
}

// displayName returns a file name as it may be shown: as is when it is plain
// (letters, digits, '.', '_', '-', at most 100 bytes), else quoted.
func displayName(name string) string {
	if name == "" || len(name) > 100 {
		return quote(name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return quote(name)
		}
	}
	return name
}

// sourceStem checks a source file's base name and returns the package name
// it must hold.
func sourceStem(name string) (string, error) {
	bad := func(format string, a ...any) error {
		return strictyaml.ErrorAt(0, "", "the file name "+format, a...)
	}
	if strings.ContainsAny(name, `/\`) {
		return "", bad("%s must be a base name without a folder", quote(name))
	}
	if !strings.HasSuffix(name, SourceFileExt) {
		if strings.HasSuffix(strings.ToLower(name), ".yml") || strings.HasSuffix(strings.ToLower(name), SourceFileExt) {
			return "", bad("%s must end in %s exactly (lower case, not .yml)", quote(name), SourceFileExt)
		}
		return "", bad("%s must be <name>%s", quote(name), SourceFileExt)
	}
	stem := strings.TrimSuffix(name, SourceFileExt)
	if err := checkName(stem); err != nil {
		return "", bad("%s is not <name>%s: %v", quote(name), SourceFileExt, err)
	}
	return stem, nil
}

// at turns a check error into a strictyaml error at node's line and key.
// The checks quote every piece of file text they repeat.
func at(n *strictyaml.Node, err error) error {
	if err == nil {
		return nil
	}
	return n.Errorf("%s", err.Error())
}

func parseSourceFile(name string, data []byte) (Package, error) {
	stem, err := sourceStem(name)
	if err != nil {
		return Package{}, err
	}
	doc, err := strictyaml.Parse(data, strictyaml.Options{MaxBytes: strictyaml.MaxBytesNormal})
	if err != nil {
		return Package{}, err
	}
	root := doc.Root()
	if _, err := root.AsMapping(); err != nil {
		return Package{}, err
	}
	// The schema first, so that a file of a newer schema is reported as
	// such rather than by its first new key.
	if err := checkSchema(root, SourceSchema, packageKeys); err != nil {
		return Package{}, err
	}
	if err := root.CheckKeys(packageKeys...); err != nil {
		return Package{}, err
	}

	p := Package{}
	for _, pair := range root.Pairs() {
		v := pair.Value
		switch pair.Key.Raw() {
		case "schema":
			// checked above
		case "name":
			s, err := v.AsString()
			if err != nil {
				return Package{}, err
			}
			if err := checkName(s); err != nil {
				return Package{}, at(v, err)
			}
			if s != stem {
				return Package{}, v.Errorf("the name %s does not match the file name: the file must be %s", quote(s), quote(s+SourceFileExt))
			}
			p.Name = s
		case "description":
			s, err := v.AsString()
			if err != nil {
				return Package{}, err
			}
			if err := checkText("description", s, MaxDescription, true); err != nil {
				return Package{}, at(v, err)
			}
			p.Description = s
		case "homepage":
			s, err := v.AsString()
			if err != nil {
				return Package{}, err
			}
			if err := checkURL(s); err != nil {
				return Package{}, at(v, err)
			}
			p.Homepage = s
		case "repository":
			s, err := v.AsString()
			if err != nil {
				return Package{}, err
			}
			if s == "" {
				return Package{}, v.Errorf("empty: give a URL or remove the key")
			}
			if err := checkURL(s); err != nil {
				return Package{}, at(v, err)
			}
			p.Repository = s
		case "binaries":
			if p.Binaries, err = yamlBinaries(v); err != nil {
				return Package{}, err
			}
		case "sources":
			if p.Sources, err = yamlSources(v); err != nil {
				return Package{}, err
			}
		case "manual":
			if p.Manual, err = yamlManuals(v); err != nil {
				return Package{}, err
			}
		}
	}
	for _, k := range []string{"name", "description", "homepage"} {
		if root.Get(k) == nil {
			return Package{}, root.Errorf("the key %s is required", quote(k))
		}
	}
	if len(p.Sources) == 0 && len(p.Manual) == 0 {
		return Package{}, root.Errorf("a package needs at least one source or one manual entry")
	}
	// Backstop: the same rules as the index reader and Validate use.
	if err := checkPackage(p); err != nil {
		return Package{}, at(root, err)
	}
	return p, nil
}

// checkSchema requires schema: want in the top-level mapping root, whose
// known keys are known. When schema is missing but a key looks like it
// ("Schema", "shcema"), the error names that key and line with a "did you
// mean".
func checkSchema(root *strictyaml.Node, want int64, known []string) error {
	n := root.Get("schema")
	if n == nil {
		for _, p := range root.Pairs() {
			if strictyaml.Suggest(p.Key.Raw(), []string{"schema"}) == "schema" {
				return strictyaml.UnknownKey(p.Key, known)
			}
		}
		return root.Errorf("the key \"schema\" is required (schema: %d)", want)
	}
	v, err := n.AsInt(1, 1<<31-1)
	if err != nil {
		return err
	}
	if v != want {
		return n.Errorf("schema %d is not supported by this envmgr (it reads schema %d); a newer envmgr may support it", v, want)
	}
	return nil
}

// yamlBinaries reads a list of binary names. An empty list is kept as an
// empty, non-nil slice: no binary check is possible.
func yamlBinaries(n *strictyaml.Node) ([]string, error) {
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
		if err := pkgid.CheckBinary(s); err != nil {
			return nil, at(it, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// yamlNames reads a non-empty list of distinct package names (sharedWith).
func yamlNames(n *strictyaml.Node) ([]string, error) {
	items, err := n.AsSequence()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, n.Errorf("an empty list: remove the key")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, err := it.AsString()
		if err != nil {
			return nil, err
		}
		if err := checkName(s); err != nil {
			return nil, at(it, err)
		}
		if seen[s] {
			return nil, it.Errorf("%s is listed twice", quote(s))
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, nil
}

func yamlSources(n *strictyaml.Node) (map[pkgid.Manager][]Source, error) {
	pairs, err := n.AsMapping()
	if err != nil {
		return nil, err
	}
	if len(pairs) == 0 {
		return nil, n.Errorf("no sources: add one or remove the key")
	}
	out := make(map[pkgid.Manager][]Source, len(pairs))
	for _, pair := range pairs {
		key := pair.Key.Raw()
		m := pkgid.Manager(key)
		if !pkgid.Known(m) {
			if pkgid.Reserved(m) {
				return nil, at(pair.Key, pkgid.CheckID(m, "x")) // names the reason
			}
			return nil, strictyaml.UnknownKey(pair.Key, managerKeys())
		}
		var variants []*strictyaml.Node
		switch v := pair.Value; v.Kind() {
		case strictyaml.Mapping:
			variants = []*strictyaml.Node{v}
		case strictyaml.Sequence:
			variants = v.Items()
			if len(variants) == 0 {
				return nil, v.Errorf("an empty list: give at least one source or remove the key")
			}
		default:
			return nil, v.Errorf("expected a source ({id: ...}) or a list of them")
		}
		list := make([]Source, 0, len(variants))
		for _, vn := range variants {
			s, err := yamlSource(m, vn)
			if err != nil {
				return nil, err
			}
			list = append(list, s)
		}
		out[m] = list
	}
	return out, nil
}

func yamlSource(m pkgid.Manager, n *strictyaml.Node) (Source, error) {
	var s Source
	if err := n.CheckKeys(sourceKeys...); err != nil {
		return s, err
	}
	for _, pair := range n.Pairs() {
		v := pair.Value
		var err error
		switch pair.Key.Raw() {
		case "id":
			if s.ID, err = v.AsString(); err != nil {
				return s, err
			}
			if err := pkgid.CheckID(m, s.ID); err != nil {
				return s, at(v, err)
			}
			if reason, denied := pkgid.Denied(m, s.ID); denied {
				return s, v.Errorf("%s id %s is on envmgr's deny list: %s", m, quote(s.ID), reason)
			}
		case "bucket":
			if m != pkgid.Scoop {
				return s, pair.Key.Errorf("bucket is for scoop only, not %s", m)
			}
			if s.Bucket, err = v.AsString(); err != nil {
				return s, err
			}
			if err := pkgid.CheckBucket(s.Bucket); err != nil {
				return s, at(v, err)
			}
			if !allowedBuckets[s.Bucket] {
				return s, v.Errorf("scoop bucket %s is not allowed in a catalog: use main or extras", quote(s.Bucket))
			}
		case "binaries":
			if s.Binaries, err = yamlBinaries(v); err != nil {
				return s, err
			}
		case "when":
			if s.When, err = yamlWhen(v); err != nil {
				return s, err
			}
		case "requires":
			tokens, err := v.AsStrings()
			if err != nil {
				return s, err
			}
			if u := unknownRequires(tokens); len(u) > 0 {
				return s, v.Errorf("unknown requires %s: this envmgr knows no requires tokens (a newer envmgr may support it)", quoteList(u))
			}
			// No token is known, so a valid list is empty: nothing to keep.
		case "sharedWith":
			if s.SharedWith, err = yamlNames(v); err != nil {
				return s, err
			}
		}
	}
	if n.Get("id") == nil {
		return s, n.Errorf("the key \"id\" is required")
	}
	if m == pkgid.Scoop && n.Get("bucket") == nil {
		return s, n.Errorf("a scoop source needs a bucket (main or extras)")
	}
	if err := checkSource(m, s); err != nil {
		return s, at(n, err)
	}
	return s, nil
}

func yamlWhen(n *strictyaml.Node) (When, error) {
	var w When
	if err := n.CheckKeys(whenKeys...); err != nil {
		return w, err
	}
	pairs := n.Pairs()
	if len(pairs) == 0 {
		return w, n.Errorf("when is empty: remove it, or give os, arch, distro or minVersion")
	}
	for _, pair := range pairs {
		v := pair.Value
		var err error
		switch pair.Key.Raw() {
		case "os":
			w.OS, err = v.AsStrings()
		case "arch":
			w.Arch, err = v.AsStrings()
		case "distro":
			w.Distro, err = v.AsStrings()
		case "minVersion":
			w.MinVersion, err = yamlMinVersion(v)
		}
		if err != nil {
			return w, err
		}
	}
	if err := checkWhen(w); err != nil {
		return w, at(n, err)
	}
	return w, nil
}

func yamlMinVersion(n *strictyaml.Node) (map[string]string, error) {
	pairs, err := n.AsMapping()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		s, err := pair.Value.AsString()
		if err != nil {
			return nil, err
		}
		out[pair.Key.Raw()] = s
	}
	return out, nil
}

func yamlManuals(n *strictyaml.Node) ([]Manual, error) {
	items, err := n.AsSequence()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, n.Errorf("an empty list: add an entry or remove the key")
	}
	out := make([]Manual, 0, len(items))
	for _, it := range items {
		e, err := yamlManual(it)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func yamlManual(n *strictyaml.Node) (Manual, error) {
	var e Manual
	if err := n.CheckKeys(manualKeys...); err != nil {
		return e, err
	}
	for _, pair := range n.Pairs() {
		v := pair.Value
		var err error
		switch pair.Key.Raw() {
		case "when":
			if e.When, err = yamlWhen(v); err != nil {
				return e, err
			}
		case "note":
			if e.Note, err = v.AsString(); err != nil {
				return e, err
			}
			if err := checkText("note", e.Note, MaxNote, true); err != nil {
				return e, at(v, err)
			}
		case "url":
			if e.URL, err = v.AsString(); err != nil {
				return e, err
			}
			if e.URL == "" {
				return e, v.Errorf("empty: give a URL or remove the key")
			}
			if err := checkURL(e.URL); err != nil {
				return e, at(v, err)
			}
		}
	}
	if n.Get("note") == nil {
		return e, n.Errorf("the key \"note\" is required")
	}
	if err := checkManual(e); err != nil {
		return e, at(n, err)
	}
	return e, nil
}
