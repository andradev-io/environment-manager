package shell

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// State variable names kept in the shell's environment.
const (
	EnvProfile = "ENVMGR_PROFILE"
	EnvVars    = "ENVMGR_VARS"
	PrevPrefix = "ENVMGR_PREV_"
	// EnvPinned is "1" in a session that chose its profile itself (use, TUI):
	// such a session ignores the machine-wide selection until `envmgr follow`.
	EnvPinned = "ENVMGR_PINNED"
	// EnvRev is the profile.Revision of the profile as this session applied
	// it: a different one in the store means the values are out of date.
	EnvRev = "ENVMGR_REV"
)

// Pinned reports whether the session read through lookup is pinned
// (ENVMGR_PINNED set to anything but "" or "0").
func Pinned(lookup LookupFunc) bool {
	v, ok := lookup(EnvPinned)
	v = strings.TrimSpace(v)
	return ok && v != "" && v != "0"
}

// reservedPrefix marks variables owned by envmgr; profiles may not set them.
const reservedPrefix = "ENVMGR_"

// Reserved reports whether name belongs to envmgr's own namespace (ENVMGR_*,
// case-insensitive because Windows environment names are).
func Reserved(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), reservedPrefix)
}

// LookupFunc reads one environment variable (os.LookupEnv semantics).
type LookupFunc func(string) (string, bool)

// OSLookup reads the current process environment.
var OSLookup LookupFunc = os.LookupEnv

// Op is one environment change: set Name to Value, or unset it.
type Op struct {
	Name  string
	Value string
	Unset bool
	// From names a variable that holds Value inside the shell: bash and zsh code
	// copies it from there and writes Value only when that variable is not set.
	// Set only for a Git Bash or MSYS2 session (see msysRewrites).
	From string
}

// msysHost: only on Windows can MSYS rewrite what envmgr reads.
var msysHost = runtime.GOOS == "windows"

// msysRewrites: Git Bash and MSYS2 (which set MSYSTEM) hand a native program
// such as envmgr their variables with Unix paths rewritten ("/usr/bin:/c/x"
// arrives as "C:\...;C:\x"), so a value envmgr read must not be written back
// as it arrived.
func msysRewrites(lookup LookupFunc) bool {
	v, _ := lookup("MSYSTEM")
	return msysHost && v != ""
}

// copyOp sets name to value, which the shell already holds in from.
func copyOp(lookup LookupFunc, name, from, value string) Op {
	o := setOp(name, value)
	if msysRewrites(lookup) {
		o.From = from
	}
	return o
}

func setOp(name, value string) Op { return Op{Name: name, Value: value} }
func unsetOp(name string) Op      { return Op{Name: name, Unset: true} }

// State is the activation state found in an environment.
type State struct {
	Profile string   // active profile name, "" when none
	Vars    []string // variables set by the active profile (validated, sorted, unique)
}

// Active reports whether a profile is active (or left variables to restore).
func (s State) Active() bool { return s.Profile != "" || len(s.Vars) > 0 }

// ReadState reads ENVMGR_PROFILE / ENVMGR_VARS. Names in ENVMGR_VARS that are
// not valid variable names are dropped: they are never embedded in shell code.
func ReadState(lookup LookupFunc) State {
	st := State{}
	st.Profile, _ = lookup(EnvProfile)
	raw, _ := lookup(EnvVars)
	seen := map[string]bool{}
	for _, n := range strings.Split(raw, ",") {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] || !profile.ValidVar(n) || Reserved(n) {
			continue
		}
		seen[n] = true
		st.Vars = append(st.Vars, n)
	}
	sort.Strings(st.Vars)
	return st
}

// restoreOps returns the ops that undo st: each managed variable gets its
// backed-up value back (or is unset when it had none) and the backups are removed.
func restoreOps(lookup LookupFunc, st State) []Op {
	ops := []Op{}
	for _, n := range st.Vars {
		if prev, ok := lookup(PrevPrefix + n); ok {
			ops = append(ops, copyOp(lookup, n, PrevPrefix+n, prev))
		} else {
			ops = append(ops, unsetOp(n))
		}
		ops = append(ops, unsetOp(PrevPrefix+n))
	}
	return ops
}

// UseOps returns the changes that activate p in an environment read through
// lookup: undo the active profile (if any), back up and set p's variables, and
// record the new state. The session is pinned (ENVMGR_PINNED=1): it no longer
// follows the machine-wide selection.
//
// On Windows environment names are case-insensitive (see useOps).
func UseOps(lookup LookupFunc, p profile.Profile) ([]Op, error) {
	return useOps(lookup, p, true, foldNames)
}

// FollowUseOps is UseOps for a session that follows the machine-wide selection
// (envmgr sync / follow): same changes, but ENVMGR_PINNED is removed instead of set.
func FollowUseOps(lookup LookupFunc, p profile.Profile) ([]Op, error) {
	return useOps(lookup, p, false, foldNames)
}

// foldNames: the process environment compares names case-insensitively.
var foldNames = runtime.GOOS == "windows"

