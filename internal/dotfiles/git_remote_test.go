package dotfiles

// Phase E, section 6 of the design note (git hardening) and section 11 group
// 8: every git run a parent starts (the remote pull, RepoState, the plan id's
// HEAD) carries the command-line overrides, runs only with its fixed
// argument list in a scrubbed environment, refuses before git pull when the
// repository says so, and stops at its deadline.
//
// The fake git is this test binary itself, copied as git(.exe) into a temp
// folder that is the whole PATH: TestMain runs it as the fake when
// fakeGitRecordEnv is set. It records argv, environment and stdin and answers
// as its mode says. Real git runs only on throwaway repositories in temp
// folders with a sandboxed configuration (gitSandbox).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	fakeGitRecordEnv = "ENVMGR_DOTFILES_FAKE_GIT_RECORD"
	fakeGitModeEnv   = "ENVMGR_DOTFILES_FAKE_GIT_MODE"
)

// Modes of the fake git.
const (
	fakeGitClean      = "clean"      // a clean work tree on main with upstream origin/main
	fakeGitDirty      = "dirty"      // one changed tracked file
	fakeGitNoUpstream = "noupstream" // main without an upstream
	fakeGitInitial    = "initial"    // no commit yet
	fakeGitSlow       = "slow"       // every command sleeps for a minute
	fakeGitURLCreds   = "urlcreds"   // remote.origin.url holds a credential; pull prints it and fails
	fakeGitBadOID     = "badoid"     // status prints an object id that is not one
)

const fakeOID = "0123456789abcdef0123456789abcdef01234567"

func TestMain(m *testing.M) {
	if rec := os.Getenv(fakeGitRecordEnv); rec != "" {
		os.Exit(fakeGitMain(rec, os.Getenv(fakeGitModeEnv)))
	}
	os.Exit(m.Run())
}

type fakeGitCall struct {
	Args  []string `json:"args"`
	Env   []string `json:"env"`
	Stdin string   `json:"stdin"`
}

func fakeGitMain(rec, mode string) int {
	call := fakeGitCall{Args: os.Args[1:], Env: os.Environ(), Stdin: "unknown"}
	if fi, err := os.Stdin.Stat(); err == nil {
		switch {
		case fi.Mode()&os.ModeNamedPipe != 0:
			call.Stdin = "pipe"
		case fi.Mode().IsRegular():
			call.Stdin = "file"
		case fi.Mode()&os.ModeCharDevice != 0:
			call.Stdin = "char"
		default:
			call.Stdin = "other"
		}
	}
	b, _ := json.Marshal(call)
	f, err := os.OpenFile(rec, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 90
	}
	f.Write(append(b, '\n'))
	f.Close()
	if mode == fakeGitSlow {
		time.Sleep(time.Minute)
		return 0
	}
	switch fakeGitCommand(call.Args) {
	case "status":
		switch mode {
		case fakeGitInitial:
			fmt.Print("# branch.oid (initial)\n# branch.head main\n")
		case fakeGitNoUpstream:
			fmt.Print("# branch.oid " + fakeOID + "\n# branch.head main\n")
		case fakeGitBadOID:
			fmt.Print("# branch.oid xyz\n# branch.head main\n")
		default:
			fmt.Print("# branch.oid " + fakeOID + "\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +0 -0\n")
			if mode == fakeGitDirty {
				fmt.Print("1 .M N... 100644 100644 100644 " + fakeOID + " " + fakeOID + " .zshrc\n")
			}
		}
	case "rev-parse":
		if mode == fakeGitInitial {
			return 1
		}
		fmt.Println(fakeOID)
	case "config":
		if mode == fakeGitURLCreds && slices.Contains(call.Args, "--get-regexp") {
			fmt.Print("remote.origin.url\nhttps://user:s3cr3tvalue@example.invalid/x.git\x00")
			return 0
		}
		return 1
	case "pull":
		if mode == fakeGitURLCreds {
			fmt.Fprintln(os.Stderr, "fatal: unable to access 'https://user:s3cr3tvalue@example.invalid/x.git/'")
			return 1
		}
	}
	return 0
}

