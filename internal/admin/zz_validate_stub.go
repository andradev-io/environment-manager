package admin

import (
	"fmt"
	"regexp"
)

// TEMPORARY stand-in from the fix-webhandlers branch: the tokens work
// package adds the real ValidateTokenName (D8). Delete this file when the
// two branches are merged; the build then fails on the duplicate until it
// is gone.

var zzTokenNameRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidateTokenName checks a token name against D8: 1 to 64 characters,
// the first a letter or digit, the rest letters, digits, '.', '_' or '-'.
func ValidateTokenName(name string) error {
	if !zzTokenNameRule.MatchString(name) {
		return fmt.Errorf("%w: use 1 to 64 letters, digits, '.', '_' or '-', starting with a letter or digit", ErrInvalidTokenName)
	}
	return nil
}
