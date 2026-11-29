package dotfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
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
}

// gitWaitDelay bounds the wait for git's output after a cancelled context has
// killed git (a helper such as ssh may still hold the output open).
const gitWaitDelay = 10 * time.Second

// Clone runs `git clone -- source dest`; dest must be missing or an empty
// directory. A cancelled ctx stops git; whatever git left in dest stays (envmgr
// never deletes it).
func Clone(ctx context.Context, source, dest string, out io.Writer, opt GitOptions) error {
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty", dest)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return git(ctx, out, opt, "", "clone", "--", source, dest)
}

// Pull fast-forwards the repository at dir; it never merges or rewrites.
func Pull(ctx context.Context, dir string, out io.Writer, opt GitOptions) error {
	return git(ctx, out, opt, dir, "-C", dir, "pull", "--ff-only")
}

// git runs git with args; repo is the repository whose configuration may name
// an ssh command ("" for a clone: only the user's and the system's).
func git(ctx context.Context, out io.Writer, opt GitOptions, repo string, args ...string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("git is not installed or not in PATH")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	env := opt.Env
	if env == nil {
		env = os.Environ()
	}
	if opt.NoPrompt {
		env = noPromptEnv(ctx, env, repo)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	cmd.Stdin = opt.Stdin
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = gitWaitDelay
	name := args[0]
	if name == "-C" && len(args) > 2 {
		name = args[2]
	}
	if err := cmd.Run(); err != nil {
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

// RedactSource hides credentials in a clone source before it is printed: the
// user part of an http(s) URL (a token is often given as the user name) and
// any password. Other forms (git@host:repo, paths) are returned unchanged.
func RedactSource(source string) string {
	u, err := url.Parse(source)
	if err != nil || u.User == nil || u.Host == "" {
		return source
	}
	_, hasPassword := u.User.Password()
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ftp", "ftps":
	default:
		if !hasPassword {
			return source
		}
	}
	u.User = nil
	s := u.String()
	prefix := u.Scheme + "://"
	return prefix + "***@" + strings.TrimPrefix(s, prefix)
}
