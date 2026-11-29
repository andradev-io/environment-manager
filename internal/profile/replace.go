package profile

// ReplacedRef is a secret reference that SetVarReplacing removed: its name
// (which may differ from the literal's in case) and what it pointed to.
type ReplacedRef struct {
	Name string
	Ref  SecretRef
}

// SetVarReplacing is SetVar that also returns the secret references the
// literal replaced (the same name in any case, sorted by name), read under
// the same lock as the write.
func (s *Store) SetVarReplacing(name, key, value string) ([]ReplacedRef, error) {
	var replaced []ReplacedRef
	err := s.WithLock(func(l Locked) error {
		var err error
		replaced, err = l.SetVarReplacing(name, key, value)
		return err
	})
	return replaced, err
}

// SetVarReplacing is Store.SetVarReplacing without taking the lock. On an
// error nothing is returned as replaced.
func (l Locked) SetVarReplacing(name, key, value string) ([]ReplacedRef, error) {
	pr, err := l.getOrNew(name)
	if err != nil {
		return nil, err
	}
	var replaced []ReplacedRef
	_, refs := pr.SameVariable(key)
	for _, k := range refs {
		replaced = append(replaced, ReplacedRef{Name: k, Ref: pr.Secrets[k]})
	}
	if err := l.SetVar(name, key, value); err != nil {
		return nil, err
	}
	return replaced, nil
}
