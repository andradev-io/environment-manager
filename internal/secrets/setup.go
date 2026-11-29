package secrets

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"unicode"
)

// ErrCloneURL: SetupCommand refused the clone URL. The error never repeats the
// URL, which may carry credentials.
var ErrCloneURL = errors.New("the clone URL cannot be used")

// SetupCommand builds `gopass setup` (cloneURL == "") or `gopass clone <url>`
// for the user to run attached to a terminal: the caller sets Stdin, Stdout
// and Stderr (never envmgr's stdout, which a shell may evaluate). gopass is
// looked up in the PATH of opts.Env (never a relative entry) and runs with
// opts.Env minus the GOPASS_DEBUG* and profiling variables. Unlike a read it
// adds no never-prompt settings, keeps the user's GOPASS_CONFIG_* layer, and
// has no time limit and no process tree: the user is typing. Only Env of opts
// is used. ctx ending kills gopass. A clone URL that is only white space,
// starts with "-" or holds control characters fails with ErrCloneURL; gopass
// missing fails with ErrNotInstalled. Nothing is started here.
func SetupCommand(ctx context.Context, cloneURL string, opts Options) (*exec.Cmd, error) {
	args := []string{"setup"}
	if cloneURL != "" {
		if err := checkCloneURL(cloneURL); err != nil {
			return nil, err
		}
		args = []string{"clone", cloneURL}
	}
	env := setupEnv(opts.Env)
	exe, found := findExecutable(env, "gopass")
	if !found {
		return nil, newError(ErrNotInstalled, "", "install gopass "+minimumVersion.String()+" or newer and put it on PATH")
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	return cmd, nil
}

func checkCloneURL(url string) error {
	switch {
	case strings.TrimSpace(url) == "":
		return newError(ErrCloneURL, "it is empty", "")
	case strings.HasPrefix(url, "-"):
		return newError(ErrCloneURL, "it starts with \"-\"", "")
	case strings.IndexFunc(url, isControlOrFormat) >= 0:
		return newError(ErrCloneURL, "it contains control characters", "")
	default:
		return nil
	}
}

func isControlOrFormat(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }

// setupEnv is base without the variables that make gopass log secrets or
// write profiles. Never nil, so exec never falls back to envmgr's own
// environment.
func setupEnv(base []string) []string {
	return withoutVars(base, func(name string) bool {
		return hasPrefixName(name, "GOPASS_DEBUG") || containsName(gopassDebugVars, name)
	})
}
