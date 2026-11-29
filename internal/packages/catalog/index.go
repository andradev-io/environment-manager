package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// Index limits of section 4.5, and the nesting limit this reader adds.
const (
	MaxIndexBytes = 8 << 20
	MaxPackages   = 20000
	// SchemaVersion is the only index schema this reader understands.
	SchemaVersion = 1
	// maxDepth bounds JSON nesting anywhere in the index, unknown fields
	// included. A schema 1 index nests about 8 levels deep.
	maxDepth = 64
	// maxIntDigits bounds integer literals so they fit an int64.
	maxIntDigits = 18
)

// ErrInvalidIndex is matched (errors.Is) by every error ParseIndex returns
// for an index it rejects as a whole.
var ErrInvalidIndex = errors.New("invalid catalog index")

type indexError struct{ msg string }

func (e *indexError) Error() string        { return "invalid catalog index: " + e.msg }
func (e *indexError) Is(target error) bool { return target == ErrInvalidIndex }

func reject(format string, a ...any) error {
	return &indexError{msg: fmt.Sprintf(format, a...)}
}

// ParseIndex reads a built catalog index (section 4.5). It is tolerant
// where the plan says so and strict everywhere else:
//
//   - The whole file is rejected (an error matching ErrInvalidIndex) when it
//     is larger than 8 MiB, is not valid UTF-8, is not one JSON object with
//     nothing after it, has a duplicate key in any object, nests deeper than
//     64 levels, holds an unpaired UTF-16 surrogate escape, has a missing or
//     unknown schema, a missing or invalid catalog id or revision, no
//     packages object, or more than 20 000 packages.
//   - Unknown fields are ignored. Field names match exactly ("Schema" is an
//     unknown field, not schema).
//   - An unknown manager key in sources is skipped without decoding its
//     value; the package's NeedsNewer says so.
//   - An invalid package (name, type, text, URL, binaries) is skipped with
//     a warning. An invalid or denied source variant skips every variant of
//     that manager for the package (first match wins, so a partial list
//     could pick a different variant); an invalid manual entry is skipped
//     alone. Packages whose names are lookalikes of each other are all
//     skipped.
//   - An unknown requires token skips its source list, manual entry or
//     package with a warning, and is recorded in NeedsNewer. A package
//     skipped for that reason stays in the catalog with only its name and
//     NeedsNewer, so a plan can say it needs a newer envmgr.
//
// It never panics. Warnings are ordered by package name.
func ParseIndex(r io.Reader) (*Catalog, []Warning, error) {
	if r == nil {
		return nil, nil, reject("no input")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxIndexBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read catalog index: %w", err)
	}
	if len(data) > MaxIndexBytes {
		return nil, nil, reject("larger than %d bytes", MaxIndexBytes)
	}
	if !utf8.Valid(data) {
		return nil, nil, reject("not valid UTF-8")
	}
	if err := walkJSON(data); err != nil {
		return nil, nil, err
	}
	if err := checkEscapes(data); err != nil {
		return nil, nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, reject("not a JSON object")
	}

	c := &Catalog{}
	schemaRaw, ok := top["schema"]
	if !ok {
		return nil, nil, reject("no schema")
	}
	if n, ok := parseInt(schemaRaw); !ok || n != SchemaVersion {
		return nil, nil, reject("schema %s is not supported by this envmgr (it reads schema %d); update envmgr", quote(string(schemaRaw)), SchemaVersion)
	}
	c.Schema = SchemaVersion

	idRaw, ok := top["catalog"]
	if !ok {
		return nil, nil, reject("no catalog id")
	}
	id, err := asString(idRaw)
	if err != nil || !pkgid.ValidName(id) {
		shown := quote(string(idRaw)) // not a JSON string: its raw text
		if err == nil {
			shown = quote(id) // a string: quoted once, not with its JSON quotes again
		}
		return nil, nil, reject("catalog id %s is not valid: use 1-64 lower-case letters, digits, '.', '_' and '-'", shown)
	}
	c.ID = id

	revRaw, ok := top["revision"]
	if !ok {
		return nil, nil, reject("no revision")
	}
	rev, ok := parseInt(revRaw)
	if !ok || rev < 1 {
		return nil, nil, reject("revision %s is not a positive integer", quote(string(revRaw)))
	}
	c.Revision = rev

	pkgsRaw, ok := top["packages"]
	if !ok {
		return nil, nil, reject("no packages")
	}
	pkgs, err := asObject(pkgsRaw)
	if err != nil {
		return nil, nil, reject("packages is not an object")
	}
	if len(pkgs) > MaxPackages {
		return nil, nil, reject("%d packages, more than %d", len(pkgs), MaxPackages)
	}

	names := make([]string, 0, len(pkgs))
	for name := range pkgs {
		names = append(names, name)
	}
	sort.Strings(names)

	var warns []Warning
	c.Packages = make(map[string]Package, len(pkgs))
	for _, name := range names {
		if err := checkName(name); err != nil {
			warns = append(warns, Warning{Package: quote(name), Reason: "package skipped: " + err.Error()})
			continue
		}
		p, keep, w := parsePackage(name, pkgs[name])
		warns = append(warns, w...)
		if keep {
			c.Packages[name] = p
		}
	}
	warns = append(warns, dropLookalikes(c.Packages)...)
	sort.SliceStable(warns, func(i, j int) bool { return warns[i].Package < warns[j].Package })
	return c, warns, nil
}

