// Package profileops holds the profile writes that commands and the setup
// wizard share: set a literal, point a variable at a secret reference, give a
// profile a config-server source and check it once, and save an API key.
// The commands `envmgr set`, `secrets ref`, `profile add --from-config` and
// `config login` call these functions; the wizard calls the same ones (plan
// phase 3, section 3.3).
//
// Every write is one read-modify-write under the profile store lock. The
// safety rules stay where they were: names are validated (CheckNames,
// reserved ENVMGR_ prefix included), a profile written from another machine
// refuses a secret reference unless the caller accepted its values, and an
// API key is only ever stored in the OS credential store (never in a profile,
// never printed). Messages that only one command prints stay in that
// command.
package profileops

import (
	"errors"
	"fmt"
	"slices"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// CheckNames validates a profile name and a variable name for a write: the
// profile name rules, the variable name rules and the reserved ENVMGR_
// prefix. The messages are those of `envmgr set` and `envmgr secrets ref`.
func CheckNames(name, key string) error {
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q (letters, digits, '_', '.', '-'; must start with a letter or digit)", name)
	}
	if !profile.ValidVar(key) {
		return fmt.Errorf("invalid variable name %q (letters, digits and '_'; must not start with a digit)", key)
	}
	if shell.Reserved(key) {
		return fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", key)
	}
	return nil
}

// Previous is what a write to one variable replaces: literal names and secret
// references (names sorted).
type Previous struct {
	Literals []string
	Refs     []profile.ReplacedRef
}

// Empty reports whether the write replaces nothing.
func (p Previous) Empty() bool { return len(p.Literals) == 0 && len(p.Refs) == 0 }

// SameNames reports whether p and o name the same literals and references
// (what the references point to is not compared).
func (p Previous) SameNames(o Previous) bool {
	return slices.Equal(p.Literals, o.Literals) && slices.Equal(refNames(p.Refs), refNames(o.Refs))
}

func refNames(refs []profile.ReplacedRef) []string {
	names := make([]string, len(refs))
	for i, r := range refs {
		names[i] = r.Name
	}
	return names
}

// ReplacedByLiteral is what SetLiteral replaces in p for key: the literal key
// itself when it exists, and every reference of the same name in any case.
// Literals differing only by case stay (Unix variables).
func ReplacedByLiteral(p profile.Profile, key string) Previous {
	var was Previous
	if _, ok := p.Vars[key]; ok {
		was.Literals = []string{key}
	}
	_, refs := p.SameVariable(key)
	for _, k := range refs {
		was.Refs = append(was.Refs, profile.ReplacedRef{Name: k, Ref: p.Secrets[k]})
	}
	return was
}

// ReplacedByReference is what SaveReference replaces in p for key: every
// literal and reference of the same name in any case.
func ReplacedByReference(p profile.Profile, key string) Previous {
	literals, refs := p.SameVariable(key)
	was := Previous{Literals: literals}
	for _, k := range refs {
		was.Refs = append(was.Refs, profile.ReplacedRef{Name: k, Ref: p.Secrets[k]})
	}
	return was
}

// Precondition runs under the store lock, right before a write, with the
// profile as it is on disk now (found false: it does not exist yet, and
// current holds only its name). A non-nil error stops the write and is
// returned unchanged.
type Precondition func(current profile.Profile, found bool) error

// ErrChanged: what the write would replace is not what the person confirmed.
var ErrChanged = errors.New("the profile changed since it was shown; nothing was saved")

// LiteralUnchanged allows a SetLiteral only while ReplacedByLiteral(current,
// key) names what expect names (taken when the person confirmed);
// otherwise ErrChanged.
func LiteralUnchanged(key string, expect Previous) Precondition {
	return func(current profile.Profile, _ bool) error {
		if !ReplacedByLiteral(current, key).SameNames(expect) {
			return ErrChanged
		}
		return nil
	}
}

// ReferenceUnchanged is LiteralUnchanged for SaveReference
// (ReplacedByReference).
func ReferenceUnchanged(key string, expect Previous) Precondition {
	return func(current profile.Profile, _ bool) error {
		if !ReplacedByReference(current, key).SameNames(expect) {
			return ErrChanged
		}
		return nil
	}
}

// current reads the profile under the lock for a precondition and for what
// the write replaces.
func current(l profile.Locked, name string) (profile.Profile, bool, error) {
	p, err := l.Get(name)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		return profile.Profile{Name: name}, false, nil
	case err != nil:
		return profile.Profile{}, false, err
	}
	return p, true, nil
}
