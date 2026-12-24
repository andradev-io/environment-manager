package dotfiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/shell"
	"golang.org/x/term"
)

// GitOptions change how git is run by Clone and Pull.
type GitOptions struct {
	// Stdin is git's standard input; nil gives it the null device.
	Stdin io.Reader
	// Env is the environment git's is made from; nil means os.Environ().
	// Either way it is cleaned first (gitEnviron): a variable the active
	// profile set is put back as it was, and only a fixed list of variables
	// is kept (no GIT_* variable, no SSH_ASKPASS).
	Env []string
	// NoPrompt is for unattended runs: git may not ask for anything. It sets
	// GIT_TERMINAL_PROMPT=0 and, unless the environment (GIT_SSH_COMMAND,
	// GIT_SSH) or git's configuration (core.sshCommand) already says how to
	// run ssh, runs ssh in batch mode, so a passphrase or host key question
	// fails instead of waiting. A time limit is the caller's context.
	NoPrompt bool
	// Hardened is for git runs a parent starts (admin panel phase E): the
	// remote pull (Service.Pull) and everything that reads the repository
	// for it (Service.RepoState, the plan id's HEAD). Every git invocation of
	// the call then
	//   - starts with the command-line overrides of hardenArgs (-c
	//     core.hooksPath=<ENVMGR_HOME>/dotfiles/no-hooks, an empty folder
	//     envmgr makes and checks before each use; core.fsmonitor= (off);
	//     submodule.recurse=false; fetch.recurseSubmodules=false;
	//     core.askPass=; hook.<event>.enabled=false for every hook event),
	//     which have the highest precedence on every git version;
	//   - runs only with a fixed argument list (status, rev-parse, the two
	//     config queries, version when a hook is defined in configuration,
	//     pull --ff-only --no-recurse-submodules --no-rebase; never --progress);
	//   - gets RemoteGitEnv of Env (applied here as well, so a caller cannot
	//     forget it), GIT_TERMINAL_PROMPT=0 and GIT_CEILING_DIRECTORIES set to
	//     the repository's parent folder (git finds only a repository at the
	//     folder itself, never one around it);
	//   - reads the null device as stdin, and NoPrompt is implied;
	//   - runs detached as a process tree (runTree: Unix its own session,
	//     Windows a job object) that is killed whole when the context ends,
	//     also after git exited while a process it started still holds its
	//     output, and returns only once that output is closed.
	// A hardened pull is also refused, before git pull runs, when a remote
	// names an upload-pack program (ErrRemoteUploadPack) or a hook defined in
	// git's configuration could still run (ErrHookConfigured).
	// Only Service methods can run it: they check the hooks folder and pass
	// it on. Pull and Clone called directly refuse it before git starts, and
	// a hardened run never clones. The local pull and clone leave it off and
	// behave as before.
	Hardened bool

	// hooksDir is the checked empty hooks folder of a hardened run, set by
	// the Service (noHooksDir); a hardened run without it is refused.
	hooksDir string
}

// gitWaitDelay bounds the wait for git's output after a cancelled context has
// killed git (a helper such as ssh may still hold the output open), and after
// git exited on its own. A hardened run kills git's whole process tree at its
// deadline (runTree), so it does not wait this long for a helper git
// started.
const gitWaitDelay = 10 * time.Second

// GitWaitDelay is gitWaitDelay for callers that budget a deadline around a
// git run (the remote pull's deadline is its time limit plus this).
const GitWaitDelay = gitWaitDelay

// ErrGitMissing is returned (wrapped) when git is not on PATH.
var ErrGitMissing = errors.New("git is not installed or not in PATH")

// ErrGitFailed matches (errors.Is) the error of a git run that failed: git
// could not start, exited with an error, or printed what envmgr could not
// read. The message is the run's own ("git pull: exit status 1").
var ErrGitFailed = errors.New("git failed")

// ErrGitTimeout matches (errors.Is) the error of a git run stopped by its
// context's deadline. The message is the run's own ("git pull: context
// deadline exceeded"); it also matches context.DeadlineExceeded.
var ErrGitTimeout = errors.New("git did not finish in time")

// errHardenedNeedsService refuses a hardened run that did not come through a
// Service method, which checks the empty hooks folder first.
var errHardenedNeedsService = errors.New("dotfiles: a hardened git run goes through the dotfiles service, which checks its empty hooks folder first")

