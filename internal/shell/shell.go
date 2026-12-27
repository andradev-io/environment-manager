// Package shell turns profile activation into shell code that the user's shell
// evaluates (a child process cannot change its parent's environment).
//
// Supported shells: bash, zsh (same syntax as bash), fish, powershell and cmd.
// Activation state lives in the shell's own environment:
//
//	ENVMGR_PROFILE        name of the active profile
//	ENVMGR_REV            revision of that profile when it was applied
//	ENVMGR_VARS           comma separated names of the variables the profile set
//	ENVMGR_PREV_<VAR>     value <VAR> had before activation (absent = it was unset)
//	ENVMGR_PINNED         "1" when the session chose its profile (use, TUI) and
//	                      ignores the machine-wide selection (see internal/selected)
package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Kind identifies a target shell syntax.
type Kind string

const (
	Bash       Kind = "bash"
	Zsh        Kind = "zsh"
	Fish       Kind = "fish"
	PowerShell Kind = "powershell"
	Cmd        Kind = "cmd"
)

// Names lists the accepted values of the --shell flag.
var Names = []string{"bash", "zsh", "fish", "powershell", "pwsh", "cmd"}

// FlagUsage is the help text for the --shell flag.
const FlagUsage = "target shell: bash, zsh, fish, powershell (pwsh) or cmd (default: auto-detect)"

// Parse converts a --shell value to a Kind.
func Parse(s string) (Kind, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "bash", "sh":
		return Bash, nil
	case "zsh":
		return Zsh, nil
	case "fish":
		return Fish, nil
	case "powershell", "pwsh", "ps":
		return PowerShell, nil
	case "cmd", "cmd.exe":
		return Cmd, nil
	}
	return "", fmt.Errorf("unsupported shell %q (supported: %s)", s, strings.Join(Names, ", "))
}

// Resolve returns the Kind for a --shell flag value, auto-detecting when empty.
func Resolve(flag string) (Kind, error) {
	if strings.TrimSpace(flag) == "" {
		return Detect()
	}
	return Parse(flag)
}

// Detect guesses the user's shell: powershell on Windows, otherwise from $SHELL
// (fish, zsh, pwsh), falling back to bash (sh, dash, ksh and the other POSIX
// shells run its code; so does an unset or unknown $SHELL). A $SHELL that names
// a shell which cannot run any of the code is an *UnsupportedError.
func Detect() (Kind, error) { return detect(runtime.GOOS, os.Getenv("SHELL")) }

func detect(goos, shellEnv string) (Kind, error) {
	if goos == "windows" {
		return PowerShell, nil
	}
	switch program(shellEnv) {
	case "fish":
		return Fish, nil
	case "zsh":
		return Zsh, nil
	case "pwsh", "powershell":
		return PowerShell, nil
	case "tcsh", "csh", "bsd-csh", "nu", "elvish", "xonsh", "rc":
		return "", &UnsupportedError{Shell: shellEnv}
	}
	return Bash, nil
}

// program is the name of the shell at path.
func program(path string) string { return strings.TrimSuffix(filepath.Base(path), ".exe") }

// UnsupportedError says that, without --shell, the user's shell cannot run the
// activation code envmgr prints.
type UnsupportedError struct {
	Shell   string // the value of $SHELL
	Profile string // for the suggested command; "" when not known
}

func (e *UnsupportedError) Error() string {
	name := e.Profile
	if name == "" {
		name = "<profile>"
	}
	return fmt.Sprintf("your shell (SHELL=%q) cannot run envmgr's activation code (bash, zsh, fish, powershell and cmd only); start it with the profile instead: envmgr run %s -- %s (or choose a syntax with --shell)", e.Shell, name, program(e.Shell))
}

// ForProfile names the profile in an *UnsupportedError's suggestion.
func ForProfile(err error, name string) error {
	var unsupported *UnsupportedError
	if errors.As(err, &unsupported) {
		unsupported.Profile = name
	}
	return err
}
