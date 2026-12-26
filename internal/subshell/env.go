package subshell

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

const (
	// ownPrefix marks the variables that only the init code uses. They are
	// never inherited (an "envmgr shell" inside another one) and the init
	// code removes them.
	ownPrefix = "ENVMGR_SHELL_"
	// shadowPrefix + NAME holds the value NAME gets after the startup files.
	shadowPrefix = ownPrefix + "SET_"
	// prevPrefix + NAME holds the value NAME had before the profile: the init
	// code makes it the backup again, whatever the startup files did. Absent
	// means NAME had none.
	prevPrefix = ownPrefix + "PREV_"
	// envUserZdotdir is the user's ZDOTDIR while zsh reads the temporary one.
	envUserZdotdir = ownPrefix + "ZDOTDIR"
)

// stateNames are envmgr's state variables that the init code sets again too: a
// startup file that activates another profile must not leave this one's values
// under the other one's name.
var stateNames = []string{shell.EnvProfile, shell.EnvRev, shell.EnvVars, shell.EnvPinned}

// childEnviron applies ops to environ and, with shadows, adds a shadow for each
// name the init code sets again (and, for a profile variable, a shadow of its
// backup); those names are returned. With fold (Windows)
// names compare case-insensitively and the spelling of ops wins, so no variable
// is left under two spellings.
func childEnviron(environ []string, ops []shell.Op, shadows, fold bool) (env, names []string, err error) {
	key := foldKey(fold)
	last := map[string]shell.Op{} // the last op on a name wins
	var order []string
	for _, o := range ops {
		if !profile.ValidVar(o.Name) {
			return nil, nil, fmt.Errorf("invalid variable name %q", o.Name)
		}
		if strings.ContainsRune(o.Value, 0) {
			return nil, nil, fmt.Errorf("value of %s contains a NUL byte", o.Name)
		}
		k := key(o.Name)
		if _, seen := last[k]; !seen {
			order = append(order, k)
		}
		last[k] = o
	}
	for _, e := range environ {
		k := key(execpath.EnvName(e))
		if _, changed := last[k]; changed || strings.HasPrefix(k, ownPrefix) {
			continue
		}
		env = append(env, e)
	}
	for _, k := range order {
		if o := last[k]; !o.Unset {
			env = append(env, o.Name+"="+o.Value)
		}
	}
	if !shadows {
		return env, nil, nil
	}
	managed := managedNames(last[shell.EnvVars])
	for _, n := range managed {
		if o, ok := last[key(shell.PrevPrefix+n)]; ok && !o.Unset {
			env = append(env, prevPrefix+n+"="+o.Value)
		}
	}
	for _, n := range append(managed, stateNames...) {
		if o, ok := last[key(n)]; ok && !o.Unset {
			env = append(env, shadowPrefix+n+"="+o.Value)
			names = append(names, n)
		}
	}
	return env, names, nil
}

// managedNames reads the profile's variable names from the ENVMGR_VARS op,
// checked again (shell.ReadState): they are written into shell code.
func managedNames(vars shell.Op) []string {
	if vars.Unset {
		return nil
	}
	return shell.ReadState(shell.MapLookup(map[string]string{shell.EnvVars: vars.Value})).Vars
}

// zshEnviron points ZDOTDIR at dir and keeps the user's own value, when there
// is one, for the temporary .zshenv.
func zshEnviron(env []string, dir string, fold bool) []string {
	key := foldKey(fold)
	out := make([]string, 0, len(env)+2)
	user, set := "", false
	for _, e := range env {
		if name := execpath.EnvName(e); key(name) == "ZDOTDIR" {
			user, set = strings.TrimPrefix(e[len(name):], "="), true
			continue
		}
		out = append(out, e)
	}
	if set {
		out = append(out, envUserZdotdir+"="+user)
	}
	return append(out, "ZDOTDIR="+dir)
}

func foldKey(fold bool) func(string) string {
	if fold {
		return strings.ToUpper
	}
	return func(s string) string { return s }
}