// errHardenedClone refuses a hardened clone: a parent never clones.
var errHardenedClone = errors.New("dotfiles: a hardened git run never clones")

// kindError gives err a second identity (kind) for errors.Is without
// changing its message.
type kindError struct{ kind, err error }

func (e *kindError) Error() string   { return e.err.Error() }
func (e *kindError) Unwrap() []error { return []error{e.kind, e.err} }

// gitRunError is the error of the git run name that ended with err: ctx's
// error when ctx is done (matching ErrGitTimeout too when its deadline
// passed), else err (matching ErrGitFailed). The message is "git <name>: "
// and the cause, as before.
func gitRunError(ctx context.Context, name string, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		e := fmt.Errorf("git %s: %w", name, cerr)
		if errors.Is(cerr, context.DeadlineExceeded) {
			return &kindError{ErrGitTimeout, e}
		}
		return e
	}
	return &kindError{ErrGitFailed, fmt.Errorf("git %s: %w", name, err)}
}

// hookEvents are the hook events of githooks(5) as of git 2.56. A hardened
// run turns every one of them off (hook.<event>.enabled=false), and a hook
// defined in configuration for any other event refuses a hardened pull.
var hookEvents = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch",
	"pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-rebase", "post-checkout", "post-merge",
	"pre-push", "pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite",
	"sendemail-validate", "fsmonitor-watchman",
	"p4-changelist", "p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit",
	"post-index-change",
}

// hookSwitchFrom is the first git version known to honour
// hook.<event>.enabled=false for hooks defined in configuration (tried on
// 2.55.0 and 2.56); git 2.54 brought those hooks, and older gits have none.
var hookSwitchFrom = [2]int{2, 55}

// hardenArgs are the command-line overrides that start every hardened git
// invocation: no hooks (an empty folder instead of .git/hooks or a
// core.hooksPath the repository names, also one inside the pulled work
// tree), no fsmonitor program, no submodule recursion, no askpass program,
// and every hook event switched off, which from git 2.55 also stops the
// hooks defined in configuration (hook.<name>.command, git 2.54 and later;
// an older git ignores the keys). core.fsmonitor is given empty, not
// "false": git 2.36 and later read the empty value as false, and before 2.36
// (Debian 11, Ubuntu 20.04 and 22.04) the value is a program to run and only
// the empty one turns it off (there "false" would run a program named
// false).
//
// No automatic housekeeping either: after a fetch, merge or pull git starts
// `git maintenance run --auto` (older gits `git gc --auto`), which by default
// detaches from the run (on Unix in a session of its own, so killing the
// run's process tree at the deadline misses it) and would go on rewriting
// .git after the run returned and the dotfiles lock was released, running
// the programs that configuration names for it (maintenance.<task>, the
// pre-auto-gc hook). gc.auto=0 and maintenance.auto=false stop it starting;
// the autoDetach switches keep it inside the run should a git start it
// anyway. Keys a git does not know are ignored.
func hardenArgs(hooksDir string) []string {
	args := []string{
		"-c", "core.hooksPath=" + hooksDir,
		"-c", "core.fsmonitor=",
		"-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false",
		"-c", "core.askPass=",
		"-c", "gc.auto=0",
		"-c", "gc.autoDetach=false",
		"-c", "maintenance.auto=false",
		"-c", "maintenance.autoDetach=false",
	}
	for _, ev := range hookEvents {
		args = append(args, "-c", "hook."+ev+".enabled=false")
	}
	return args
}

// hardenEnv is the environment of a hardened git run in repo ("" for none):
// RemoteGitEnv of env, no terminal prompt, and a ceiling at the
// repository's parent folder so git never takes a repository around it.
func hardenEnv(env []string, repo string) []string {
	out := setEnv(RemoteGitEnv(env), "GIT_TERMINAL_PROMPT", "0")
	if repo != "" {
		out = setEnv(out, "GIT_CEILING_DIRECTORIES", filepath.Dir(filepath.Clean(repo)))
	}
	return out
}

