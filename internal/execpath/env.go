package execpath

import (
	"runtime"
	"strings"
)

// EnvName returns the name of a "NAME=value" entry. Windows has entries such
// as "=C:=C:\dir" whose name starts with "=".
func EnvName(entry string) string {
	if entry == "" {
		return ""
	}
	end := strings.IndexByte(entry[1:], '=')
	if end < 0 {
		return entry
	}
	return entry[:end+1]
}

func envValue(entry string) string {
	name := EnvName(entry)
	if len(entry) <= len(name) {
		return ""
	}
	return entry[len(name)+1:]
}

// LookupEnv returns the last value of name in env (the one a process sees).
// Names compare case-insensitively on Windows.
func LookupEnv(env []string, name string) (string, bool) {
	return lookupEnv(env, name, runtime.GOOS == "windows")
}

func lookupEnv(env []string, name string, foldCase bool) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if sameName(EnvName(env[i]), name, foldCase) {
			return envValue(env[i]), true
		}
	}
	return "", false
}

// SameName reports whether two variable names are the same variable: equal,
// or equal ignoring case on Windows.
func SameName(a, b string) bool {
	return sameName(a, b, runtime.GOOS == "windows")
}

func sameName(a, b string, foldCase bool) bool {
	if foldCase {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ContainsName reports whether names holds name, compared as SameName does.
func ContainsName(names []string, name string) bool {
	return containsName(names, name, runtime.GOOS == "windows")
}

func containsName(names []string, name string, foldCase bool) bool {
	for _, n := range names {
		if sameName(n, name, foldCase) {
			return true
		}
	}
	return false
}
