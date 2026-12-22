package shell

import (
	"runtime"
	"strings"
)

// CleanEnviron returns environ ("NAME=value" entries, as os.Environ gives
// them) with the active envmgr profile undone, the way deactivate would undo
// it: every variable the profile set gets back the value backed up in
// ENVMGR_PREV_<VAR>, or is removed when it had none, and envmgr's state
// variables (ENVMGR_PROFILE, ENVMGR_REV, ENVMGR_VARS, ENVMGR_PINNED,
// ENVMGR_PREV_*) are removed. Names compare case-insensitively on Windows. environ is not
// changed.
//
// Secret providers start from this environment: the active profile (perhaps
// written by a parent machine) may set PATH, GNUPGHOME or GOPASS_HOMEDIR, and
// it must not choose which gopass or which store reads the next profile.
func CleanEnviron(environ []string) []string {
	return cleanEnviron(environ, runtime.GOOS == "windows")
}

// restore is the value a managed variable gets back.
type restore struct {
	value   string
	hasPrev bool
	written bool
}

func cleanEnviron(environ []string, foldCase bool) []string {
	key := func(name string) string { return name }
	if foldCase {
		key = strings.ToUpper
	}
	names, restores := managedRestores(environ, key)
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		name := entryName(entry)
		r, managed := restores[key(name)]
		switch {
		case isStateVar(key(name), key):
		case !managed:
			out = append(out, entry)
		case r.hasPrev && !r.written:
			// The entry keeps its own spelling (Windows "Path" for a profile's "PATH").
			out = append(out, name+"="+r.value)
			r.written = true
		}
	}
	return append(out, unwrittenRestores(names, restores, key)...)
}

// managedRestores returns the variables the active profile set (sorted) and,
// by key, the value each had before.
func managedRestores(environ []string, key func(string) string) ([]string, map[string]*restore) {
	lookup := func(name string) (string, bool) { return lastValue(environ, name, key) }
	names := ReadState(lookup).Vars
	restores := map[string]*restore{}
	for _, n := range names {
		if _, seen := restores[key(n)]; seen {
			continue
		}
		prev, ok := lookup(PrevPrefix + n)
		restores[key(n)] = &restore{value: prev, hasPrev: ok}
	}
	return names, restores
}

// unwrittenRestores returns entries for backed-up variables that the profile
// had removed from the environment entirely.
func unwrittenRestores(names []string, restores map[string]*restore, key func(string) string) []string {
	var out []string
	for _, n := range names {
		r := restores[key(n)]
		if r.hasPrev && !r.written {
			out = append(out, n+"="+r.value)
			r.written = true
		}
	}
	return out
}

func isStateVar(k string, key func(string) string) bool {
	switch k {
	case key(EnvProfile), key(EnvRev), key(EnvVars), key(EnvPinned):
		return true
	}
	return strings.HasPrefix(k, key(PrevPrefix))
}

// lastValue returns the value of the last entry named name (the one a process
// sees).
func lastValue(environ []string, name string, key func(string) string) (string, bool) {
	want := key(name)
	for i := len(environ) - 1; i >= 0; i-- {
		if key(entryName(environ[i])) == want {
			return entryValue(environ[i]), true
		}
	}
	return "", false
}

// entryName returns the name of a "NAME=value" entry. Windows has entries
// such as "=C:=C:\dir" whose name starts with "=".
func entryName(entry string) string {
	if entry == "" {
		return ""
	}
	end := strings.IndexByte(entry[1:], '=')
	if end < 0 {
		return entry
	}
	return entry[:end+1]
}

func entryValue(entry string) string {
	name := entryName(entry)
	if len(entry) <= len(name) {
		return ""
	}
	return entry[len(name)+1:]
}