// ErrHooksDirNotEmpty is returned (wrapped) when envmgr's empty git hooks
// folder, <ENVMGR_HOME>/dotfiles/no-hooks, cannot be used: it holds
// anything, is not a plain folder (a link or junction), is writable by
// others, or lies inside the repository (by name or where it really is), or
// where it or the repository really is cannot be resolved. The wrapping
// message says which. No hardened git run starts then.
var ErrHooksDirNotEmpty = errors.New("envmgr's empty git hooks folder cannot be used")

// NoHooksDir is the empty folder, relative to ENVMGR_HOME, that hardened git
// runs name as core.hooksPath.
var NoHooksDir = filepath.Join("dotfiles", "no-hooks")

// noHooksDir makes (0700) and checks (checkHooksDir) the empty hooks folder
// of envmgrHome for a hardened run in repo and returns its absolute path. A
// folder that would lie inside repo is refused before it is made.
func noHooksDir(envmgrHome, repo string) (string, error) {
	if envmgrHome == "" {
		return "", errors.New("dotfiles: no envmgr home folder for the empty git hooks folder")
	}
	base, err := filepath.Abs(envmgrHome)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, NoHooksDir)
	if err := hooksOutsideRepo(dir, repo); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := checkHooksDir(dir, repo); err != nil {
		return "", err
	}
	return dir, nil
}

// checkHooksDir checks the empty hooks folder dir (absolute) for a hardened
// run in repo, right before git is started with it: dir and its parent must
// be plain folders (not links or junctions; ENVMGR_HOME itself may be one),
// dir must hold nothing, neither may be writable by group or others (not on
// Windows), and dir must not lie inside repo (hooksOutsideRepo). It creates
// nothing.
func checkHooksDir(dir, repo string) error {
	for _, p := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrHooksDirNotEmpty, err)
		}
		if !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%w: %s is not a plain folder", ErrHooksDirNotEmpty, p)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%w: %s is writable by others", ErrHooksDirNotEmpty, p)
		}
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHooksDirNotEmpty, err)
	}
	names, err := f.Readdirnames(1)
	f.Close()
	if len(names) > 0 {
		return fmt.Errorf("%w: %s holds %s", ErrHooksDirNotEmpty, dir, Printable(names[0]))
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w", ErrHooksDirNotEmpty, err)
	}
	return hooksOutsideRepo(dir, repo)
}

// hooksOutsideRepo refuses (ErrHooksDirNotEmpty) a hooks folder dir
// (absolute; it need not exist yet) that lies inside the repository repo ("":
// none), by name or where both really are (links and junctions resolved,
// folders compared by identity: resolve, within): ENVMGR_HOME may be a link
// into the repository, or the repository folder a link to a folder that
// holds ENVMGR_HOME, and a registration need not have passed CheckRepoDir.
// Where either cannot be resolved, they cannot be compared: refused too.
func hooksOutsideRepo(dir, repo string) error {
	if repo == "" {
		return nil
	}
	r, err := filepath.Abs(repo)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrHooksDirNotEmpty, err)
	}
	if insidePath(dir, r) {
		return fmt.Errorf("%w: %s lies inside the repository", ErrHooksDirNotEmpty, dir)
	}
	d, err := resolve(dir)
	if err != nil {
		return fmt.Errorf("%w: where %s really is cannot be resolved: %w", ErrHooksDirNotEmpty, dir, err)
	}
	rs, err := resolve(r)
	if err != nil {
		return fmt.Errorf("%w: where the repository folder really is cannot be resolved: %w", ErrHooksDirNotEmpty, err)
	}
	if within(d, rs) {
		return fmt.Errorf("%w: %s really lies inside the repository (through a link or junction)", ErrHooksDirNotEmpty, dir)
	}
	return nil
}

// insidePath reports whether p is dir or lies below it (names compared as
// the OS does; no link is followed).
func insidePath(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.VolumeName(p), filepath.VolumeName(dir)) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// gitPrefix is what opt puts before git's own arguments: the overrides of
// every git command envmgr runs (hardening), or the longer ones of a run a
// parent starts (hardenArgs).
func gitPrefix(opt GitOptions) []string {
	if !opt.Hardened {
		return hardening()
	}
	return hardenArgs(opt.hooksDir)
}

