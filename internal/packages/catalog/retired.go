package catalog

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
)

// RetiredSchema is the only retired-list schema this envmgr reads.
const RetiredSchema = 1

// ParseRetired reads a retired-name list strictly (section 4.3; in the
// catalog repo policy/retired.yaml):
//
//	schema: 1
//	retired:
//	  - {name: oldtool, reason: abandoned upstream}
//
// Both keys are required and no other key is allowed; retired may be an
// empty list. Every name must be a valid package name and is listed once;
// every reason is required one-line display text of at most 500 characters.
// Errors name the line and key and match ErrInvalidSource and
// strictyaml.ErrInvalid. The result is never nil.
func ParseRetired(data []byte) ([]Retired, error) {
	out, err := parseRetired(data)
	if err != nil {
		return nil, &sourceError{file: "retired list", err: err}
	}
	return out, nil
}

func parseRetired(data []byte) ([]Retired, error) {
	doc, err := strictyaml.Parse(data, strictyaml.Options{MaxBytes: strictyaml.MaxBytesNormal})
	if err != nil {
		return nil, err
	}
	root := doc.Root()
	if _, err := root.AsMapping(); err != nil {
		return nil, err
	}
	n := root.Get("schema")
	if n == nil {
		return nil, root.Errorf("the key \"schema\" is required (schema: %d)", RetiredSchema)
	}
	v, err := n.AsInt(1, 1<<31-1)
	if err != nil {
		return nil, err
	}
	if v != RetiredSchema {
		return nil, n.Errorf("schema %d is not supported by this envmgr (it reads schema %d); a newer envmgr may support it", v, RetiredSchema)
	}
	if err := root.CheckKeys("schema", "retired"); err != nil {
		return nil, err
	}
	list := root.Get("retired")
	if list == nil {
		return nil, root.Errorf("the key \"retired\" is required (retired: [] for none)")
	}
	items, err := list.AsSequence()
	if err != nil {
		return nil, err
	}
	out := make([]Retired, 0, len(items))
	firstLine := map[string]int{}
	for _, it := range items {
		if err := it.CheckKeys("name", "reason"); err != nil {
			return nil, err
		}
		var r Retired
		nameNode, reasonNode := it.Get("name"), it.Get("reason")
		if nameNode == nil {
			return nil, it.Errorf("the key \"name\" is required")
		}
		if reasonNode == nil {
			return nil, it.Errorf("the key \"reason\" is required")
		}
		if r.Name, err = nameNode.AsString(); err != nil {
			return nil, err
		}
		if err := checkName(r.Name); err != nil {
			return nil, at(nameNode, err)
		}
		if line, dup := firstLine[r.Name]; dup {
			return nil, nameNode.Errorf("%s is listed twice (first at line %d)", quote(r.Name), line)
		}
		firstLine[r.Name] = nameNode.Line()
		if r.Reason, err = reasonNode.AsString(); err != nil {
			return nil, err
		}
		if err := checkText("reason", r.Reason, MaxNote, true); err != nil {
			return nil, at(reasonNode, err)
		}
		out = append(out, r)
	}
	return out, nil
}