// fakeGitCommand is git's command in args: the first argument after the -c
// and -C pairs.
func fakeGitCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-c", "-C":
			i++
		default:
			return args[i]
		}
	}
	return ""
}

type fakeGitRecorder struct{ path string }

func (r fakeGitRecorder) calls(t *testing.T) []fakeGitCall {
	t.Helper()
	b, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []fakeGitCall
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c fakeGitCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// reset forgets the calls recorded so far.
func (r fakeGitRecorder) reset(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(r.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeGit makes this test binary the only git on PATH, in mode.
func fakeGit(t *testing.T, mode string) fakeGitRecorder {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := fakeGitRecorder{filepath.Join(t.TempDir(), "calls.jsonl")}
	t.Setenv("PATH", dir)
	t.Setenv(fakeGitRecordEnv, rec.path)
	t.Setenv(fakeGitModeEnv, mode)
	return rec
}

// hostileGitEnv puts configuration and repository variables into this
// process's environment that a hardened run must not pass on.
func hostileGitEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_PARAMETERS":   "'core.hooksPath'='/evil'",
		"GIT_CONFIG_COUNT":        "1",
		"GIT_CONFIG_KEY_0":        "core.fsmonitor",
		"GIT_CONFIG_VALUE_0":      "/evil/fsmonitor",
		"GIT_DIR":                 filepath.Join(t.TempDir(), "elsewhere"),
		"GIT_WORK_TREE":           t.TempDir(),
		"GIT_ASKPASS":             "/evil/askpass",
		"SSH_ASKPASS":             "/evil/askpass",
		"GIT_ALLOW_PROTOCOL":      "ext:file",
		"GIT_OPTIONAL_LOCKS":      "1",
		"GIT_CEILING_DIRECTORIES": "",
	} {
		t.Setenv(k, v)
	}
	t.Setenv("GIT_SSH_COMMAND", "")
	os.Unsetenv("GIT_SSH_COMMAND")
	t.Setenv("GIT_SSH", "")
	os.Unsetenv("GIT_SSH")
}

func envValue(env []string, key string) (string, bool) {
	v, ok := "", false
	for _, kv := range env {
		if k, val, found := strings.Cut(kv, "="); found && envKeyEqual(k, key) {
			v, ok = val, true
		}
	}
	return v, ok
}

// checkHardenedCall fails unless call is exactly git <overrides> -C repo
// <tail> in a scrubbed environment with the null device as stdin.
func checkHardenedCall(t *testing.T, call fakeGitCall, hooks, repo string, tail ...string) {
	t.Helper()
	want := append(append(hardenArgs(hooks), "-C", repo), tail...)
	if !slices.Equal(call.Args, want) {
		t.Errorf("argv\n got %q\nwant %q", call.Args, want)
	}
	for _, k := range []string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_DIR", "GIT_WORK_TREE"} {
		if v, ok := envValue(call.Env, k); ok {
			t.Errorf("%s=%q reached git", k, v)
		}
	}
	for k, w := range map[string]string{
		"GIT_ALLOW_PROTOCOL":      "https:ssh:file",
		"GIT_OPTIONAL_LOCKS":      "0",
		"GIT_ASKPASS":             "",
		"SSH_ASKPASS":             "",
		"SSH_ASKPASS_REQUIRE":     "never",
		"GCM_INTERACTIVE":         "never",
		"GIT_TERMINAL_PROMPT":     "0",
		"GIT_CEILING_DIRECTORIES": filepath.Dir(repo),
	} {
		if v, ok := envValue(call.Env, k); !ok || v != w {
			t.Errorf("%s=%q (set %v), want %q", k, v, ok, w)
		}
	}
	if call.Stdin == "pipe" || call.Stdin == "file" {
		t.Errorf("git's stdin is a %s, not the null device", call.Stdin)
	}
}