// dropLookalikes removes every package whose name equals another's after
// removing '.', '_' and '-', and returns a warning for each.
func dropLookalikes(pkgs map[string]Package) []Warning {
	byFold := map[string][]string{}
	for name := range pkgs {
		f := fold(name)
		byFold[f] = append(byFold[f], name)
	}
	var warns []Warning
	for _, group := range byFold {
		if len(group) < 2 {
			continue
		}
		sort.Strings(group)
		for _, name := range group {
			delete(pkgs, name)
			warns = append(warns, Warning{Package: name, Reason: "package skipped: its name is a lookalike of " + joinOthers(group, name)})
		}
	}
	return warns
}

func joinOthers(group []string, self string) string {
	var others []string
	for _, n := range group {
		if n != self {
			others = append(others, n)
		}
	}
	return quoteList(others)
}

// parsePackage decodes and checks one package. keep is false when the
// package is skipped entirely.
func parsePackage(name string, raw json.RawMessage) (p Package, keep bool, warns []Warning) {
	skip := func(reason string) (Package, bool, []Warning) {
		return Package{}, false, append(warns, Warning{Package: name, Reason: "package skipped: " + reason})
	}
	obj, err := asObject(raw)
	if err != nil {
		return skip("not an object")
	}
	p.Name = name

	if r, ok := obj["requires"]; ok {
		tokens, err := asStringList(r)
		if err != nil {
			return skip("requires: " + err.Error())
		}
		if unknown := unknownRequires(tokens); len(unknown) > 0 {
			why := "needs a newer envmgr: the package requires " + quoteList(unknown)
			stub := Package{Name: name, NeedsNewer: []string{why}}
			return stub, true, append(warns, Warning{Package: name, Reason: "package skipped: " + why})
		}
	}

	var fieldErr error
	str := func(key string) string {
		v, ok := obj[key]
		if !ok || fieldErr != nil {
			return ""
		}
		s, err := asString(v)
		if err != nil {
			fieldErr = fmt.Errorf("%s: %w", key, err)
		}
		return s
	}
	p.Description = str("description")
	p.Homepage = str("homepage")
	p.Repository = str("repository")
	if fieldErr == nil {
		if v, ok := obj["repository"]; ok && p.Repository == "" && isString(v) {
			fieldErr = errors.New("repository: empty")
		}
	}
	if v, ok := obj["binaries"]; ok && fieldErr == nil {
		p.Binaries, fieldErr = asStringList(v)
		if fieldErr != nil {
			fieldErr = fmt.Errorf("binaries: %w", fieldErr)
		}
	}
	if fieldErr != nil {
		return skip(fieldErr.Error())
	}
	if err := checkPackageFields(p); err != nil {
		return skip(err.Error())
	}

	entries := 0
	if v, ok := obj["sources"]; ok {
		srcs, err := asObject(v)
		if err != nil {
			return skip("sources: not an object")
		}
		keys := make([]string, 0, len(srcs))
		for k := range srcs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			entries++
			m := pkgid.Manager(k)
			if !pkgid.Known(m) {
				// Not decoded: a newer envmgr may give it any shape.
				p.NeedsNewer = append(p.NeedsNewer, "needs a newer envmgr: source "+quote(k)+" is not a manager this envmgr knows")
				continue
			}
			list, newer, err := parseSourceList(m, srcs[k])
			switch {
			case err != nil:
				warns = append(warns, Warning{Package: name, Source: k, Reason: "source skipped: " + err.Error()})
			case newer != "":
				p.NeedsNewer = append(p.NeedsNewer, newer)
				warns = append(warns, Warning{Package: name, Source: k, Reason: "source skipped: " + newer})
			default:
				if p.Sources == nil {
					p.Sources = map[pkgid.Manager][]Source{}
				}
				p.Sources[m] = list
			}
		}
	}

	if v, ok := obj["manual"]; ok {
		items, err := asArray(v)
		if err != nil {
			return skip("manual: not a list")
		}
		for i, item := range items {
			entries++
			e, newer, err := parseManual(item)
			src := fmt.Sprintf("manual %d", i+1)
			switch {
			case err != nil:
				warns = append(warns, Warning{Package: name, Source: src, Reason: "manual entry skipped: " + err.Error()})
			case newer != "":
				p.NeedsNewer = append(p.NeedsNewer, newer)
				warns = append(warns, Warning{Package: name, Source: src, Reason: "manual entry skipped: " + newer})
			default:
				p.Manual = append(p.Manual, e)
			}
		}
	}
	if entries == 0 {
		return skip("no sources and no manual entries")
	}
	return p, true, warns
}

