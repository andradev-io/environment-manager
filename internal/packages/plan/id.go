package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
)

// canonicalVersion starts every encoding, so a later change of the encoding
// can never give an old id.
const canonicalVersion = "envmgr-action-v1"

// Canonical encodes the action's kind and every field of its payload,
// unambiguously (each string and list is length-prefixed, each field
// tagged). An unknown kind, or a kind without its payload, is an error: an
// action that cannot be fully encoded must never get an id that could be
// approved.
func (a Action) Canonical() ([]byte, error) {
	var e encoder
	e.str("v", canonicalVersion)
	e.str("kind", string(a.Kind))
	switch a.Kind {
	case ActionCommand:
		if a.Command == nil {
			return nil, fmt.Errorf("action %q has no command", a.Kind)
		}
		encodeCommand(&e, a.Command)
	default:
		return nil, fmt.Errorf("unknown action kind %q", a.Kind)
	}
	return e.buf.Bytes(), nil
}

// encodeCommand writes every field of manager.Command. The reflection test
// fails when Command gains a field this does not write.
func encodeCommand(e *encoder, c *manager.Command) {
	e.str("path", c.Path)
	e.list("args", c.Args)
	e.list("env", c.Env)
	e.boolean("elevate", c.Elevate)
	e.list("notes", c.Notes)
}

// ID is the sha256 (hex) over the Canonical encoding of every action, in
// entry order, each with its entry name. It is "" when an action cannot be
// encoded (an unknown kind): an empty id never matches a stored one.
func (p Plan) ID() string {
	var e encoder
	e.str("plan", "envmgr-plan-v1")
	for _, en := range p.Entries {
		if en.Action == nil {
			continue
		}
		c, err := en.Action.Canonical()
		if err != nil {
			return ""
		}
		e.str("entry", en.Name)
		e.bytes("action", c)
	}
	sum := sha256.Sum256(e.buf.Bytes())
	return hex.EncodeToString(sum[:])
}

type encoder struct{ buf bytes.Buffer }

func (e *encoder) uvarint(n uint64) {
	var b [binary.MaxVarintLen64]byte
	e.buf.Write(b[:binary.PutUvarint(b[:], n)])
}

func (e *encoder) bytes(tag string, v []byte) {
	e.uvarint(uint64(len(tag)))
	e.buf.WriteString(tag)
	e.uvarint(uint64(len(v)))
	e.buf.Write(v)
}

func (e *encoder) str(tag, v string) { e.bytes(tag, []byte(v)) }

func (e *encoder) list(tag string, v []string) {
	e.uvarint(uint64(len(tag)))
	e.buf.WriteString(tag)
	e.uvarint(uint64(len(v)))
	for _, s := range v {
		e.uvarint(uint64(len(s)))
		e.buf.WriteString(s)
	}
}

func (e *encoder) boolean(tag string, v bool) {
	b := []byte{0}
	if v {
		b[0] = 1
	}
	e.bytes(tag, b)
}