// fakeRepo is a world whose repository has a .git folder (for the fake git)
// and a manifest, registered.
func fakeRepo(t *testing.T) (world, Service) {
	t.Helper()
	w := newWorld(t)
	s := w.svc(t, threeLinks)
	if err := os.MkdirAll(filepath.Join(w.repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return w, s
}

func hooksOf(t *testing.T, s Service) string {
	t.Helper()
	abs, err := filepath.Abs(s.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(abs, NoHooksDir)
}

// Every git run of RepoState, the hardened pull and the plan id carries the
// overrides and exactly its fixed arguments; none sees the inherited
// configuration variables; stdin is the null device even when a caller
// gives one.
func TestHardenedRunsFixedArgsAndScrubbedEnv(t *testing.T) {
	w, s := fakeRepo(t)
	rec := fakeGit(t, fakeGitClean)
	hostileGitEnv(t)
	hooks := hooksOf(t, s)

	st, err := s.RepoState(context.Background(), "", GitOptions{})
	if err != nil || st != (RepoState{Git: true, Branch: "main", Head: fakeOID[:12], Upstream: "origin/main"}) {
		t.Fatalf("RepoState: %+v %v", st, err)
	}
	calls := rec.calls(t)
	if len(calls) != 1 {
		t.Fatalf("RepoState ran git %d times: %+v", len(calls), calls)
	}
	checkHardenedCall(t, calls[0], hooks, w.repo, statusArgs...)
	if fi, err := os.Stat(hooks); err != nil || !fi.IsDir() {
		t.Fatalf("the hooks folder: %v", err)
	}

	rec.reset(t)
	var log bytes.Buffer
	opt := GitOptions{NoPrompt: true, Hardened: true, Env: RemoteGitEnv(os.Environ()), Stdin: strings.NewReader("yes\n")}
	if repo, err := s.Pull(context.Background(), "", &log, opt); err != nil || repo != w.repo {
		t.Fatalf("hardened pull: %s %v\n%s", repo, err, log.String())
	}
	calls = rec.calls(t)
	want := [][]string{
		statusArgs,
		{"config", "-z", "--get-regexp", `^(remote\..*\.(url|pushurl)|branch\..*\.remote)$`},
		{"config", "--get", "core.sshCommand"},
		{"pull", "--ff-only"},
	}
	if len(calls) != len(want) {
		t.Fatalf("hardened pull ran %d git commands: %+v", len(calls), calls)
	}
	for i, c := range calls {
		checkHardenedCall(t, c, hooks, w.repo, want[i]...)
	}
	// the environment given (not os.Environ) is scrubbed as well
	rec.reset(t)
	opt.Env = append(os.Environ(), "GIT_CONFIG_KEY_0=core.fsmonitor")
	if _, err := s.Pull(context.Background(), "", &log, opt); err != nil {
		t.Fatal(err)
	}
	if calls = rec.calls(t); len(calls) != len(want) {
		t.Fatalf("hardened pull ran %d git commands: %+v", len(calls), calls)
	}
	for i, c := range calls {
		checkHardenedCall(t, c, hooks, w.repo, want[i]...)
	}

	rec.reset(t)
	res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
	if err != nil || !ValidPlanID(res.PlanID) {
		t.Fatalf("plan id: %q %v", res.PlanID, err)
	}
	calls = rec.calls(t)
	if len(calls) != 1 {
		t.Fatalf("the plan id ran git %d times: %+v", len(calls), calls)
	}
	checkHardenedCall(t, calls[0], hooks, w.repo, revParseArgs...)
}

// A plain Link (real or dry run) computes no plan id and runs no git; an id
// costs exactly one rev-parse.
func TestPlanIDOnlyWhenAsked(t *testing.T) {
	w, s := fakeRepo(t)
	rec := fakeGit(t, fakeGitClean)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	if res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true}); err != nil || res.PlanID != "" {
		t.Fatalf("dry run: %q %v", res.PlanID, err)
	}
	if res, err := s.Link(context.Background(), LinkOptions{Copy: true}); err != nil || res.PlanID != "" || res.Failed() != 0 {
		t.Fatalf("link: %q %v %+v", res.PlanID, err, res.Actions)
	}
	if calls := rec.calls(t); len(calls) != 0 {
		t.Fatalf("a plain Link ran git: %+v", calls)
	}
	if _, err := os.Lstat(hooksOf(t, s)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a plain Link made the hooks folder: %v", err)
	}
	if res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: true}); err != nil || !ValidPlanID(res.PlanID) {
		t.Fatalf("WantPlanID: %q %v", res.PlanID, err)
	}
	if calls := rec.calls(t); len(calls) != 1 || fakeGitCommand(calls[0].Args) != "rev-parse" {
		t.Fatalf("WantPlanID ran %+v", calls)
	}
}