// parseSourceList decodes the variants of one known manager. Any invalid
// variant makes the whole list invalid; any unknown requires token makes it
// need a newer envmgr.
func parseSourceList(m pkgid.Manager, raw json.RawMessage) ([]Source, string, error) {
	items, err := asArray(raw)
	if err != nil {
		return nil, "", errors.New("not a list")
	}
	if len(items) == 0 {
		return nil, "", errors.New("an empty list")
	}
	out := make([]Source, 0, len(items))
	for i, item := range items {
		s, err := parseSource(m, item)
		if err != nil {
			return nil, "", fmt.Errorf("variant %d: %w", i+1, err)
		}
		if unknown := unknownRequires(s.Requires); len(unknown) > 0 {
			return nil, fmt.Sprintf("needs a newer envmgr: %s variant %d requires %s", m, i+1, quoteList(unknown)), nil
		}
		out = append(out, s)
	}
	return out, "", nil
}

func parseSource(m pkgid.Manager, raw json.RawMessage) (Source, error) {
	var s Source
	obj, err := asObject(raw)
	if err != nil {
		return s, errors.New("not an object")
	}
	idRaw, ok := obj["id"]
	if !ok {
		return s, errors.New("no id")
	}
	if s.ID, err = asString(idRaw); err != nil {
		return s, fmt.Errorf("id: %w", err)
	}
	if v, ok := obj["bucket"]; ok {
		if m != pkgid.Scoop {
			return s, fmt.Errorf("bucket is for scoop only, not %s", m)
		}
		if s.Bucket, err = asString(v); err != nil {
			return s, fmt.Errorf("bucket: %w", err)
		}
	}
	if v, ok := obj["binaries"]; ok {
		if s.Binaries, err = asStringList(v); err != nil {
			return s, fmt.Errorf("binaries: %w", err)
		}
	}
	if v, ok := obj["when"]; ok {
		if s.When, err = parseWhen(v); err != nil {
			return s, err
		}
	}
	if v, ok := obj["requires"]; ok {
		if s.Requires, err = asStringList(v); err != nil {
			return s, fmt.Errorf("requires: %w", err)
		}
	}
	// sharedWith is not part of an index: ignored like any unknown field.
	if err := checkSource(m, s); err != nil {
		return s, err
	}
	return s, nil
}

// parseManual decodes one manual entry.
func parseManual(raw json.RawMessage) (Manual, string, error) {
	var e Manual
	obj, err := asObject(raw)
	if err != nil {
		return e, "", errors.New("not an object")
	}
	if v, ok := obj["requires"]; ok {
		tokens, err := asStringList(v)
		if err != nil {
			return e, "", fmt.Errorf("requires: %w", err)
		}
		if unknown := unknownRequires(tokens); len(unknown) > 0 {
			return e, "needs a newer envmgr: a manual entry requires " + quoteList(unknown), nil
		}
	}
	if v, ok := obj["when"]; ok {
		if e.When, err = parseWhen(v); err != nil {
			return e, "", err
		}
	}
	noteRaw, ok := obj["note"]
	if !ok {
		return e, "", errors.New("note is required")
	}
	if e.Note, err = asString(noteRaw); err != nil {
		return e, "", fmt.Errorf("note: %w", err)
	}
	if v, ok := obj["url"]; ok {
		if e.URL, err = asString(v); err != nil {
			return e, "", fmt.Errorf("url: %w", err)
		}
		if e.URL == "" {
			return e, "", errors.New("url: empty")
		}
	}
	if err := checkManual(e); err != nil {
		return e, "", err
	}
	return e, "", nil
}

func parseWhen(raw json.RawMessage) (When, error) {
	var w When
	obj, err := asObject(raw)
	if err != nil {
		return w, errors.New("when: not an object")
	}
	lists := []struct {
		key string
		dst *[]string
	}{{"os", &w.OS}, {"arch", &w.Arch}, {"distro", &w.Distro}}
	for _, l := range lists {
		if v, ok := obj[l.key]; ok {
			if *l.dst, err = asStringList(v); err != nil {
				return w, fmt.Errorf("when: %s: %w", l.key, err)
			}
		}
	}
	if v, ok := obj["minVersion"]; ok {
		mv, err := asObject(v)
		if err != nil {
			return w, errors.New("when: minVersion: not an object")
		}
		w.MinVersion = make(map[string]string, len(mv))
		for k, raw := range mv {
			s, err := asString(raw)
			if err != nil {
				return w, fmt.Errorf("when: minVersion %s: %w", quote(k), err)
			}
			w.MinVersion[k] = s
		}
	}
	if err := checkWhen(w); err != nil {
		return w, err
	}
	return w, nil
}

