package catalog

import (
	"bytes"
	_ "embed"
	"fmt"
	"sync"
	"time"
)

// The built-in catalog (phase 4 plan, section 5). Its data is
// builtin/packages/*.yaml, one catalog source file per package, and
// builtin/retired.yaml. builtin/index.json is generated from them by Build
// with builtinMeta and committed; only the index is embedded. Regenerate it
// after any change to the data (and raise builtinMeta.Revision, which only
// grows):
//
//	go test ./internal/packages/catalog -run TestBuiltinIndexUpToDate -update
//
// TestBuiltinIndexUpToDate fails while the committed index is stale.
//
//go:embed builtin/index.json
var builtinIndex []byte

// builtinMeta is what Build stamps into builtin/index.json. Fixed values, so
// the index does not depend on when or where it was generated.
var builtinMeta = Meta{
	ID:        "envmgr-builtin",
	Revision:  1,
	Generated: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC),
	Commit:    "",
}

var builtinOnce = sync.OnceValues(func() (*Catalog, error) {
	return parseBuiltin(builtinIndex)
})

// parseBuiltin reads the embedded index through ParseIndex, the same reader
// a downloaded index takes, and refuses any warning.
func parseBuiltin(data []byte) (*Catalog, error) {
	c, warns, err := ParseIndex(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if len(warns) > 0 {
		return nil, fmt.Errorf("%d warnings, the first: %s %s: %s", len(warns), warns[0].Package, warns[0].Source, warns[0].Reason)
	}
	if c.ID != builtinMeta.ID || c.Revision != builtinMeta.Revision {
		return nil, fmt.Errorf("catalog %s revision %d, expected %s revision %d", quote(c.ID), c.Revision, builtinMeta.ID, builtinMeta.Revision)
	}
	return c, nil
}

// Builtin returns the built-in catalog, read from the embedded index through
// ParseIndex. Each call returns a new copy: changing it changes nothing
// else. It panics if the embedded index is invalid or reads with warnings,
// which TestBuiltinIndexUpToDate rules out for every build of envmgr.
func Builtin() *Catalog {
	c, err := builtinOnce()
	if err != nil {
		panic("catalog: the embedded built-in index is invalid: " + err.Error())
	}
	return c.clone()
}

// clone returns a deep copy of c.
func (c *Catalog) clone() *Catalog {
	out := &Catalog{Schema: c.Schema, ID: c.ID, Revision: c.Revision}
	if c.Packages != nil {
		out.Packages = make(map[string]Package, len(c.Packages))
		for name, p := range c.Packages {
			out.Packages[name] = p.clone()
		}
	}
	return out
}