// useOps builds the activation ops. With fold (Windows), a profile variable
// matching a managed one in any case is that variable: it is backed up from
// the managed backup, never from the active profile's value, and keeps the
// managed spelling, so a case-sensitive shell on Windows (Git Bash) does not
// end up with two variables. A profile with two names differing only by case
// is refused then; without fold they are distinct variables.
func useOps(lookup LookupFunc, p profile.Profile, pin, fold bool) ([]Op, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	key := nameKey(fold)
	names, err := profileVarNames(p, key)
	if err != nil {
		return nil, err
	}
	st := ReadState(lookup)
	managed := managedSpellings(st.Vars, key)

	ops := restoreOps(lookup, st)
	emitted := make([]string, 0, len(names))
	for _, n := range names {
		name, isManaged := managed[key(n)]
		if !isManaged {
			name = n
		}
		ops = append(ops, backupOp(lookup, name, isManaged), setOp(name, p.Vars[n]))
		emitted = append(emitted, name)
	}
	sort.Strings(emitted)
	ops = append(ops, setOp(EnvProfile, p.Name), setOp(EnvRev, p.Revision()))
	if len(emitted) > 0 {
		ops = append(ops, setOp(EnvVars, strings.Join(emitted, ",")))
	} else {
		ops = append(ops, unsetOp(EnvVars))
	}
	if pin {
		ops = append(ops, setOp(EnvPinned, "1"))
	} else {
		ops = append(ops, unsetOp(EnvPinned))
	}
	return ops, nil
}

// nameKey returns the function that maps a variable name to its identity in
// the environment.
func nameKey(fold bool) func(string) string {
	if fold {
		return strings.ToUpper
	}
	return func(s string) string { return s }
}

// profileVarNames returns p's variable names, sorted, refusing reserved names
// and two names that are one variable under key.
func profileVarNames(p profile.Profile, key func(string) string) ([]string, error) {
	names := make([]string, 0, len(p.Vars))
	for n := range p.Vars {
		if Reserved(n) {
			return nil, fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", n)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]string{}
	for _, n := range names {
		if other, dup := seen[key(n)]; dup {
			return nil, fmt.Errorf("profile %q sets %q and %q, which are one variable on Windows (environment names are case-insensitive there); remove one with \"envmgr unset %s <VAR>\"", p.Name, other, n, p.Name)
		}
		seen[key(n)] = n
	}
	return names, nil
}

// managedSpellings maps each managed variable's key to the spelling the
// active profile used (the first one when several share a key).
func managedSpellings(vars []string, key func(string) string) map[string]string {
	out := map[string]string{}
	for _, n := range vars {
		if _, ok := out[key(n)]; !ok {
			out[key(n)] = n
		}
	}
	return out
}

// backupOp records the value name has once the active profile is undone: its
// backup when the active profile manages it, else its current value.
func backupOp(lookup LookupFunc, name string, managed bool) Op {
	source := name
	if managed {
		source = PrevPrefix + name
	}
	if v, ok := lookup(source); ok {
		// From name, not source: by now the restore has given name that value
		// back and removed the old backup.
		return copyOp(lookup, PrevPrefix+name, name, v)
	}
	return unsetOp(PrevPrefix + name)
}

// DeactivateOps returns the changes that undo the active profile and clear the
// state variables (ENVMGR_PINNED included, so the session follows the
// machine-wide selection again). It returns no ops when nothing is active.
func DeactivateOps(lookup LookupFunc) []Op {
	st := ReadState(lookup)
	if !st.Active() {
		return nil
	}
	ops := restoreOps(lookup, st)
	return append(ops, unsetOp(EnvProfile), unsetOp(EnvRev), unsetOp(EnvVars), unsetOp(EnvPinned))
}

// UnpinOps returns the op that clears ENVMGR_PINNED (none when not pinned).
func UnpinOps(lookup LookupFunc) []Op {
	if _, ok := lookup(EnvPinned); !ok {
		return nil
	}
	return []Op{unsetOp(EnvPinned)}
}

// Apply applies ops to an environment map (used by tests and simulations).
func Apply(env map[string]string, ops []Op) {
	for _, o := range ops {
		if o.Unset {
			delete(env, o.Name)
		} else {
			env[o.Name] = o.Value
		}
	}
}

// MapLookup adapts a map to a LookupFunc.
func MapLookup(env map[string]string) LookupFunc {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

// Use renders the shell code that activates p.
func Use(k Kind, lookup LookupFunc, p profile.Profile) (string, error) {
	ops, err := UseOps(lookup, p)
	if err != nil {
		return "", err
	}
	return Render(k, ops)
}

// Deactivate renders the shell code that undoes the active profile ("" when none).
func Deactivate(k Kind, lookup LookupFunc) (string, error) {
	return Render(k, DeactivateOps(lookup))
}

// FollowUse renders the shell code that activates p for a session following
// the machine-wide selection (no pin; see FollowUseOps).
func FollowUse(k Kind, lookup LookupFunc, p profile.Profile) (string, error) {
	ops, err := FollowUseOps(lookup, p)
	if err != nil {
		return "", err
	}
	return Render(k, ops)
}