// JSON helpers. Each checks the value's JSON type first, so that null never
// decodes silently into a zero value.

func firstByte(raw json.RawMessage) byte {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return 0
	}
	return raw[0]
}

func isString(raw json.RawMessage) bool { return firstByte(raw) == '"' }

func asString(raw json.RawMessage) (string, error) {
	if !isString(raw) {
		return "", errors.New("not a string")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", errors.New("not a string")
	}
	return s, nil
}

func asArray(raw json.RawMessage) ([]json.RawMessage, error) {
	if firstByte(raw) != '[' {
		return nil, errors.New("not a list")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errors.New("not a list")
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	return items, nil
}

// asStringList decodes a list of strings; an empty list gives a non-nil
// empty slice.
func asStringList(raw json.RawMessage) ([]string, error) {
	items, err := asArray(raw)
	if err != nil {
		return nil, errors.New("not a list of strings")
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, err := asString(it)
		if err != nil {
			return nil, errors.New("not a list of strings")
		}
		out = append(out, s)
	}
	return out, nil
}

func asObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if firstByte(raw) != '{' {
		return nil, errors.New("not an object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, errors.New("not an object")
	}
	return obj, nil
}

// parseInt reads a non-negative JSON integer literal: digits only, no sign,
// fraction, exponent or leading zero, at most 18 digits (so huge numbers
// never overflow or round).
func parseInt(raw json.RawMessage) (int64, bool) {
	s := string(bytes.TrimSpace(raw))
	if s == "" || len(s) > maxIntDigits {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// walkJSON checks, with a token walk, that data is exactly one JSON object
// and nothing after it, with no duplicate key in any object (encoding/json
// would silently keep the last one) and no nesting deeper than maxDepth.
// Keys are compared after unescaping, so "a" and "a" are duplicates.
func walkJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // huge numbers are tokens, not float overflows
	type frame struct {
		object  bool
		wantKey bool
		keys    map[string]struct{}
	}
	var stack []*frame
	started := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if !started {
				return reject("empty")
			}
			if len(stack) != 0 {
				return reject("not JSON: unexpected end")
			}
			return nil
		}
		if err != nil {
			return reject("not JSON: %v", err)
		}
		if started && len(stack) == 0 {
			return reject("data after the top-level object")
		}
		if !started {
			if d, ok := tok.(json.Delim); !ok || d != '{' {
				return reject("the top level is not a JSON object")
			}
			started = true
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
				if len(stack) >= maxDepth {
					return reject("nested deeper than %d levels", maxDepth)
				}
				f := &frame{object: v == '{', wantKey: v == '{'}
				if f.object {
					f.keys = map[string]struct{}{}
				}
				stack = append(stack, f)
			case '}', ']':
				stack = stack[:len(stack)-1]
			}
		case string:
			if top != nil && top.object && top.wantKey {
				if _, dup := top.keys[v]; dup {
					return reject("duplicate key %s", quote(v))
				}
				top.keys[v] = struct{}{}
				top.wantKey = false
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

// checkEscapes rejects \u escapes that encode an unpaired UTF-16 surrogate,
// which encoding/json would silently turn into U+FFFD. data is valid JSON.
func checkEscapes(data []byte) error {
	in := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if !in {
			if c == '"' {
				in = true
			}
			continue
		}
		switch c {
		case '"':
			in = false
		case '\\':
			if i+1 >= len(data) {
				return reject("not JSON: bad escape")
			}
			i++
			if data[i] != 'u' {
				continue
			}
			r, ok := hex4(data, i+1)
			if !ok {
				return reject("not JSON: bad \\u escape")
			}
			i += 4
			switch {
			case r >= 0xD800 && r <= 0xDBFF:
				if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
					return reject("an unpaired UTF-16 surrogate escape")
				}
				lo, ok := hex4(data, i+3)
				if !ok || lo < 0xDC00 || lo > 0xDFFF {
					return reject("an unpaired UTF-16 surrogate escape")
				}
				i += 6
			case r >= 0xDC00 && r <= 0xDFFF:
				return reject("an unpaired UTF-16 surrogate escape")
			}
		}
	}
	return nil
}

func hex4(data []byte, at int) (rune, bool) {
	if at+4 > len(data) {
		return 0, false
	}
	var r rune
	for _, c := range data[at : at+4] {
		var d byte
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		default:
			return 0, false
		}
		r = r<<4 | rune(d)
	}
	return r, true
}
