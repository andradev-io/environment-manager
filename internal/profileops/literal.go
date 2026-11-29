package profileops

import "github.com/andradev-io/environment-manager/internal/profile"

// LiteralOptions tune SetLiteral.
type LiteralOptions struct {
	// Check, when set, runs under the lock before the write (see
	// LiteralUnchanged).
	Check Precondition
}

// SetLiteral sets key to value in the profile (created when missing) and
// returns the secret references it replaced (the same name in any case),
// read under the same lock as the write. The value is stored as plain text
// in the profile file. A profile written from another machine keeps its
// mark (store.SetVar).
func SetLiteral(store *profile.Store, name, key, value string, opts LiteralOptions) ([]profile.ReplacedRef, error) {
	if err := CheckNames(name, key); err != nil {
		return nil, err
	}
	var replaced []profile.ReplacedRef
	err := store.WithLock(func(l profile.Locked) error {
		if opts.Check != nil {
			p, found, err := current(l, name)
			if err != nil {
				return err
			}
			if err := opts.Check(p, found); err != nil {
				return err
			}
		}
		var err error
		replaced, err = l.SetVarReplacing(name, key, value)
		return err
	})
	if err != nil {
		return nil, err
	}
	return replaced, nil
}