// remoteGitDrop are the variables RemoteGitEnv removes: inherited
// configuration given through the environment (git reads it with the highest
// precedence after the command line), GIT_CONFIG (git config then reads that
// one file instead of the repository's configuration, so the hardened
// configuration queries would not see its remotes and hooks), and variables
// that point git at another repository, common folder (configuration, refs
// and objects), index or object store.
var remoteGitDrop = []string{
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG",
	"GIT_DIR",
	"GIT_COMMON_DIR",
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
// GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>, GIT_CONFIG, GIT_DIR,
// GIT_COMMON_DIR, GIT_WORK_TREE, GIT_INDEX_FILE, GIT_OBJECT_DIRECTORY and
// GIT_ALTERNATE_OBJECT_DIRECTORIES (names compared without case, on every
// system: removing more is safe), and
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
	if opt.Hardened {
		return errHardenedClone // before anything is looked at
	}
	if IsRemoteHelper(source) {
		return ErrRemoteHelper
	}
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty", dest)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	args := []string{"clone", "--no-recurse-submodules"}
	if isTerminal(out) {
		args = append(args, "--progress")
	}
	return git(ctx, out, opt, "", []string{source}, append(args, "--", source, dest)...)
}

// ErrRemoteHelperRemote is returned (wrapped) by Pull when a remote URL of the
// repository uses a git remote helper ("<name>::"); git pull is not run. A
// hardened pull refused for a remote's upload-pack program
// (ErrRemoteUploadPack) matches it as well: both are a remote that would run
// a command.
var ErrRemoteHelperRemote = errors.New(`a remote of the repository uses a git remote helper ("<name>::"), which can run commands or wait for ever; envmgr does not pull from it (change the remote URL, or run git pull yourself if you trust it)`)

// ErrRemoteUploadPack is returned (wrapped, and matching
// ErrRemoteHelperRemote too) by a hardened pull when a remote of the
// repository names an upload-pack program (remote.<name>.uploadpack): for a
// remote on this machine (a path or file:// URL) git runs that program
// here. git pull is not run.
var ErrRemoteUploadPack = errors.New("a remote of the repository names its own upload-pack program (remote.<name>.uploadpack), which git runs for a remote on this machine; envmgr does not pull from it unattended (run git pull yourself if you trust it)")

// ErrHookConfigured is returned (wrapped) by a hardened pull when a hook is
// defined in git's configuration (hook.<name>.command, git 2.54 and later)
// and this git cannot be told to skip it: git is older than 2.55 (or its
// version cannot be read), or the hook names an event envmgr does not
// switch off. git pull is not run.
var ErrHookConfigured = errors.New("a git hook is defined in git's configuration (hook.<name>.command) and git cannot be told to skip it here; envmgr does not pull unattended then (update git to 2.55 or newer, or run git pull yourself)")

// Pull fast-forwards the repository at dir; it never merges or rewrites.
// Everything git writes reaches out with the credentials, query values and
// fragments of the repository's remote URLs redacted. A remote URL in git's
// remote-helper form (remote.<name>.url, pushurl, or a URL given as
// branch.<name>.remote) refuses the pull before git pull runs. A hardened
// pull goes through Service.Pull; here it is refused before git starts.
func Pull(ctx context.Context, dir string, out io.Writer, opt GitOptions) error {
	opt.hooksDir = "" // only a Service sets it, after checking the folder
	return pull(ctx, dir, out, opt)
}

// remoteURLKeys selects the configuration every pull reads first: the
// remotes' URLs (remote.*.url, remote.*.pushurl, and branch.*.remote, which
// may hold a URL instead of a remote's name).
const remoteURLKeys = `^(remote\..*\.(url|pushurl)|branch\..*\.remote)$`

// hardenedConfigKeys is remoteURLKeys plus what a hardened pull refuses or
// checks: the remotes' upload-pack programs and the hooks defined in
// configuration (their commands and events).
const hardenedConfigKeys = `^(remote\..*\.(url|pushurl|uploadpack)|branch\..*\.remote|hook\..*\.(command|event))$`

