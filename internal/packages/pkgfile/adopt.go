package pkgfile

import (
	"bytes"
	"errors"
	"reflect"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
)

// ErrNothingToAdopt is returned by Adopt for a valid file without an origin
// key: it is already judged by its location.
var ErrNothingToAdopt = errors.New("the package file has no origin key; there is nothing to adopt")

// Adopt returns data without its origin line (section 4.4, envmgr packages
// adopt). Every other byte is kept: a BOM, CRLF line ends, comments, a
// missing final line break.
//
// The file must be valid apart from what its origin forbids: a copy to
// which someone added a mapping or binaries (which the origin makes an
// error) can still be adopted, and it is meant to be shown in full first.
// The origin entry must sit on a line of its own in a block mapping at the
// top level: the line may hold spaces, the entry and a comment after it,
// which is removed with the line (it is part of that line, and keeping it
// would mean editing the line rather than removing it). Anything else on the
// line (another key, a flow mapping's brackets or commas, a document marker)
// is refused, as is a file written as one flow mapping: remove the entry by
// hand there.
//
// The result is checked before it is returned: it parses as a Private file,
// has no origin, and means the same as data (same version, description,
// prefer, groups and items, items on the same lines but for the removed
// one). Errors about the file match ErrInvalid; a file without origin gives
// ErrNothingToAdopt.
func Adopt(data []byte) ([]byte, error) {
	doc, err := strictyaml.Parse(data, strictyaml.Options{MaxBytes: MaxBytes})
	if err != nil {
		return nil, err
	}
	before, err := decode(doc, Private, true)
	if err != nil {
		return nil, err
	}
	if before.Origin == nil {
		return nil, ErrNothingToAdopt
	}
	root := doc.Root()
	pr, _ := root.Lookup(keyOrigin)
	line := pr.Key.Line()
	const byHand = "; remove the origin line by hand in an editor"
	if root.Flow() {
		return nil, pr.Key.Errorf("the file is written as one flow mapping ({...}), so the origin entry is not a line of its own%s", byHand)
	}
	start, end, ok := doc.LineRange(line)
	if !ok {
		return nil, pr.Key.Errorf("the origin line could not be found%s", byHand)
	}
	if !onlyEntry(data, doc, start, end, pr) {
		return nil, pr.Key.Errorf("the origin line holds more than the origin entry%s", byHand)
	}

	out := make([]byte, 0, len(data)-(end-start))
	out = append(out, data[:start]...)
	out = append(out, data[end:]...)

	after, err := Parse(out, Private)
	if err != nil {
		return nil, strictyaml.ErrorAt(line, keyOrigin, "the file without its origin line does not read the same (%v)%s", err, byHand)
	}
	if after.Origin != nil || after.Effective != Private {
		return nil, strictyaml.ErrorAt(line, keyOrigin, "the file still has an origin after removing line %d%s", line, byHand)
	}
	if !sameMeaning(before, after, line) {
		return nil, strictyaml.ErrorAt(line, keyOrigin, "removing the origin line would change the rest of the file%s", byHand)
	}
	return out, nil
}

// onlyEntry reports whether data[start:end] holds spaces, the origin key,
// spaces, ':', spaces, the origin value, spaces, an optional comment and the
// line break, and nothing else.
func onlyEntry(data []byte, doc *strictyaml.Document, start, end int, pr strictyaml.Pair) bool {
	k, v := pr.Key, pr.Value
	ks, ke, vs, ve := k.Offset(), k.End(), v.Offset(), v.End()
	if !(start <= ks && ks < ke && ke <= vs && vs < ve && ve <= end) {
		return false
	}
	if !spaces(data[start:ks]) {
		return false
	}
	gap := bytes.TrimLeft(data[ke:vs], " ")
	if len(gap) == 0 || gap[0] != ':' || !spaces(gap[1:]) {
		return false
	}
	lineEnd := end // just before the line break
	if lineEnd > ve && data[lineEnd-1] == '\n' {
		lineEnd--
		if lineEnd > ve && data[lineEnd-1] == '\r' {
			lineEnd--
		}
	}
	rest := bytes.TrimLeft(data[ve:lineEnd], " ")
	if len(rest) == 0 {
		return true
	}
	// a comment: the one the scanner found where rest starts, running to the
	// end of the line
	at := lineEnd - len(rest)
	for _, c := range doc.Comments() {
		if c.Offset == at && c.End == lineEnd {
			return true
		}
	}
	return false
}

func spaces(b []byte) bool {
	for _, c := range b {
		if c != ' ' {
			return false
		}
	}
	return true
}

// sameMeaning compares two files except their origin and policy; items of b
// after line removed are one line higher.
func sameMeaning(a, b *File, removed int) bool {
	if a.Version != b.Version || a.Description != b.Description || !reflect.DeepEqual(a.Prefer, b.Prefer) {
		return false
	}
	if len(a.Groups) != len(b.Groups) {
		return false
	}
	for i := range a.Groups {
		ga, gb := a.Groups[i], b.Groups[i]
		if ga.Name != gb.Name || len(ga.Items) != len(gb.Items) {
			return false
		}
		for j := range ga.Items {
			x, y := ga.Items[j], gb.Items[j]
			if x.Line == removed {
				return false
			}
			if x.Line > removed {
				x.Line--
			}
			if !reflect.DeepEqual(x, y) {
				return false
			}
		}
	}
	return true
}
