package configsrc

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Limits on one config-server answer, counted after parsing (names that are
// skipped as invalid, reserved or unsafe do not count). An answer over any of
// them is refused whole: nothing of it is applied and it is never cached. A
// cached copy over them is refused the same way when read.
const (
	// MaxVars is the most variables one answer may hold.
	MaxVars = 512
	// MaxValueBytes is the largest value, in bytes.
	MaxValueBytes = 32 << 10
	// MaxTotalValueBytes is the most bytes all values may hold together.
	MaxTotalValueBytes = 256 << 10
)

// ErrLimits marks an answer (or a cached copy) refused by the limits above.
var ErrLimits = errors.New("over envmgr's limits for config-server variables")

// allowedName reports whether a config server may set the variable: a valid
// name, not the reserved ENVMGR_ prefix, not on the unsafe list.
func allowedName(key string) bool {
	return validVar(key) && !strings.HasPrefix(strings.ToUpper(key), "ENVMGR_") && !Unsafe(key)
}

// checkLimits returns an ErrLimits error when vars break a limit. show turns
// a variable name into the text put in the message (nil shows no name).
func checkLimits(vars map[string]string, show func(string) string) error {
	if len(vars) > MaxVars {
		return fmt.Errorf("%w: %d variables (the limit is %d)", ErrLimits, len(vars), MaxVars)
	}
	names := make([]string, 0, len(vars))
	for k := range vars {
		names = append(names, k)
	}
	sort.Strings(names)
	total := 0
	for _, k := range names {
		n := len(vars[k])
		if n > MaxValueBytes {
			if show == nil {
				return fmt.Errorf("%w: a value of %d bytes (the limit is %d per value)", ErrLimits, n, MaxValueBytes)
			}
			return fmt.Errorf("%w: the value of %q has %d bytes (the limit is %d per value)", ErrLimits, show(k), n, MaxValueBytes)
		}
		total += n
	}
	if total > MaxTotalValueBytes {
		return fmt.Errorf("%w: the values hold %d bytes together (the limit is %d)", ErrLimits, total, MaxTotalValueBytes)
	}
	return nil
}