// pull is Pull with more sources to redact (the registered clone source).
// Hardened, it checks the hooks folder again and runs exactly `git
// <overrides> -C dir config -z --get-regexp <hardenedConfigKeys>`, `...
// version` (only when a hook is defined in configuration), `... config --get
// core.sshCommand` (unless the environment names an ssh command) and `...
// pull --ff-only --no-recurse-submodules --no-rebase` (--no-rebase: before git 2.34 --ff-only alone
// still rebased when pull.rebase or branch.<name>.rebase asked for it). It
// refuses when that configuration cannot be read, a remote names an
// upload-pack program, or a hook defined in configuration could run.
func pull(ctx context.Context, dir string, out io.Writer, opt GitOptions, sources ...string) error {
	if opt.Hardened && opt.hooksDir == "" {
		return errHardenedNeedsService // before any git query runs
	}
	if ctx == nil {
		ctx = context.Background()
	}
	env := gitEnviron(opt)
	keys := remoteURLKeys
	if opt.Hardened {
		if err := checkHooksDir(opt.hooksDir, dir); err != nil {
			return err
		}
		env = hardenEnv(env, dir)
		keys = hardenedConfigKeys
	}
	entries, err := configEntries(ctx, env, dir, opt, keys)
	if err != nil && opt.Hardened {
		return err // unread remotes are never pulled from unattended
	}
	var hooks []configEntry
	for _, r := range entries {
		switch {
		case isConfigKey(r.key, "hook.", ".command", ".event"):
			hooks = append(hooks, r)
			continue
		case isConfigKey(r.key, "remote.", ".uploadpack"):
			return &kindError{ErrRemoteHelperRemote, fmt.Errorf("%w: %s is set", ErrRemoteUploadPack, Printable(r.key))}
		case IsRemoteHelper(r.value):
			return fmt.Errorf("%w: %s is %s", ErrRemoteHelperRemote, Printable(r.key), Printable(RedactSource(r.value)))
		}
		sources = append(sources, r.value)
	}
	if opt.Hardened {
		if err := checkConfiguredHooks(ctx, env, dir, gitPrefix(opt), hooks); err != nil {
			return err
		}
	}
	args := []string{"-C", dir, "pull", "--ff-only", "--no-recurse-submodules"}
	switch {
	case opt.Hardened:
		args = append(args, "--no-rebase")
	case isTerminal(out):
		args = append(args, "--progress")
	}
	return git(ctx, out, opt, dir, sources, args...)
}

// isConfigKey reports whether key (as git prints it: section and name in
// lower case) is in section (with its dot) and ends with one of names (each
// with its dot), with a subsection between them.
func isConfigKey(key, section string, names ...string) bool {
	if !strings.HasPrefix(key, section) {
		return false
	}
	for _, n := range names {
		if strings.HasSuffix(key, n) && len(key) > len(section)+len(n) {
			return true
		}
	}
	return false
}

// checkConfiguredHooks refuses a hardened pull (ErrHookConfigured) when one
// of the hooks defined in configuration (entries: hook.<name>.command and
// hook.<name>.event) could run although every event is switched off
// (hardenArgs): an event envmgr does not know, or a git older than
// hookSwitchFrom or whose version cannot be read (one `git <overrides> -C
// dir version`). With no command defined nothing can run, and git is not
// asked.
func checkConfiguredHooks(ctx context.Context, env []string, dir string, prefix []string, entries []configEntry) error {
	command := ""
	for _, e := range entries {
		if strings.HasSuffix(e.key, ".command") && command == "" {
			command = e.key
		}
	}
	if command == "" {
		return nil
	}
	for _, e := range entries {
		if strings.HasSuffix(e.key, ".event") && e.value != "" && !slices.Contains(hookEvents, e.value) {
			return fmt.Errorf("%w: %s names the event %s, which envmgr does not switch off", ErrHookConfigured, Printable(e.key), Printable(e.value))
		}
	}
	v, err := gitVersion(ctx, env, dir, prefix)
	if err != nil {
		return err
	}
	if !gitVersionAtLeast(v, hookSwitchFrom[0], hookSwitchFrom[1]) {
		return fmt.Errorf("%w: %s is set and git %s cannot be told to skip it (%d.%d or newer can)", ErrHookConfigured, Printable(command), Printable(v), hookSwitchFrom[0], hookSwitchFrom[1])
	}
	return nil
}

