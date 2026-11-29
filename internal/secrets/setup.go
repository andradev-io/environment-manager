package secrets

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/execpath"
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
// starts or ends with white space, starts with "-", holds control, invisible
// or separator characters, uses a git remote helper ("ext::", "fd::", any
// "<name>::"), or holds white space inside (plain spaces are allowed in local
// paths only, see checkCloneURL) fails with ErrCloneURL; gopass missing fails
// with ErrNotInstalled. Nothing is started here.
func SetupCommand(ctx context.Context, cloneURL string, opts Options) (*exec.Cmd, error) {
	args := []string{"setup"}
	if cloneURL != "" {
		if err := checkCloneURL(cloneURL); err != nil {
			return nil, err
		}
		args = []string{"clone", cloneURL}
	}
	env := setupEnv(opts.Env)
	exe, found := execpath.Find(env, "gopass")
	if !found {
		return nil, newError(ErrNotInstalled, "", "install gopass "+minimumVersion.String()+" or newer and put it on PATH")
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	return cmd, nil
}

// remoteHelper matches git's "<transport>::<address>" form (ext::, fd::, any
// helper), which can run commands or use file descriptors.
var remoteHelper = regexp.MustCompile(`^[A-Za-z0-9+.-]+::`)

// checkCloneURL refuses what git could take as an option or a command, and
// what is likely a paste mistake. White space of any kind is refused at the
// ends and inside, except plain spaces inside a local path (absolute, or
// starting with ./ or ../; also .\ and ..\ on Windows), where folder names
// with spaces are common. A URL must encode its spaces (%20).
func checkCloneURL(url string) error {
	switch {
	case strings.TrimFunc(url, unicode.IsSpace) == "":
		return newError(ErrCloneURL, "it is empty", "")
	case strings.TrimFunc(url, unicode.IsSpace) != url:
		return newError(ErrCloneURL, "it starts or ends with white space", "")
	case strings.HasPrefix(url, "-"):
		return newError(ErrCloneURL, "it starts with \"-\"", "")
	case strings.IndexFunc(url, isControlOrFormat) >= 0:
		return newError(ErrCloneURL, "it contains control or invisible characters", "")
	case remoteHelper.MatchString(url):
		return newError(ErrCloneURL, "it uses a git remote helper (\"<name>::\"), which can run commands", "")
	case strings.IndexFunc(url, func(r rune) bool { return unicode.IsSpace(r) && r != ' ' }) >= 0,
		strings.Contains(url, " ") && !isLocalPath(url):
		return newError(ErrCloneURL, "it contains white space (encode spaces in a URL as %20)", "")
	default:
		return nil
	}
}

// isControlOrFormat: control and format characters, and the line and
// paragraph separators.
func isControlOrFormat(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

func isLocalPath(url string) bool {
	prefixes := []string{"./", "../"}
	if runtime.GOOS == "windows" {
		prefixes = append(prefixes, `.\`, `..\`)
	}
	for _, p := range prefixes {
		if strings.HasPrefix(url, p) {
			return true
		}
	}
	return filepath.IsAbs(url)
}

// setupEnv is base without the variables that make gopass log secrets or
// write profiles. Never nil, so exec never falls back to envmgr's own
// environment.
func setupEnv(base []string) []string {
	return withoutVars(base, func(name string) bool {
		return hasPrefixName(name, "GOPASS_DEBUG") || execpath.ContainsName(gopassDebugVars, name)
	})
}
