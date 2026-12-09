package dotfiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// RepoState is the state of a repository's git work tree as one read-only
// `git status --porcelain=v2 --branch --untracked-files=no` reports it (admin
// panel phase E, section 3 of the design note). It is used by the remote
// status, the remote pull's guards, the inventory detail and the local
// `envmgr dotfiles status`. It carries no remote URL and no path.
type RepoState struct {
	Git      bool   // the folder is a git work tree
	Branch   string // "# branch.head" ("(detached)" when HEAD is detached)
	Head     string // the first 12 hex digits of "# branch.oid"; "" for "(initial)"
	Upstream string // "# branch.upstream" ("origin/main"); "" when there is none or it looks like a URL
	// Ahead and Behind compare with the remote-tracking branch as of the last
	// fetch ("# branch.ab +A -B"); no fetch runs.
	Ahead  int
	Behind int
	Dirty  int // changed tracked entries
}

// Refusals of a pull a parent started (Service.Pull with Hardened), from the
// repository's state, before git pull runs. Each is returned wrapped.
var (
	// ErrNotGit: the repository folder is not a git work tree (it has no
	// .git of its own; a repository around it does not count).
	ErrNotGit = errors.New("the dotfiles repository folder is not a git work tree")
	// ErrNoUpstream: the current branch has no upstream branch (also a
	// detached HEAD, and an upstream whose name looks like a URL).
	ErrNoUpstream = errors.New("the current branch of the dotfiles repository has no upstream branch")
	// ErrRepoDirty: tracked files have local changes.
	ErrRepoDirty = errors.New("the dotfiles repository has local changes to tracked files")
)

// CheckPull refuses a pull a parent started when the state says it must not
// run: not a work tree (ErrNotGit), no upstream (ErrNoUpstream), or local
// changes to tracked files (ErrRepoDirty). Service.Pull with Hardened calls
// it before git pull.
func (st RepoState) CheckPull() error {
	switch {
	case !st.Git:
		return ErrNotGit
	case st.Upstream == "":
		return ErrNoUpstream
	case st.Dirty > 0:
		return fmt.Errorf("%w (%d)", ErrRepoDirty, st.Dirty)
	}
	return nil
}

// RepoState reads the state of the repository (dir, else the registered one)
// with exactly one git call with a fixed argument list, the hardening
// command-line overrides and GIT_OPTIONAL_LOCKS=0, so it takes no index lock
// and never rewrites the index. No ref or other text read from the
// repository is passed to git. It needs git 2.11 or newer (porcelain v2).
//
// A folder without a .git of its own is not a work tree: RepoState{} and no
// error, and git does not run (nor does git look at a repository around it:
// GIT_CEILING_DIRECTORIES). Otherwise the error wraps ErrGitMissing,
// ErrHooksDirNotEmpty, ErrGitTimeout (ctx's deadline, also one that passed
// before git could start; it matches context.DeadlineExceeded too) or
// ErrGitFailed (git failed, or printed what is not porcelain v2); a ctx
// cancelled otherwise gives its error, wrapped. opt.Env is the environment
// (nil: os.Environ()); the run is always hardened (GitOptions.Hardened), and
// the other options do not apply.
func (s Service) RepoState(ctx context.Context, dir string, opt GitOptions) (RepoState, error) {
	repo, err := s.RepoDir(dir)
	if err != nil {
		return RepoState{}, err
	}
	st, _, err := s.repoState(ctx, repo, opt)
	return st, err
}

// repoState is RepoState of repo (absolute) that also returns the checked
// hooks folder ("" when git did not run).
func (s Service) repoState(ctx context.Context, repo string, opt GitOptions) (RepoState, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		// as if git had been stopped: a deadline matches ErrGitTimeout
		return RepoState{}, "", gitRunError(ctx, "status", err)
	}
	ok, err := hasGitDir(repo)
	if err != nil || !ok {
		return RepoState{}, "", err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return RepoState{}, "", ErrGitMissing
	}
	hooks, err := noHooksDir(s.Store.Dir, repo)
	if err != nil {
		return RepoState{}, "", err
	}
	st, err := gitStatus(ctx, repo, gitEnviron(opt), hooks)
	return st, hooks, err
}

