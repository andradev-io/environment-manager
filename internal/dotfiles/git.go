package dotfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"
)

// GitOptions change how git is run by Clone and Pull.
type GitOptions struct {
	// Stdin is git's standard input; nil gives it the null device.
	Stdin io.Reader
	// Env is git's environment; nil means os.Environ().
	Env []string
	// NoPrompt is for unattended runs: git may not ask for anything. It sets
	// GIT_TERMINAL_PROMPT=0 and, unless the environment (GIT_SSH_COMMAND,
	// GIT_SSH) or git's configuration (core.sshCommand) already says how to
	// run ssh, runs ssh in batch mode, so a passphrase or host key question
	// fails instead of waiting. A time limit is the caller's context.
	NoPrompt bool
	// Hardened is for the remote pull and RepoState (admin panel phase E):
	// every git invocation of the call carries command-line overrides (-c
	// core.hooksPath=<ENVMGR_HOME>/dotfiles/no-hooks, core.fsmonitor=false,
	// submodule.recurse=false, fetch.recurseSubmodules=false, core.askPass=),
	// and Env should come from RemoteGitEnv. The local pull and clone leave it
	// off.
	//
	// Until the hardening is built (phase E, E-1) a call with Hardened set is
	// refused before git starts.
	Hardened bool
}

// gitWaitDelay bounds the wait for git's output after a cancelled context has
// killed git (a helper such as ssh may still hold the output open).
const gitWaitDelay = 10 * time.Second

// GitWaitDelay is gitWaitDelay for callers that budget a deadline around a
// git run (the remote pull's deadline is its time limit plus this).
const GitWaitDelay = gitWaitDelay

// errHardenedNotImplemented refuses GitOptions.Hardened until it is built.
var errHardenedNotImplemented = errors.New("dotfiles: hardened git runs are not implemented in this build")

// remoteGitDrop are the variables RemoteGitEnv removes: inherited
// configuration given through the environment (git reads it with the highest
// precedence after the command line) and variables that point git at another
// repository, index or object store.
var remoteGitDrop = []string{
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
}

// remoteGitDropPrefix are prefixes of variables RemoteGitEnv removes
// (GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>).
var remoteGitDropPrefix = []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}

// remoteGitSet are the variables RemoteGitEnv sets, replacing inherited
// values: only https, ssh and file transports (this also closes an insteadOf
// rewrite to ext::), no optional locks (a status takes no index.lock), and no
// program that asks for a password.
var remoteGitSet = [][2]string{
	{"GIT_ALLOW_PROTOCOL", "https:ssh:file"},
	{"GIT_OPTIONAL_LOCKS", "0"},
	{"GIT_ASKPASS", ""},
	{"SSH_ASKPASS", ""},
	{"SSH_ASKPASS_REQUIRE", "never"},
	{"GCM_INTERACTIVE", "never"},
}

// RemoteGitEnv returns env for git runs started by a parent (the remote pull,
// RepoState): it removes GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT, every
// GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>, GIT_DIR, GIT_WORK_TREE,
// GIT_INDEX_FILE, GIT_OBJECT_DIRECTORY and GIT_ALTERNATE_OBJECT_DIRECTORIES
// (names compared without case, on every system: removing more is safe), and
// sets GIT_ALLOW_PROTOCOL=https:ssh:file, GIT_OPTIONAL_LOCKS=0, GIT_ASKPASS=,
// SSH_ASKPASS=, SSH_ASKPASS_REQUIRE=never and GCM_INTERACTIVE=never. Every
// other entry is kept in order. env is not changed.
func RemoteGitEnv(env []string) []string {
	out := make([]string, 0, len(env)+len(remoteGitSet))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if dropRemoteGitVar(k) {
			continue
		}
		out = append(out, kv)
	}
	for _, kv := range remoteGitSet {
		out = setEnv(out, kv[0], kv[1])
	}
	return out
}

