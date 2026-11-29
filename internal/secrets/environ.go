package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"

	"github.com/andradev-io/environment-manager/internal/execpath"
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
	if execpath.ContainsName(gopassDebugVars, name) || execpath.ContainsName(gopassFixedVars, name) {
		return true
	}
	return mode == NeverPrompt && execpath.ContainsName(neverPromptVars, name)
}

func neverPromptGPGOpts(base []string) string {
	userOpts, _ := execpath.LookupEnv(base, "GOPASS_GPG_OPTS")
	if userOpts == "" {
		userOpts, _ = execpath.LookupEnv(base, "PASSWORD_STORE_GPG_OPTS")
	}
	return strings.TrimSpace(userOpts + " " + pinentryErrorFlag)
}

func agePassword(base []string, sentinel string) string {
	if userPassword, _ := execpath.LookupEnv(base, "GOPASS_AGE_PASSWORD"); userPassword != "" {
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

func withoutVars(env []string, drop func(name string) bool) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		if !drop(execpath.EnvName(entry)) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func hasPrefixName(name, prefix string) bool {
	return len(name) >= len(prefix) && execpath.SameName(name[:len(prefix)], prefix)
}