// hasGitDir reports whether repo has a .git of its own (a folder, or the
// file of a linked work tree or a submodule).
func hasGitDir(repo string) (bool, error) {
	_, err := lstat(filepath.Join(repo, ".git"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// statusArgs are git status's fixed arguments after the overrides and -C.
var statusArgs = []string{"status", "--porcelain=v2", "--branch", "--untracked-files=no"}

// gitStatus runs the one hardened `git status` of RepoState in repo, as a
// process tree (runTree).
func gitStatus(ctx context.Context, repo string, env []string, hooks string) (RepoState, error) {
	args := append(hardenArgs(hooks), "-C", repo)
	cmd := exec.CommandContext(ctx, "git", append(args, statusArgs...)...)
	cmd.Env = hardenEnv(env, repo)
	p := &statusParser{}
	errOut := &limitedBuffer{max: 512}
	cmd.Stdout = p
	cmd.Stderr = errOut
	cmd.WaitDelay = gitWaitDelay
	if err := runTree(ctx, cmd); err != nil {
		return RepoState{}, gitRunError(ctx, "status", withStderr(err, errOut))
	}
	st, err := p.result()
	if err != nil {
		return RepoState{}, &kindError{ErrGitFailed, fmt.Errorf("git status: %w", err)}
	}
	return st, nil
}

// withStderr adds what git printed on stderr (escaped, at most the buffer's
// size) to err.
func withStderr(err error, b *limitedBuffer) error {
	msg := strings.TrimSpace(b.String())
	if msg == "" {
		return err
	}
	return fmt.Errorf("%w (%s)", err, Printable(msg))
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// maxStatusLine is how much of one line of git status the parser keeps: a
// header longer than that is refused; an entry line needs its first bytes
// only.
const maxStatusLine = 4096

// statusParser reads `git status --porcelain=v2 --branch` line by line as git
// writes it, keeping at most maxStatusLine bytes of a line.
type statusParser struct {
	st        RepoState
	line      []byte
	cut       bool // the current line was longer than maxStatusLine
	oid, head bool // the two headers git always prints
	err       error
}

func (p *statusParser) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		chunk := b
		if i >= 0 {
			chunk = b[:i]
		}
		room := maxStatusLine - len(p.line)
		if len(chunk) > room {
			chunk, p.cut = chunk[:room], true
		}
		p.line = append(p.line, chunk...)
		if i < 0 {
			break
		}
		p.endLine()
		b = b[i+1:]
	}
	return n, nil
}

func (p *statusParser) endLine() {
	line, cut := string(p.line), p.cut
	p.line, p.cut = p.line[:0], false
	if p.err != nil {
		return
	}
	if strings.HasPrefix(line, "# ") && cut {
		p.err = errors.New("a header line is too long")
		return
	}
	switch {
	case strings.HasPrefix(line, "# branch.oid "):
		v := strings.TrimPrefix(line, "# branch.oid ")
		switch {
		case v == "(initial)":
			p.st.Head = ""
		case isObjectID(v):
			p.st.Head = v[:12]
		default:
			p.err = errors.New("unexpected branch.oid")
		}
		p.oid = true
	case strings.HasPrefix(line, "# branch.head "):
		p.st.Branch = strings.TrimPrefix(line, "# branch.head ")
		p.head = p.st.Branch != ""
	case strings.HasPrefix(line, "# branch.upstream "):
		p.st.Upstream = upstreamName(strings.TrimPrefix(line, "# branch.upstream "))
	case strings.HasPrefix(line, "# branch.ab "):
		a, b, ok := aheadBehind(strings.TrimPrefix(line, "# branch.ab "))
		if !ok {
			p.err = errors.New("unexpected branch.ab")
			return
		}
		p.st.Ahead, p.st.Behind = a, b
	case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "2 "), strings.HasPrefix(line, "u "):
		p.st.Dirty++ // changed, renamed or copied, unmerged
	}
	// other lines ("# stash", untracked, ignored) do not count
}

// result is the state once git has finished.
func (p *statusParser) result() (RepoState, error) {
	if len(p.line) > 0 {
		p.endLine() // a last line without a newline
	}
	if p.err != nil {
		return RepoState{}, p.err
	}
	if !p.oid || !p.head {
		return RepoState{}, errors.New("no branch headers in its output (git 2.11 or newer is needed)")
	}
	p.st.Git = true
	return p.st, nil
}

// isObjectID reports whether v is a full object id: 40 (SHA-1) or 64
// (SHA-256) lower-case hex digits.
func isObjectID(v string) bool {
	if len(v) != 40 && len(v) != 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if c := v[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// upstreamName is v when it is a plain name such as "origin/main", "" when
// it looks like a URL or a path (://, @, :, \) or is not printable text: an
// upstream is never shown or sent as a URL.
func upstreamName(v string) string {
	if v == "" || strings.Contains(v, "://") || strings.ContainsAny(v, `@:\`) || !utf8.ValidString(v) || Printable(v) != v {
		return ""
	}
	return v
}

// aheadBehind parses "+A -B".
func aheadBehind(v string) (ahead, behind int, ok bool) {
	f := strings.Fields(v)
	if len(f) != 2 || !strings.HasPrefix(f[0], "+") || !strings.HasPrefix(f[1], "-") {
		return 0, 0, false
	}
	a, errA := strconv.Atoi(f[0][1:])
	b, errB := strconv.Atoi(f[1][1:])
	if errA != nil || errB != nil || a < 0 || b < 0 {
		return 0, 0, false
	}
	return a, b, true
}