// gitVersion is the version `git <prefix> -C dir version` prints ("2.56.1",
// "2.39.5 (Apple Git-154)"): its first line without "git version ".
func gitVersion(ctx context.Context, env []string, dir string, prefix []string) (string, error) {
	args := append(append([]string(nil), prefix...), "-C", dir, "version")
	q := exec.CommandContext(ctx, "git", args...)
	q.Env = env
	out := &limitedBuffer{max: 256}
	q.Stdout = out
	q.WaitDelay = gitWaitDelay
	if err := runTree(ctx, q); err != nil {
		return "", gitRunError(ctx, "version", err)
	}
	line, _, _ := strings.Cut(out.String(), "\n")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "git version ")), nil
}

// gitVersionAtLeast reports whether v (as gitVersion gives it) is
// major.minor or newer; false when v does not start with two numbers.
func gitVersionAtLeast(v string, major, minor int) bool {
	f := strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == ' ' || r == '-' })
	if len(f) < 2 {
		return false
	}
	ma, errMa := strconv.Atoi(f[0])
	mi, errMi := strconv.Atoi(f[1])
	if errMa != nil || errMi != nil || ma < 0 || mi < 0 {
		return false
	}
	return ma > major || (ma == major && mi >= minor)
}

// configEntry is one key and value of git's configuration.
type configEntry struct{ key, value string }

// configEntries reads the configuration entries of the repository at dir
// whose keys match the regular expression keys, with the overrides of opt
// before git's arguments (a hardened run runs as a process tree: runTree); an
// error when git is missing, fails or cannot be read. "No such entry" (exit
// status 1) is no error.
func configEntries(ctx context.Context, env []string, dir string, opt GitOptions, keys string) ([]configEntry, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, ErrGitMissing
	}
	// -z: "key\nvalue\0" per entry, so a value holding a newline stays whole
	args := append(gitPrefix(opt), "-C", dir, "config", "-z", "--get-regexp", keys)
	q := exec.CommandContext(ctx, "git", args...)
	q.Env = env
	q.WaitDelay = gitWaitDelay
	var stdout bytes.Buffer
	q.Stdout = &stdout
	err := gitRun(ctx, q, opt.Hardened)
	b := stdout.Bytes()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(b) == 0 && ctx.Err() == nil {
		return nil, nil // no remote configured
	}
	if err != nil {
		return nil, gitRunError(ctx, "config", err)
	}
	var urls []configEntry
	for _, entry := range strings.Split(string(b), "\x00") {
		if k, v, ok := strings.Cut(entry, "\n"); ok && v != "" {
			urls = append(urls, configEntry{k, v})
		}
	}
	return urls, nil
}

