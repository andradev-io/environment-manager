package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Variables that make gopass log secrets or write profiles; never passed on.
var gopassDebugVars = []string{
	"GOPASS_DEBUG", "GOPASS_DEBUG_LOG", "GOPASS_DEBUG_LOG_SECRETS", "GOPASS_DEBUG_FILES",
	"GOPASS_DEBUG_FUNCS", "GOPASS_DEBUG_VERBOSE", "GOPASS_CPU_PROFILE", "GOPASS_MEM_PROFILE",
}

// Set by envmgr in every mode, so a user value is dropped first.
var gopassFixedVars = []string{"GOPASS_NO_NOTIFY", "GOPASS_NO_REMINDER", "GOPASS_CONFIG_COUNT"}

// Set or removed by envmgr in NeverPrompt mode.
var neverPromptVars = []string{"GOPASS_GPG_OPTS", "GOPASS_AGE_PASSWORD", "GOPASS_AGE_STDIN_PASSPHRASE"}

// The env config layer that replaces any user layer: these settings would add
// output, a clipboard copy, a fuzzy match or a network sync.
var gopassConfigLayer = []string{
	"GOPASS_CONFIG_COUNT=3",
	"GOPASS_CONFIG_KEY_0=core.autosync", "GOPASS_CONFIG_VALUE_0=false",
	"GOPASS_CONFIG_KEY_1=show.autoclip", "GOPASS_CONFIG_VALUE_1=false",
	"GOPASS_CONFIG_KEY_2=show.fuzzysearch", "GOPASS_CONFIG_VALUE_2=false",
}

const pinentryErrorFlag = "--pinentry-mode=error"

// childEnv builds the gopass environment from base without changing it.
// ageSentinel is the wrong age password used in NeverPrompt mode when the user
// has none; stdin is the terminal in Interactive mode (may be nil).
func childEnv(base []string, mode Mode, stdin *os.File, ageSentinel string) []string {
	env := withoutVars(base, func(name string) bool { return isDroppedVar(name, mode) })
	env = append(env, "GOPASS_NO_NOTIFY=1", "GOPASS_NO_REMINDER=1")
	env = append(env, gopassConfigLayer...)
	if mode == Interactive {
		return withTerminalName(env, stdin)
	}
	env = append(env, "GOPASS_GPG_OPTS="+neverPromptGPGOpts(base))
	return append(env, "GOPASS_AGE_PASSWORD="+agePassword(base, ageSentinel))
}

func isDroppedVar(name string, mode Mode) bool {
	if hasPrefixName(name, "GOPASS_DEBUG") || hasPrefixName(name, "GOPASS_CONFIG_KEY_") || hasPrefixName(name, "GOPASS_CONFIG_VALUE_") {
		return true
	}
	if containsName(gopassDebugVars, name) || containsName(gopassFixedVars, name) {
		return true
	}
	return mode == NeverPrompt && containsName(neverPromptVars, name)
}

func neverPromptGPGOpts(base []string) string {
	userOpts, _ := lookupEnv(base, "GOPASS_GPG_OPTS")
	if userOpts == "" {
		userOpts, _ = lookupEnv(base, "PASSWORD_STORE_GPG_OPTS")
	}
	return strings.TrimSpace(userOpts + " " + pinentryErrorFlag)
}

func agePassword(base []string, sentinel string) string {
	if userPassword, _ := lookupEnv(base, "GOPASS_AGE_PASSWORD"); userPassword != "" {
		return userPassword
	}
	return sentinel
}

// newAgeSentinel returns a fresh value that is never a real passphrase, so an
// age read fails fast instead of starting a pinentry.
func newAgeSentinel() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "envmgr-never-prompt-" + hex.EncodeToString(buf), nil
}

// findExecutable looks name up in the PATH of env, never in the current
// directory: empty and relative PATH entries are skipped. On Windows only the
// .com and .exe extensions of PATHEXT are tried, so no batch file (run through
// cmd.exe) is ever started.
func findExecutable(env []string, name string) (string, bool) {
	pathValue, _ := lookupEnv(env, "PATH")
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if found, ok := firstExecutable(executableCandidates(env, filepath.Join(dir, name))); ok {
			return found, true
		}
	}
	return "", false
}

func firstExecutable(candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if isExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func executableCandidates(env []string, base string) []string {
	if runtime.GOOS != "windows" {
		return []string{base}
	}
	exts := windowsExecutableExts(env)
	candidates := make([]string, 0, len(exts))
	for _, ext := range exts {
		candidates = append(candidates, base+ext)
	}
	return candidates
}

func windowsExecutableExts(env []string) []string {
	pathExt, _ := lookupEnv(env, "PATHEXT")
	var exts []string
	for _, ext := range strings.Split(strings.ToLower(pathExt), ";") {
		if (ext == ".com" || ext == ".exe") && !containsName(exts, ext) {
			exts = append(exts, ext)
		}
	}
	if len(exts) == 0 {
		return []string{".com", ".exe"}
	}
	return exts
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
}

// envName returns the name of a "NAME=value" entry. Windows has entries such
// as "=C:=C:\dir" whose name starts with "=".
func envName(entry string) string {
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
	name := envName(entry)
	if len(entry) <= len(name) {
		return ""
	}
	return entry[len(name)+1:]
}

// lookupEnv returns the last value of name in env (the one a process sees).
// Names compare case-insensitively on Windows.
func lookupEnv(env []string, name string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if sameName(envName(env[i]), name) {
			return envValue(env[i]), true
		}
	}
	return "", false
}

func withoutVars(env []string, drop func(name string) bool) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if !drop(envName(entry)) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func sameName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasPrefixName(name, prefix string) bool {
	return len(name) >= len(prefix) && sameName(name[:len(prefix)], prefix)
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if sameName(n, name) {
			return true
		}
	}
	return false
}