func dropRemoteGitVar(name string) bool {
	u := strings.ToUpper(name)
	for _, d := range remoteGitDrop {
		if u == d {
			return true
		}
	}
	for _, p := range remoteGitDropPrefix {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return false
}

// remoteHelper matches git's "<transport>::<address>" form (ext::, fd::, any
// helper), which can run a command or wait on a file descriptor. It is the
// rule of the gopass clone URL check (internal/secrets).
var remoteHelper = regexp.MustCompile(`^[A-Za-z0-9+.-]+::`)

// ErrRemoteHelper is returned (wrapped) by Clone for a source that uses a git
// remote helper; git is not run.
var ErrRemoteHelper = errors.New(`the clone source uses a git remote helper ("<name>::"), which can run commands or wait for ever; envmgr does not clone such sources`)

// Clone runs `git clone -- source dest`; dest must be missing or an empty
// directory. A source that uses a git remote helper ("fd::17", "ext::...") is
// refused before git runs. Everything git writes reaches out with the
// source's credentials, query values and fragment redacted. A cancelled ctx
// stops git; whatever git left in dest stays (envmgr never deletes it).
func Clone(ctx context.Context, source, dest string, out io.Writer, opt GitOptions) error {
	if IsRemoteHelper(source) {
		return ErrRemoteHelper
	}
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty", dest)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	args := []string{"clone"}
	if isTerminal(out) {
		args = append(args, "--progress")
	}
	return git(ctx, out, opt, "", []string{source}, append(args, "--", source, dest)...)
}

// ErrRemoteHelperRemote is returned (wrapped) by Pull when a remote URL of the
// repository uses a git remote helper ("<name>::"); git pull is not run.
var ErrRemoteHelperRemote = errors.New(`a remote of the repository uses a git remote helper ("<name>::"), which can run commands or wait for ever; envmgr does not pull from it (change the remote URL, or run git pull yourself if you trust it)`)

// Pull fast-forwards the repository at dir; it never merges or rewrites.
// Everything git writes reaches out with the credentials, query values and
// fragments of the repository's remote URLs redacted. A remote URL in git's
// remote-helper form (remote.<name>.url, pushurl, or a URL given as
// branch.<name>.remote) refuses the pull before git pull runs.
func Pull(ctx context.Context, dir string, out io.Writer, opt GitOptions) error {
	return pull(ctx, dir, out, opt)
}

// pull is Pull with more sources to redact (the registered clone source).
func pull(ctx context.Context, dir string, out io.Writer, opt GitOptions, sources ...string) error {
	if opt.Hardened {
		return errHardenedNotImplemented // before any git query runs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, r := range remoteURLs(ctx, gitEnviron(opt), dir) {
		if IsRemoteHelper(r.value) {
			return fmt.Errorf("%w: %s is %s", ErrRemoteHelperRemote, Printable(r.key), Printable(RedactSource(r.value)))
		}
		sources = append(sources, r.value)
	}
	args := []string{"-C", dir, "pull", "--ff-only"}
	if isTerminal(out) {
		args = append(args, "--progress")
	}
	return git(ctx, out, opt, dir, sources, args...)
}

// configEntry is one key and value of git's configuration.
type configEntry struct{ key, value string }

// remoteURLs reads the URLs of the repository's remotes from its
// configuration (remote.*.url, remote.*.pushurl, and branch.*.remote, which
// may hold a URL instead of a remote's name; reading configuration runs no
// program); none when git cannot read it.
func remoteURLs(ctx context.Context, env []string, dir string) []configEntry {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	// -z: "key\nvalue\0" per entry, so a value holding a newline stays whole
	q := exec.CommandContext(ctx, "git", "-C", dir, "config", "-z", "--get-regexp", `^(remote\..*\.(url|pushurl)|branch\..*\.remote)$`)
	q.Env = env
	q.WaitDelay = gitWaitDelay
	b, err := q.Output()
	if err != nil {
		return nil
	}
	var urls []configEntry
	for _, entry := range strings.Split(string(b), "\x00") {
		if k, v, ok := strings.Cut(entry, "\n"); ok && v != "" {
			urls = append(urls, configEntry{k, v})
		}
	}
	return urls
}

// isTerminal reports whether out is a terminal. git shows progress only on a
// terminal; its output now goes through a pipe (to be redacted), so it is
// asked for progress explicitly when the user would have seen it.
func isTerminal(out io.Writer) bool {
	f, ok := out.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func gitEnviron(opt GitOptions) []string {
	if opt.Env != nil {
		return opt.Env
	}
	return os.Environ()
}

// git runs git with args; repo is the repository whose configuration may name
// an ssh command ("" for a clone: only the user's and the system's). Its
// stdout and stderr go to out through a redactWriter for sources; stdin is
// opt.Stdin (git and ssh ask their questions on the terminal itself, not on
// these streams, so prompting is unchanged).
func git(ctx context.Context, out io.Writer, opt GitOptions, repo string, sources []string, args ...string) error {
	if opt.Hardened {
		return errHardenedNotImplemented
	}
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("git is not installed or not in PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	env := gitEnviron(opt)
	if opt.NoPrompt {
		env = noPromptEnv(ctx, env, repo)
	}
	w := newRedactWriter(out, sources...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	cmd.Stdin = opt.Stdin
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.WaitDelay = gitWaitDelay
	name := args[0]
	if name == "-C" && len(args) > 2 {
		name = args[2]
	}
	err := cmd.Run()
	if cerr := w.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("git %s: %w", name, ctx.Err())
		}
		return fmt.Errorf("git %s: %w", name, err)
	}
	return nil
}

// noPromptEnv returns env with git's terminal prompt off and, when nothing
// else says how to run ssh, ssh in batch mode.
func noPromptEnv(ctx context.Context, env []string, repo string) []string {
	out := setEnv(env, "GIT_TERMINAL_PROMPT", "0")
	if lookupEnv(env, "GIT_SSH_COMMAND") != "" || lookupEnv(env, "GIT_SSH") != "" {
		return out
	}
	if sshConfigured(ctx, env, repo) {
		return out // the user's own ssh command stays
	}
	return setEnv(out, "GIT_SSH_COMMAND", "ssh -o BatchMode=yes")
}

// sshConfigured reports whether git's configuration sets core.sshCommand for
// a command in repo: its own configuration included, or for a clone (repo "")
// only the system, global and command-line ones. The clone query runs in a
// new empty folder that git may not search above, so a repository around the
// current folder is not read. Reading configuration runs no program.
func sshConfigured(ctx context.Context, env []string, repo string) bool {
	args := []string{"config", "--get", "core.sshCommand"}
	q := exec.CommandContext(ctx, "git")
	if repo != "" {
		args = append([]string{"-C", repo}, args...)
		q.Env = env
	} else {
		dir, err := os.MkdirTemp("", "envmgr-git-")
		if err != nil {
			return false
		}
		defer os.Remove(dir) // created empty here and left empty by git config
		q.Dir = dir
		q.Env = setEnv(env, "GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	}
	q.Args = append(q.Args, args...)
	q.WaitDelay = gitWaitDelay
	b, err := q.Output()
	return err == nil && strings.TrimSpace(string(b)) != ""
}

func lookupEnv(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && envKeyEqual(k, key) {
			v = val
		}
	}
	return v
}

// envKeyEqual compares variable names the way the OS does.
func envKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && envKeyEqual(k, key) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

// RedactSource hides credentials in a clone source before it is printed. It
// fails closed and does not use net/url (a malformed URL must not come back
// unchanged): it works on the text as given.
//
//   - Anything with "://" (also after a remote helper "<name>::", with white
//     space around, an unknown scheme or a malformed escape): the userinfo
//     (up to the last '@' of the authority) becomes "***"; it is kept only
//     for ssh with a user name and no password (ssh://git@host/...). Every
//     query value, a bare query word and the fragment become "***".
//   - Otherwise, an '@' before the first '/' or '\' is userinfo
//     (scp-style user@host:path, "https:TOK@h/a", "user:pa@ss@host:p"): it is
//     kept when it has no ':' (git@github.com:me/repo.git) and becomes "***"
//     when it has one (a password).
//   - Paths (C:\Users\me@corp, /home/me@corp/x, ./a@b) stay readable.
func RedactSource(source string) string {
	if i := strings.Index(source, "://"); i >= 0 {
		return redactURLForm(source, i)
	}
	end := strings.IndexAny(source, `/\`)
	if end < 0 {
		end = len(source)
	}
	at := strings.LastIndex(source[:end], "@")
	if at < 0 || !strings.Contains(source[:at], ":") {
		return source
	}
	return "***" + source[at:]
}

// redactURLForm redacts source whose "://" starts at i.
func redactURLForm(source string, i int) string {
	scheme, rest := source[:i], source[i+3:]
	authEnd := strings.IndexAny(rest, "/?#")
	if authEnd < 0 {
		authEnd = len(rest)
	}
	authority, tail := rest[:authEnd], rest[authEnd:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		user := authority[:at]
		s := strings.ToLower(strings.TrimSpace(scheme))
		keep := (s == "ssh" || s == "git+ssh" || s == "ssh+git") && user != "" && !strings.ContainsAny(user, ":%")
		if !keep {
			authority = "***" + authority[at:]
		}
	}
	path, fragment, hasFragment := strings.Cut(tail, "#")
	path, query, hasQuery := strings.Cut(path, "?")
	var b strings.Builder
	b.WriteString(scheme + "://" + authority + path)
	if hasQuery {
		b.WriteByte('?')
		for n, param := range strings.Split(query, "&") {
			if n > 0 {
				b.WriteByte('&')
			}
			name, _, hasValue := strings.Cut(param, "=")
			switch {
			case hasValue:
				b.WriteString(name + "=***")
			case param != "":
				b.WriteString("***")
			}
		}
	}
	if hasFragment {
		b.WriteByte('#')
		if fragment != "" {
			b.WriteString("***")
		}
	}
	return b.String()
}