// A refusal from the repository's state runs nothing more: one status, no
// config query, no pull.
func TestHardenedPullGuardsRunNothingMore(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want error
	}{
		{fakeGitDirty, ErrRepoDirty},
		{fakeGitNoUpstream, ErrNoUpstream},
		{fakeGitInitial, ErrNoUpstream},
		{fakeGitBadOID, ErrGitFailed},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, s := fakeRepo(t)
			rec := fakeGit(t, tc.mode)
			_, err := s.Pull(context.Background(), "", io.Discard, GitOptions{Hardened: true, NoPrompt: true})
			if !errors.Is(err, tc.want) {
				t.Fatalf("pull: %v, want %v", err, tc.want)
			}
			if calls := rec.calls(t); len(calls) != 1 || fakeGitCommand(calls[0].Args) != "status" {
				t.Fatalf("after the refusal git ran %+v", calls)
			}
		})
	}

	t.Run("not a work tree", func(t *testing.T) {
		w := newWorld(t)
		s := w.svc(t, threeLinks) // no .git
		rec := fakeGit(t, fakeGitClean)
		if _, err := s.Pull(context.Background(), "", io.Discard, GitOptions{Hardened: true}); !errors.Is(err, ErrNotGit) {
			t.Fatalf("pull: %v", err)
		}
		if calls := rec.calls(t); len(calls) != 0 {
			t.Fatalf("git ran: %+v", calls)
		}
	})
	t.Run("git missing", func(t *testing.T) {
		_, s := fakeRepo(t)
		t.Setenv("PATH", t.TempDir())
		if _, err := s.Pull(context.Background(), "", io.Discard, GitOptions{Hardened: true}); !errors.Is(err, ErrGitMissing) {
			t.Fatalf("pull: %v", err)
		}
		if _, err := s.RepoState(context.Background(), "", GitOptions{}); !errors.Is(err, ErrGitMissing) {
			t.Fatalf("RepoState: %v", err)
		}
	})
	t.Run("hooks folder not empty", func(t *testing.T) {
		_, s := fakeRepo(t)
		rec := fakeGit(t, fakeGitClean)
		write(t, filepath.Join(hooksOf(t, s), "post-merge"), "#!/bin/sh\necho hi\n")
		if _, err := s.Pull(context.Background(), "", io.Discard, GitOptions{Hardened: true}); !errors.Is(err, ErrHooksDirNotEmpty) {
			t.Fatalf("pull: %v", err)
		}
		if _, err := s.RepoState(context.Background(), "", GitOptions{}); !errors.Is(err, ErrHooksDirNotEmpty) {
			t.Fatalf("RepoState: %v", err)
		}
		if _, err := s.Link(context.Background(), LinkOptions{DryRun: true, WantPlanID: true}); !errors.Is(err, ErrHooksDirNotEmpty) {
			t.Fatalf("plan id: %v", err)
		}
		if calls := rec.calls(t); len(calls) != 0 {
			t.Fatalf("git ran: %+v", calls)
		}
	})
}