// isTerminal reports whether out is a terminal. git shows progress only on a
// terminal; its output now goes through a pipe (to be redacted), so it is
// asked for progress explicitly when the user would have seen it.
func isTerminal(out io.Writer) bool {
	f, ok := out.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// gitEnviron is the environment git runs with: opt.Env (else os.Environ())
// with the active profile's variables put back as they were
// (shell.CleanEnviron), then only the variables of keepGitVar, then the
// hardening variables: git-lfs downloads nothing on checkout
// (GIT_LFS_SKIP_SMUDGE) and git may use only the file, git, http, https and
// ssh transports (GIT_ALLOW_PROTOCOL; ext, fd and other helpers are never
// allowed). So a variable from the parent environment (GIT_SSH_COMMAND,
// GIT_CONFIG_*, GIT_EXEC_PATH, GIT_ASKPASS, SSH_ASKPASS...) cannot make git
// run a program or read another configuration.
func gitEnviron(opt GitOptions) []string {
	base := opt.Env
	if base == nil {
		base = os.Environ()
	}
	var env []string
	for _, kv := range shell.CleanEnviron(base) {
		if k, _, ok := strings.Cut(kv, "="); ok && keepGitVar(k) {
			env = append(env, kv)
		}
	}
	env = setEnv(env, "GIT_LFS_SKIP_SMUDGE", "1")
	return setEnv(env, "GIT_ALLOW_PROTOCOL", gitAllowedProtocols)
}

// gitAllowedProtocols are the transports git may use (GIT_ALLOW_PROTOCOL);
// "file" covers local paths too.
const gitAllowedProtocols = "file:git:http:https:ssh"

// gitKeptVars are the variables git and the programs it starts (ssh, a
// credential helper) are given; any case matches.
var gitKeptVars = []string{
	"PATH", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "USER", "USERNAME", "LOGNAME", "SHELL",
	"TMPDIR", "TMP", "TEMP", "TZ", "TERM", "LANG", "LANGUAGE",
	"XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS",
	"SSH_AUTH_SOCK", "SSH_AGENT_PID",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE",
	// Windows
	"SYSTEMROOT", "WINDIR", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
	"PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432", "COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)",
	"COMMONPROGRAMW6432", "ALLUSERSPROFILE", "PUBLIC", "USERDOMAIN", "COMPUTERNAME",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "OS",
}

// keepGitVar reports whether git is given the variable k: one of gitKeptVars
// or a locale variable (LC_*).
func keepGitVar(k string) bool {
	if strings.HasPrefix(k, "LC_") {
		return true
	}
	for _, v := range gitKeptVars {
		if strings.EqualFold(k, v) {
			return true
		}
	}
	return false
}

// hardening are the options every git command envmgr runs starts with: no
// hooks (the repository's .git/hooks or a hooksPath from its configuration
// would run with pull), no fsmonitor program, no ext:: transport and no
// submodule recursion, whatever git's configuration says.
func hardening() []string {
	return []string{
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false",
		"-c", "protocol.ext.allow=never",
		"-c", "submodule.recurse=false",
	}
}

// git runs git with args; repo is the repository whose configuration may name
// an ssh command ("" for a clone: only the user's and the system's). Its
// stdout and stderr go to out through a redactWriter for sources; stdin is
// opt.Stdin (git and ssh ask their questions on the terminal itself, not on
// these streams, so prompting is unchanged).
func git(ctx context.Context, out io.Writer, opt GitOptions, repo string, sources []string, args ...string) error {
	if opt.Hardened && opt.hooksDir == "" {
		return errHardenedNeedsService
	}
	if _, err := exec.LookPath("git"); err != nil {
		return ErrGitMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	name := args[0]
	if name == "-C" && len(args) > 2 {
		name = args[2]
	}
	env := gitEnviron(opt)
	stdin := opt.Stdin
	if opt.Hardened {
		// again right before git (and its ssh configuration query) starts
		if err := checkHooksDir(opt.hooksDir, repo); err != nil {
			return err
		}
		env = hardenEnv(env, repo)
		stdin = nil // the null device
		opt.NoPrompt = true
	}
	if opt.NoPrompt {
		env = noPromptEnvWith(ctx, env, repo, opt)
	}
	w := newRedactWriter(out, sources...)
	cmd := exec.CommandContext(ctx, "git", append(gitPrefix(opt), args...)...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.WaitDelay = gitWaitDelay
	err := gitRun(ctx, cmd, opt.Hardened)
	if cerr := w.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return gitRunError(ctx, name, err)
	}
	return nil
}

// noPromptEnvWith returns env with git's terminal prompt off and, when
// nothing else says how to run ssh, ssh in batch mode. Its configuration
// query (sshConfigured) starts with the overrides of opt.
func noPromptEnvWith(ctx context.Context, env []string, repo string, opt GitOptions) []string {
	out := setEnv(env, "GIT_TERMINAL_PROMPT", "0")
	if lookupEnv(env, "GIT_SSH_COMMAND") != "" || lookupEnv(env, "GIT_SSH") != "" {
		return out
	}
	if sshConfigured(ctx, env, repo, opt) {
		return out // the user's own ssh command stays
	}
	return setEnv(out, "GIT_SSH_COMMAND", "ssh -o BatchMode=yes")
}

// sshConfigured reports whether git's configuration sets core.sshCommand for
// a command in repo: its own configuration included, or for a clone (repo "")
// only the system, global and command-line ones. The clone query runs in a
// new empty folder that git may not search above, so a repository around the
// current folder is not read. Reading configuration runs no program. The
// overrides of opt go before git's arguments, and a hardened run runs as a
// process tree (runTree).
func sshConfigured(ctx context.Context, env []string, repo string, opt GitOptions) bool {
	args := gitPrefix(opt)
	q := exec.CommandContext(ctx, "git")
	if repo != "" {
		args = append(args, "-C", repo)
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
	q.Args = append(append(q.Args, args...), "config", "--get", "core.sshCommand")
	q.WaitDelay = gitWaitDelay
	var out bytes.Buffer
	q.Stdout = &out
	err := gitRun(ctx, q, opt.Hardened)
	return err == nil && strings.TrimSpace(out.String()) != ""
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