// The hooks folder must be a plain, private folder of envmgr's own, outside
// the repository.
func TestNoHooksDirRules(t *testing.T) {
	home := t.TempDir()
	dir, err := noHooksDir(home, "")
	if err != nil || dir != filepath.Join(home, NoHooksDir) {
		t.Fatalf("noHooksDir: %s %v", dir, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Fatalf("mode %v, want 0700", fi.Mode().Perm())
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if _, err := noHooksDir(home, ""); !errors.Is(err, ErrHooksDirNotEmpty) {
			t.Fatalf("a folder others can write: %v", err)
		}
		os.Chmod(dir, 0o700)
	}
	if _, err := noHooksDir("", ""); err == nil {
		t.Fatal("no envmgr home accepted")
	}
	// inside the repository (an old registration at ENVMGR_HOME/dotfiles)
	if _, err := noHooksDir(home, filepath.Join(home, "dotfiles")); !errors.Is(err, ErrHooksDirNotEmpty) {
		t.Fatalf("hooks folder inside the repository: %v", err)
	}
	if _, err := noHooksDir(home, home); !errors.Is(err, ErrHooksDirNotEmpty) {
		t.Fatalf("hooks folder inside the repository: %v", err)
	}
	// a file where the folder belongs
	odd := t.TempDir()
	write(t, filepath.Join(odd, "dotfiles", "no-hooks"), "x")
	if _, err := noHooksDir(odd, ""); err == nil {
		t.Fatal("a file as the hooks folder accepted")
	}
	// a link where the folder belongs
	other := t.TempDir()
	lnk := t.TempDir()
	if err := os.MkdirAll(filepath.Join(lnk, "dotfiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(lnk, "dotfiles", "no-hooks")); err == nil {
		if _, err := noHooksDir(lnk, ""); !errors.Is(err, ErrHooksDirNotEmpty) {
			t.Fatalf("a link as the hooks folder: %v", err)
		}
	}
}

// A git that does not finish stops at the deadline with ErrGitTimeout,
// well before git's wait delay.
func TestHardenedGitTimeout(t *testing.T) {
	_, s := fakeRepo(t)
	fakeGit(t, fakeGitSlow)
	for name, run := range map[string]func(ctx context.Context) error{
		"RepoState": func(ctx context.Context) error {
			_, err := s.RepoState(ctx, "", GitOptions{})
			return err
		},
		"pull": func(ctx context.Context) error {
			_, err := s.Pull(ctx, "", io.Discard, GitOptions{Hardened: true, NoPrompt: true})
			return err
		},
		"plan id": func(ctx context.Context) error {
			_, err := s.Link(ctx, LinkOptions{DryRun: true, Copy: true, WantPlanID: true})
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		start := time.Now()
		err := run(ctx)
		cancel()
		if !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: %v", name, err)
		}
		if d := time.Since(start); d > gitWaitDelay-time.Second {
			t.Fatalf("%s took %v", name, d)
		}
	}
}

// A credential in a remote URL never comes back in an error and is redacted
// in what git prints; an upstream never carries a URL.
func TestHardenedPullRedactsCredentials(t *testing.T) {
	_, s := fakeRepo(t)
	fakeGit(t, fakeGitURLCreds)
	var log bytes.Buffer
	_, err := s.Pull(context.Background(), "", &log, GitOptions{Hardened: true, NoPrompt: true})
	if !errors.Is(err, ErrGitFailed) {
		t.Fatalf("pull: %v", err)
	}
	if strings.Contains(err.Error(), "s3cr3tvalue") || strings.Contains(log.String(), "s3cr3tvalue") {
		t.Fatalf("the credential leaked: %v\n%s", err, log.String())
	}
	if !strings.Contains(log.String(), "***") {
		t.Fatalf("git's output was not passed on redacted:\n%s", log.String())
	}
}

// gitSandbox points HOME and git's configuration at temp folders (git reads
// none of the user's or the system's files; the sandbox config trusts every
// folder so the throwaway repositories pass git's ownership check) and
// returns git's environment for the test's own git commands.
func gitSandbox(t *testing.T) []string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	h := t.TempDir()
	cfg := filepath.Join(h, "gitconfig")
	write(t, cfg, "[safe]\n\tdirectory = *\n[user]\n\tname = t\n\temail = t@t\n[init]\n\tdefaultBranch = main\n")
	for k, v := range map[string]string{
		"HOME": h, "USERPROFILE": h, "XDG_CONFIG_HOME": filepath.Join(h, ".config"),
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": cfg,
	} {
		t.Setenv(k, v)
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_SSH_COMMAND", "GIT_SSH", "GIT_ALLOW_PROTOCOL", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_TERMINAL_PROMPT"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	return os.Environ()
}

// gitIn runs the test's own git command in dir; it fails the test (skips
// when git is too old for it).
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remoteWorld is a world whose repository is a clone of a temp bare origin
// (branch main tracking origin/main), registered, with seed a second clone
// that pushes to origin.
type remoteWorld struct {
	world
	s            Service
	origin, seed string
	clone        string // the registered repository
}

func newRemoteWorld(t *testing.T, links string) remoteWorld {
	t.Helper()
	gitSandbox(t)
	w := newWorld(t)
	rw := remoteWorld{world: w, origin: filepath.Join(w.root, "origin.git"), seed: filepath.Join(w.root, "seed")}
	rw.clone = filepath.Join(w.home, "dots")
	gitIn(t, w.root, "init", "-q", "--bare", rw.origin)
	gitIn(t, rw.origin, "symbolic-ref", "HEAD", "refs/heads/main")
	gitIn(t, w.root, "init", "-q", rw.seed)
	write(t, filepath.Join(rw.seed, ".zshrc"), "# zsh v1")
	write(t, filepath.Join(rw.seed, ManifestFile), `{"links": [`+links+`]}`)
	gitIn(t, rw.seed, "add", "-A")
	gitIn(t, rw.seed, "commit", "-qm", "v1")
	gitIn(t, rw.seed, "push", "-q", rw.origin, "HEAD:refs/heads/main")
	gitIn(t, w.root, "clone", "-q", rw.origin, rw.clone)
	rw.s = Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	if err := rw.s.Store.SaveConfig(Config{Dir: rw.clone}); err != nil {
		t.Fatal(err)
	}
	return rw
}

// push commits a change of path in seed and pushes it to origin.
func (rw remoteWorld) push(t *testing.T, path, content string) string {
	t.Helper()
	write(t, filepath.Join(rw.seed, path), content)
	gitIn(t, rw.seed, "add", "-A")
	gitIn(t, rw.seed, "commit", "-qm", "change "+path)
	gitIn(t, rw.seed, "push", "-q", rw.origin, "HEAD:refs/heads/main")
	return gitIn(t, rw.seed, "rev-parse", "HEAD")
}

func (rw remoteWorld) head(t *testing.T) string {
	t.Helper()
	return gitIn(t, rw.clone, "rev-parse", "HEAD")
}

func (rw remoteWorld) pull(t *testing.T) (*bytes.Buffer, error) {
	t.Helper()
	var log bytes.Buffer
	_, err := rw.s.Pull(context.Background(), "", &log, GitOptions{NoPrompt: true, Hardened: true, Env: RemoteGitEnv(os.Environ())})
	return &log, err
}

// The remote pull fast-forwards; in link mode a linked file shows the pulled
// content at once, with no link run (decision 13).
func TestHardenedPullFastForwardsLinkedFiles(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	linked := false
	if err := os.Symlink(filepath.Join(rw.clone, ".zshrc"), filepath.Join(rw.root, "probe")); err == nil {
		linked = true
		res, err := rw.s.Link(context.Background(), LinkOptions{})
		if err != nil || res.Failed() != 0 {
			t.Fatalf("link: %v %+v", err, res.Actions)
		}
	}
	before, err := rw.s.RepoState(context.Background(), "", GitOptions{})
	if err != nil || !before.Git || before.Branch != "main" || before.Upstream != "origin/main" || before.Dirty != 0 {
		t.Fatalf("state before: %+v %v", before, err)
	}
	want := rw.push(t, ".zshrc", "# zsh v2")
	if log, err := rw.pull(t); err != nil {
		t.Fatalf("pull: %v\n%s", err, log)
	}
	if got := rw.head(t); got != want {
		t.Fatalf("HEAD %s, want %s", got, want)
	}
	after, err := rw.s.RepoState(context.Background(), "", GitOptions{})
	if err != nil || after.Head != want[:12] || after.Head == before.Head {
		t.Fatalf("state after: %+v %v", after, err)
	}
	if linked {
		if b, _ := os.ReadFile(filepath.Join(rw.home, ".zshrc")); string(b) != "# zsh v2" {
			t.Fatalf("the linked file shows %q after the pull", b)
		}
	}
}

// Each guard refuses before git pull: HEAD stays where it was although
// origin has a new commit.
func TestHardenedPullRefusals(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	start := rw.head(t)
	rw.push(t, ".zshrc", "# zsh v2")
	refused := func(name string, want error) {
		t.Helper()
		if _, err := rw.pull(t); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", name, err, want)
		}
		if got := rw.head(t); got != start {
			t.Fatalf("%s: HEAD moved to %s", name, got)
		}
	}

	write(t, filepath.Join(rw.clone, ".zshrc"), "# local edit")
	refused("local changes", ErrRepoDirty)
	gitIn(t, rw.clone, "checkout", "-q", "--", ".zshrc")

	gitIn(t, rw.clone, "checkout", "-q", "-b", "local")
	refused("no upstream", ErrNoUpstream)
	gitIn(t, rw.clone, "checkout", "-q", "main")

	marker := filepath.Join(rw.root, "helper-ran")
	gitIn(t, rw.clone, "config", "remote.origin.pushurl", "ext::sh -c touch% "+filepath.ToSlash(marker))
	refused("remote helper", ErrRemoteHelperRemote)
	gitIn(t, rw.clone, "config", "--unset", "remote.origin.pushurl")
	if exists(marker) {
		t.Fatal("the remote helper ran")
	}

	hook := filepath.Join(rw.envmgr, NoHooksDir, "post-merge")
	write(t, hook, "#!/bin/sh\n")
	refused("hooks folder", ErrHooksDirNotEmpty)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	_, err := rw.pull(t)
	os.Setenv("PATH", path)
	if !errors.Is(err, ErrGitMissing) {
		t.Fatalf("git missing: %v", err)
	}
	if got := rw.head(t); got != start {
		t.Fatalf("git missing: HEAD moved to %s", got)
	}

	// the control: nothing else stood in the way
	if log, err := rw.pull(t); err != nil || rw.head(t) == start {
		t.Fatalf("pull after the refusals: %v\n%s", err, log)
	}
}

// A folder inside another work tree, without a .git of its own, is not a
// work tree: git never takes the repository around it.
func TestRepoStateNotTheRepositoryAround(t *testing.T) {
	gitSandbox(t)
	outer := t.TempDir()
	gitIn(t, outer, "init", "-q")
	inner := filepath.Join(outer, "dots")
	write(t, filepath.Join(inner, ".zshrc"), "x")
	s := Service{Store: Store{Dir: t.TempDir()}}
	if st, err := s.RepoState(context.Background(), inner, GitOptions{}); err != nil || st.Git {
		t.Fatalf("RepoState: %+v %v", st, err)
	}
	if h, err := s.planHead(context.Background(), inner); err != nil || h != "" {
		t.Fatalf("plan HEAD: %q %v", h, err)
	}
	// a .git that is no repository (empty): plain git goes on to the
	// repository around it; the ceiling stops it there
	if err := os.Mkdir(filepath.Join(inner, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, inner, "status") // the control: without the ceiling git takes outer
	if st, err := s.RepoState(context.Background(), inner, GitOptions{}); !errors.Is(err, ErrGitFailed) || st.Git {
		t.Fatalf("RepoState took the repository around the folder: %+v %v", st, err)
	}
	if h, err := s.planHead(context.Background(), inner); !errors.Is(err, ErrGitFailed) || h != "" {
		t.Fatalf("plan HEAD took the repository around the folder: %q %v", h, err)
	}
}

// Nothing a repository or the environment configures runs during a hardened
// pull or status: a hook in .git/hooks, a core.hooksPath into the pulled work
// tree, an fsmonitor program, an askpass program, an insteadOf rewrite to
// ext:: allowed by the repository's own configuration.
func TestHardenedPullRunsNothingConfigured(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	markers := filepath.Join(rw.root, "markers")
	if err := os.MkdirAll(markers, 0o755); err != nil {
		t.Fatal(err)
	}
	script := func(name string) string {
		p := filepath.Join(rw.root, "scripts", name)
		write(t, p, "#!/bin/sh\necho ran > '"+filepath.ToSlash(filepath.Join(markers, name))+"'\nexit 1\n")
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ran := func() []string {
		ents, _ := os.ReadDir(markers)
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		return names
	}

	// a post-merge hook in .git/hooks
	hook := filepath.Join(rw.clone, ".git", "hooks", "post-merge")
	write(t, hook, "#!/bin/sh\necho ran > '"+filepath.ToSlash(filepath.Join(markers, "git-hooks"))+"'\n")
	os.Chmod(hook, 0o755)
	// an fsmonitor program
	gitIn(t, rw.clone, "config", "core.fsmonitor", filepath.ToSlash(script("fsmonitor")))
	// an askpass program in the agent's environment
	t.Setenv("GIT_ASKPASS", filepath.ToSlash(script("askpass")))
	t.Setenv("SSH_ASKPASS", filepath.ToSlash(script("ssh-askpass")))

	rw.push(t, ".zshrc", "# zsh v2")
	if _, err := rw.s.RepoState(context.Background(), "", GitOptions{}); err != nil {
		t.Fatal(err)
	}
	if log, err := rw.pull(t); err != nil {
		t.Fatalf("pull: %v\n%s", err, log)
	}
	if names := ran(); len(names) != 0 {
		t.Fatalf("ran during a hardened status and pull: %v", names)
	}

	// a core.hooksPath into the work tree whose pulled hook writes a marker
	gitIn(t, rw.clone, "config", "core.hooksPath", "hooks")
	// executable on disk as well (where git tracks file modes, push's add -A
	// would otherwise commit it without the bit) and in the index (where it
	// does not)
	seedHook := filepath.Join(rw.seed, "hooks", "post-merge")
	write(t, seedHook, "#!/bin/sh\necho ran > '"+filepath.ToSlash(filepath.Join(markers, "worktree-hooks"))+"'\n")
	if err := os.Chmod(seedHook, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, rw.seed, "add", "--chmod=+x", filepath.Join("hooks", "post-merge"))
	rw.push(t, ".zshrc", "# zsh v3")
	if log, err := rw.pull(t); err != nil {
		t.Fatalf("pull: %v\n%s", err, log)
	}
	if names := ran(); len(names) != 0 {
		t.Fatalf("ran during a hardened pull: %v", names)
	}

	// the control: a plain pull runs the pulled hook (so the test above
	// could have failed)
	rw.push(t, ".zshrc", "# zsh v4")
	gitIn(t, rw.clone, "pull", "-q", "--ff-only")
	if !slices.Contains(ran(), "worktree-hooks") {
		t.Fatalf("a plain pull did not run the hook here (ran %v); the test proves nothing", ran())
	}

	// an insteadOf rewrite to ext::, allowed by the repository's own
	// protocol.ext.allow: GIT_ALLOW_PROTOCOL still refuses it
	url := gitIn(t, rw.clone, "config", "--get", "remote.origin.url")
	gitIn(t, rw.clone, "config", "protocol.ext.allow", "always")
	gitIn(t, rw.clone, "config", "url.ext::sh -c touch% "+filepath.ToSlash(filepath.Join(markers, "ext"))+".insteadOf", url)
	rw.push(t, ".zshrc", "# zsh v5")
	if _, err := rw.pull(t); !errors.Is(err, ErrGitFailed) {
		t.Fatalf("pull through ext::: %v", err)
	}
	if slices.Contains(ran(), "ext") {
		t.Fatal("the ext:: command ran during a hardened pull")
	}
}
