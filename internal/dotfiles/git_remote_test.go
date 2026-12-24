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
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	fakeGitRecordEnv  = "ENVMGR_DOTFILES_FAKE_GIT_RECORD"
	fakeGitModeEnv    = "ENVMGR_DOTFILES_FAKE_GIT_MODE"
	fakeGitVersionEnv = "ENVMGR_DOTFILES_FAKE_GIT_VERSION" // what `git version` prints after "git version "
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
	fakeGitHookCmd    = "hookcmd"    // a hook defined in configuration for post-merge
	fakeGitHookOdd    = "hookodd"    // a hook defined in configuration for an event envmgr does not know
	fakeGitUploadPack = "uploadpack" // remote.origin.uploadpack is set
	fakeGitFillHooks  = "fillhooks"  // the configuration query puts a file into the hooks folder
	fakeGitFillEarly  = "fillearly"  // status (clean) puts a file into the hooks folder
)

// fillHooksFolder puts a file into the hooks folder that args name (as
// core.hooksPath), as another process of the same user could.
func fillHooksFolder(args []string) {
	for _, a := range args {
		if dir, ok := strings.CutPrefix(a, "core.hooksPath="); ok {
			os.WriteFile(filepath.Join(dir, "post-merge"), []byte("#!/bin/sh\n"), 0o600)
		}
	}
}

const fakeOID = "0123456789abcdef0123456789abcdef01234567"

func TestMain(m *testing.M) {
	// git gets a fixed list of variables; the fake git's own must reach it
	gitKeptVars = append(gitKeptVars, fakeGitRecordEnv, fakeGitModeEnv, fakeGitVersionEnv, fakeGitHoldEnv, fakeGitHoldDirEnv, fakeGitHoldExitEnv)
	if os.Getenv(fakeGitChildEnv) != "" {
		time.Sleep(time.Minute) // a process the fake git started, holding its output open
		os.Exit(0)
	}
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
	if code, ok := fakeGitHold(call.Args); ok {
		return code
	}
	if mode == fakeGitSlow {
		time.Sleep(time.Minute)
		return 0
	}
	switch fakeGitCommand(call.Args) {
	case "status":
		if mode == fakeGitFillEarly {
			fillHooksFolder(call.Args)
		}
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
		if !slices.Contains(call.Args, "--get-regexp") {
			return 1
		}
		switch mode {
		case fakeGitURLCreds:
			fmt.Print("remote.origin.url\nhttps://user:s3cr3tvalue@example.invalid/x.git\x00")
		case fakeGitHookCmd:
			fmt.Print("remote.origin.url\nhttps://example.invalid/x.git\x00hook.lint.command\nsh tools/lint.sh\x00hook.lint.event\npost-merge\x00")
		case fakeGitHookOdd:
			fmt.Print("hook.lint.event\npost-merge\x00hook.lint.event\npost-fetch\x00hook.lint.command\nsh tools/lint.sh\x00")
		case fakeGitUploadPack:
			fmt.Print("remote.origin.url\n/srv/x.git\x00remote.origin.uploadpack\n/srv/up.sh\x00")
		case fakeGitFillHooks:
			fillHooksFolder(call.Args)
			return 1
		default:
			return 1
		}
	case "version":
		v, ok := os.LookupEnv(fakeGitVersionEnv)
		if !ok {
			v = "2.56.1"
		}
		fmt.Println("git version " + v)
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

// argvs is the argv of each recorded call as a failure message may show it
// (shownArgs): never the environment (it holds every variable of this
// machine; a test that checks a variable names it in its own message), a
// local path or a URL.
func argvs(calls []fakeGitCall) [][]string {
	out := make([][]string, len(calls))
	for i, c := range calls {
		out[i] = shownArgs(c.Args)
	}
	return out
}

// shownArgs is args with every local path and URL replaced: the folder after
// -C by <dir>, a key=value whose value is a path or a URL by key=<path>, and
// any other argument that names one by <redacted>. A failure message shows
// what git was asked to do, never where.
func shownArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		k, v, kv := strings.Cut(a, "=")
		switch {
		case i > 0 && args[i-1] == "-C":
			out[i] = "<dir>"
		case kv && namesPlace(v):
			out[i] = k + "=<path>"
		case namesPlace(a):
			out[i] = "<redacted>"
		default:
			out[i] = a
		}
	}
	return out
}

// namesPlace reports whether s reads as a local path or a URL.
func namesPlace(s string) bool {
	return filepath.IsAbs(s) || filepath.VolumeName(s) != "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) ||
		strings.Contains(s, "://") || strings.Contains(s, "@")
}

// shownActions is what a failure message shows of link actions: the op and
// the reason of each, never the item's paths, the backup or the error text.
func shownActions(actions []Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Op + "/" + a.Reason
	}
	return out
}

// shownValue is v as a failure message may show it: <path> for a path or a
// URL.
func shownValue(v string) string {
	if namesPlace(v) {
		return "<path>"
	}
	return v
}

// firstDiff is the index of the first element where a and b differ.
func firstDiff(a, b []string) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// Failure messages show no local path: a recorded call whose only
// difference is a folder still fails, at that index.
func TestShownArgsHidePlaces(t *testing.T) {
	args := []string{"-c", "core.hooksPath=" + filepath.Join(t.TempDir(), "no-hooks"), "-C", t.TempDir(), "clone", "https://user:pw@example.invalid/r.git", "pull", "--ff-only"}
	got := shownArgs(args)
	want := []string{"-c", "core.hooksPath=<path>", "-C", "<dir>", "clone", "<redacted>", "pull", "--ff-only"}
	if !slices.Equal(got, want) {
		t.Fatalf("shownArgs = %q, want %q", got, want)
	}
	if i := firstDiff([]string{"a", "b"}, []string{"a", "c"}); i != 1 {
		t.Fatalf("firstDiff = %d", i)
	}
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
		"GIT_CONFIG":              filepath.Join(t.TempDir(), "evil-config"),
		"GIT_COMMON_DIR":          filepath.Join(t.TempDir(), "common"),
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

// wantHardenArgs are the overrides every hardened git call must start with,
// written out here (not taken from hardenArgs), so a missing one fails.
func wantHardenArgs(hooks string) []string {
	args := []string{
		"-c", "core.hooksPath=" + hooks,
		"-c", "core.fsmonitor=",
		"-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false",
		"-c", "core.askPass=",
		// no automatic housekeeping after the pull: git would start `gc
		// --auto` or `maintenance run --auto`, detached by default, outside
		// the run envmgr bounds and kills
		"-c", "gc.auto=0",
		"-c", "gc.autoDetach=false",
		"-c", "maintenance.auto=false",
		"-c", "maintenance.autoDetach=false",
	}
	// every hook event of githooks(5) (git 2.56): hooks defined in
	// configuration (git 2.54 and later) do not use core.hooksPath
	for _, ev := range strings.Fields(`applypatch-msg pre-applypatch post-applypatch
		pre-commit pre-merge-commit prepare-commit-msg commit-msg post-commit
		pre-rebase post-checkout post-merge
		pre-push pre-receive update proc-receive post-receive post-update
		reference-transaction push-to-checkout pre-auto-gc post-rewrite
		sendemail-validate fsmonitor-watchman
		p4-changelist p4-prepare-changelist p4-post-changelist p4-pre-submit
		post-index-change`) {
		args = append(args, "-c", "hook."+ev+".enabled=false")
	}
	return args
}

// The fixed arguments of the hardened configuration queries and the pull.
var (
	wantConfigQuery = []string{"config", "-z", "--get-regexp", `^(remote\..*\.(url|pushurl|uploadpack)|branch\..*\.remote|hook\..*\.(command|event))$`}
	wantSSHQuery    = []string{"config", "--get", "core.sshCommand"}
	wantVersion     = []string{"version"}
	wantPull        = []string{"pull", "--ff-only", "--no-recurse-submodules", "--no-rebase"}
)

// checkHardenedCall fails unless call is exactly git <overrides> -C repo
// <tail> in a scrubbed environment with the null device as stdin.
func checkHardenedCall(t *testing.T, call fakeGitCall, hooks, repo string, tail ...string) {
	t.Helper()
	want := append(append(wantHardenArgs(hooks), "-C", repo), tail...)
	if !slices.Equal(call.Args, want) {
		t.Errorf("argv differs at %d (paths hidden)\n got %q\nwant %q", firstDiff(call.Args, want), shownArgs(call.Args), shownArgs(want))
	}
	for _, k := range []string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_CONFIG", "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE"} {
		if v, ok := envValue(call.Env, k); ok {
			t.Errorf("%s=%q reached git", k, shownValue(v))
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
			t.Errorf("%s=%q (set %v), want %q", k, shownValue(v), ok, shownValue(w))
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
		t.Fatalf("RepoState ran git %d times: %q", len(calls), argvs(calls))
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
		{"status", "--porcelain=v2", "--branch", "--untracked-files=no"},
		wantConfigQuery,
		wantSSHQuery,
		wantPull,
	}
	if len(calls) != len(want) {
		t.Fatalf("hardened pull ran %d git commands: %q", len(calls), argvs(calls))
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
		t.Fatalf("hardened pull ran %d git commands: %q", len(calls), argvs(calls))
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
		t.Fatalf("the plan id ran git %d times: %q", len(calls), argvs(calls))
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
		t.Fatalf("link: %q %v %v", res.PlanID, err, shownActions(res.Actions))
	}
	if calls := rec.calls(t); len(calls) != 0 {
		t.Fatalf("a plain Link ran git: %q", argvs(calls))
	}
	if _, err := os.Lstat(hooksOf(t, s)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a plain Link made the hooks folder: %v", err)
	}
	if res, err := s.Link(context.Background(), LinkOptions{DryRun: true, Copy: true, WantPlanID: true}); err != nil || !ValidPlanID(res.PlanID) {
		t.Fatalf("WantPlanID: %q %v", res.PlanID, err)
	}
	if calls := rec.calls(t); len(calls) != 1 || fakeGitCommand(calls[0].Args) != "rev-parse" {
		t.Fatalf("WantPlanID ran %q", argvs(calls))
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
				t.Fatalf("after the refusal git ran %q", argvs(calls))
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
			t.Fatalf("git ran: %q", argvs(calls))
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
			t.Fatalf("git ran: %q", argvs(calls))
		}
	})
}

// What the hardened configuration query finds decides before git pull runs:
// a remote's upload-pack program refuses; a hook defined in configuration
// refuses unless git is 2.55 or newer (which honours the switched-off
// events) and its events are all switched off; a hooks folder that gained a
// file since RepoState checked it refuses. Every git run is hardened.
func TestHardenedPullConfigRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		version    *string // what git version prints; nil: not set (the fake's default)
		want       []error // nil: the pull runs
		tails      [][]string
	}{
		{name: "hook, git 2.54", mode: fakeGitHookCmd, version: ptr("2.54.2"),
			want: []error{ErrHookConfigured}, tails: [][]string{wantConfigQuery, wantVersion}},
		{name: "hook, git 2.53", mode: fakeGitHookCmd, version: ptr("2.53.0"),
			want: []error{ErrHookConfigured}, tails: [][]string{wantConfigQuery, wantVersion}},
		{name: "hook, version unreadable", mode: fakeGitHookCmd, version: ptr("unknown"),
			want: []error{ErrHookConfigured}, tails: [][]string{wantConfigQuery, wantVersion}},
		{name: "hook, no version", mode: fakeGitHookCmd, version: ptr(""),
			want: []error{ErrHookConfigured}, tails: [][]string{wantConfigQuery, wantVersion}},
		{name: "hook, git 2.55", mode: fakeGitHookCmd, version: ptr("2.55.0"),
			tails: [][]string{wantConfigQuery, wantVersion, wantSSHQuery, wantPull}},
		{name: "hook, git for Windows 2.56", mode: fakeGitHookCmd, version: ptr("2.56.1.windows.2"),
			tails: [][]string{wantConfigQuery, wantVersion, wantSSHQuery, wantPull}},
		{name: "hook, git 3.0", mode: fakeGitHookCmd, version: ptr("3.0.0"),
			tails: [][]string{wantConfigQuery, wantVersion, wantSSHQuery, wantPull}},
		{name: "hook for an unknown event", mode: fakeGitHookOdd,
			want: []error{ErrHookConfigured}, tails: [][]string{wantConfigQuery}},
		{name: "upload-pack program", mode: fakeGitUploadPack,
			want: []error{ErrRemoteUploadPack, ErrRemoteHelperRemote}, tails: [][]string{wantConfigQuery}},
		{name: "hooks folder filled after the configuration query", mode: fakeGitFillHooks,
			want: []error{ErrHooksDirNotEmpty}, tails: [][]string{wantConfigQuery}},
		{name: "hooks folder filled after the status", mode: fakeGitFillEarly,
			want: []error{ErrHooksDirNotEmpty}},
		{name: "nothing configured", mode: fakeGitClean,
			tails: [][]string{wantConfigQuery, wantSSHQuery, wantPull}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, s := fakeRepo(t)
			rec := fakeGit(t, tc.mode)
			if tc.version != nil {
				t.Setenv(fakeGitVersionEnv, *tc.version)
			}
			hostileGitEnv(t)
			_, err := s.Pull(context.Background(), "", io.Discard, GitOptions{Hardened: true, NoPrompt: true})
			for _, want := range tc.want {
				if !errors.Is(err, want) {
					t.Fatalf("pull: %v, want %v", err, want)
				}
			}
			if tc.want == nil && err != nil {
				t.Fatalf("pull: %v", err)
			}
			calls := rec.calls(t)
			tails := append([][]string{{"status", "--porcelain=v2", "--branch", "--untracked-files=no"}}, tc.tails...)
			if len(calls) != len(tails) {
				t.Fatalf("git ran %d commands, want %d: %q", len(calls), len(tails), argvs(calls))
			}
			for i, c := range calls {
				checkHardenedCall(t, c, hooksOf(t, s), w.repo, tails[i]...)
			}
			if err != nil && strings.Contains(err.Error(), "tools/lint.sh") {
				t.Fatalf("the refusal shows the hook's command: %v", err)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func TestGitVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"2.55.0":                 true,
		"2.55.0.rc1":             true,
		"2.56.1.windows.2":       true,
		"2.100.0":                true,
		"3.0":                    true,
		"2.54.9":                 false,
		"2.39.5 (Apple Git-154)": false,
		"1.99.0":                 false,
		"":                       false,
		"2":                      false,
		"v2.56.0":                false,
		"two.fifty-five":         false,
		"2.-1.0":                 false,
	} {
		if got := gitVersionAtLeast(v, 2, 55); got != want {
			t.Errorf("gitVersionAtLeast(%q, 2, 55) = %v, want %v", v, got, want)
		}
	}
}

// A hardened run outside the Service (which checks the empty hooks folder
// first) is refused before git runs, and a hardened clone always is (no
// query, no clone folder). RepoState of a folder without a .git is "not a
// work tree", with no error and no git run. (It replaces C0's
// TestHardenedGitStubRefuses, whose stub refused every hardened run.)
func TestHardenedGitOutsideServiceRefused(t *testing.T) {
	rec := fakeGit(t, fakeGitClean)
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Pull(context.Background(), repo, io.Discard, GitOptions{Hardened: true}); !errors.Is(err, errHardenedNeedsService) {
		t.Fatalf("hardened Pull: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "clone")
	if err := Clone(context.Background(), "https://example.invalid/r.git", dest, io.Discard, GitOptions{Hardened: true}); !errors.Is(err, errHardenedClone) {
		t.Fatalf("hardened Clone: %v", err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused clone made its folder: %v", err)
	}
	plain := t.TempDir()
	if st, err := (Service{Store: Store{Dir: t.TempDir()}}).RepoState(context.Background(), plain, GitOptions{}); err != nil || st != (RepoState{}) {
		t.Fatalf("RepoState of a plain folder: %+v %v", st, err)
	}
	if calls := rec.calls(t); len(calls) != 0 {
		t.Fatalf("git ran: %q", argvs(calls))
	}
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
// well before git's wait delay. The deadline passes while git runs: the
// test fires it once the fake git has recorded its call, so it can never
// pass earlier, during the plan or the dry run before git starts (a fixed
// 1 s deadline sometimes did). A deadline that passed before git could
// start gives ErrGitTimeout as well, and git does not run.
func TestHardenedGitTimeout(t *testing.T) {
	_, s := fakeRepo(t)
	rec := fakeGit(t, fakeGitSlow)
	for _, name := range []string{"RepoState", "pull", "plan id"} {
		rec.reset(t)
		ctx := newFiredCtx()
		stop := fireWhen(ctx, func() bool { return rec.started(1) })
		err := hardenedRuns[name](ctx, s)
		returned := time.Now()
		firedAt := stop()
		if firedAt.IsZero() {
			t.Fatalf("%s: git never ran: %v", name, err)
		}
		if !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: %v", name, err)
		}
		if d := returned.Sub(firedAt); d > gitWaitDelay/2 {
			t.Fatalf("%s returned %v after its deadline (git's wait delay is %v)", name, d, gitWaitDelay)
		}
		if calls := rec.calls(t); len(calls) != 1 {
			t.Fatalf("%s: git ran %d times, want once (stopped)", name, len(calls))
		}
	}
	// a deadline that passed before git could start
	for _, name := range []string{"RepoState", "pull"} {
		rec.reset(t)
		ctx := newFiredCtx()
		ctx.fire()
		if err := hardenedRuns[name](ctx, s); !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s after the deadline: %v", name, err)
		}
		if calls := rec.calls(t); len(calls) != 0 {
			t.Fatalf("%s after the deadline ran git %d times", name, len(calls))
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
			t.Fatalf("link: %v %v", err, shownActions(res.Actions))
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

	// git runs a local remote's upload-pack program here; it is never asked
	upload := filepath.Join(rw.root, "upload-pack-ran")
	up := filepath.Join(rw.root, "bin", "up.sh")
	write(t, up, "#!/bin/sh\necho ran > '"+filepath.ToSlash(upload)+"'\nexit 1\n")
	if err := os.Chmod(up, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, rw.clone, "config", "remote.origin.uploadpack", filepath.ToSlash(up))
	refused("upload-pack program", ErrRemoteUploadPack)
	if exists(upload) {
		t.Fatal("the upload-pack program ran")
	}
	// the control: a plain pull runs it (and fails, as it exits 1)
	exec.Command("git", "-C", rw.clone, "pull", "-q", "--ff-only").Run()
	gitIn(t, rw.clone, "config", "--unset", "remote.origin.uploadpack")
	if !exists(upload) {
		t.Fatal("a plain pull did not run the upload-pack program here; the test proves nothing")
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

// markerScripts makes scripts that append a line to a marker file of their
// own name each time they run, and counts those lines.
type markerScripts struct {
	t       *testing.T
	root    string
	markers string
}

func newMarkerScripts(t *testing.T, root string) markerScripts {
	t.Helper()
	m := markerScripts{t: t, root: root, markers: filepath.Join(root, "markers")}
	if err := os.MkdirAll(m.markers, 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

// body is a shell script body that appends to the marker name.
func (m markerScripts) body(name string) string {
	return "#!/bin/sh\necho ran >> '" + filepath.ToSlash(filepath.Join(m.markers, name)) + "'\n"
}

// script writes an executable script that appends to the marker name and
// exits 1, and returns its path.
func (m markerScripts) script(name string) string {
	m.t.Helper()
	p := filepath.Join(m.root, "scripts", name)
	write(m.t, p, m.body(name)+"exit 1\n")
	if err := os.Chmod(p, 0o755); err != nil {
		m.t.Fatal(err)
	}
	return p
}

// counts is how often each marker's script ran so far.
func (m markerScripts) counts() map[string]int {
	out := map[string]int{}
	ents, _ := os.ReadDir(m.markers)
	for _, e := range ents {
		b, _ := os.ReadFile(filepath.Join(m.markers, e.Name()))
		out[e.Name()] = strings.Count(string(b), "ran\n")
	}
	return out
}

// same fails when anything ran since before.
func (m markerScripts) same(before map[string]int, what string) {
	m.t.Helper()
	if after := m.counts(); !maps.Equal(before, after) {
		m.t.Fatalf("ran during %s: %v, before %v", what, after, before)
	}
}

// ranAgain fails unless the script name ran since before: the control that
// shows a check could have failed.
func (m markerScripts) ranAgain(before map[string]int, name, what string) {
	m.t.Helper()
	if m.counts()[name] <= before[name] {
		m.t.Fatalf("%s did not run %s here (%v); the test proves nothing", what, name, m.counts())
	}
}

// What the repository's configuration and the pulled work tree could run
// stays off during a hardened status and pull: a hook in .git/hooks, a
// core.hooksPath into the pulled work tree, an fsmonitor program, an
// insteadOf rewrite to ext:: allowed by the repository's own configuration.
// Each case has a control that shows a plain git runs it here. (Hooks
// defined in configuration: TestHardenedPullSkipsConfiguredHooks; askpass
// programs: TestHardenedPullAsksNoPassword; upload-pack programs refuse the
// pull: TestHardenedPullRefusals. Kept on purpose, not covered here: the
// user's core.sshCommand, credential helpers, and filter drivers such as
// git-lfs that a pulled .gitattributes selects.)
func TestHardenedPullRunsNothingConfigured(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	m := newMarkerScripts(t, rw.root)

	// a post-merge hook in .git/hooks and an fsmonitor program
	hook := filepath.Join(rw.clone, ".git", "hooks", "post-merge")
	write(t, hook, m.body("git-hooks"))
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, rw.clone, "config", "core.fsmonitor", filepath.ToSlash(m.script("fsmonitor")))

	rw.push(t, ".zshrc", "# zsh v2")
	before := m.counts()
	if _, err := rw.s.RepoState(context.Background(), "", GitOptions{}); err != nil {
		t.Fatal(err)
	}
	if log, err := rw.pull(t); err != nil {
		t.Fatalf("pull: %v\n%s", err, log)
	}
	m.same(before, "a hardened status and pull")
	// the controls: a plain status runs the fsmonitor program, a plain pull
	// the hook in .git/hooks
	gitIn(t, rw.clone, "status")
	m.ranAgain(before, "fsmonitor", "a plain git status")
	rw.push(t, ".zshrc", "# zsh v3")
	gitIn(t, rw.clone, "pull", "-q", "--ff-only")
	m.ranAgain(before, "git-hooks", "a plain git pull")

	// a core.hooksPath into the work tree whose pulled hook writes a marker
	gitIn(t, rw.clone, "config", "core.hooksPath", "hooks")
	// executable on disk as well (where git tracks file modes, push's add -A
	// would otherwise commit it without the bit) and in the index (where it
	// does not)
	seedHook := filepath.Join(rw.seed, "hooks", "post-merge")
	write(t, seedHook, m.body("worktree-hooks"))
	if err := os.Chmod(seedHook, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, rw.seed, "add", "--chmod=+x", filepath.Join("hooks", "post-merge"))
	rw.push(t, ".zshrc", "# zsh v4")
	before = m.counts()
	if log, err := rw.pull(t); err != nil {
		t.Fatalf("pull: %v\n%s", err, log)
	}
	m.same(before, "a hardened pull")
	// the control: a plain pull runs the pulled hook
	rw.push(t, ".zshrc", "# zsh v5")
	gitIn(t, rw.clone, "pull", "-q", "--ff-only")
	m.ranAgain(before, "worktree-hooks", "a plain git pull")

	// an insteadOf rewrite to ext::, allowed by the repository's own
	// protocol.ext.allow: GIT_ALLOW_PROTOCOL still refuses it
	url := gitIn(t, rw.clone, "config", "--get", "remote.origin.url")
	gitIn(t, rw.clone, "config", "protocol.ext.allow", "always")
	gitIn(t, rw.clone, "config", "url.ext::sh -c echo% ran% >>% "+filepath.ToSlash(filepath.Join(m.markers, "ext"))+".insteadOf", url)
	rw.push(t, ".zshrc", "# zsh v6")
	before = m.counts()
	if _, err := rw.pull(t); !errors.Is(err, ErrGitFailed) {
		t.Fatalf("pull through ext::: %v", err)
	}
	m.same(before, "a hardened pull through ext::")
	// the control: a plain fetch runs the ext:: command (and fails)
	exec.Command("git", "-C", rw.clone, "fetch", "-q").Run()
	m.ranAgain(before, "ext", "a plain git fetch")
}

// Hooks defined in git's configuration (git 2.54 and later; they do not use
// core.hooksPath) do not run during a hardened pull: from git 2.55 the
// switched-off events stop them, on git 2.54 the pull is refused before it
// runs. The hook here runs a script the pull itself delivers. The control: a
// plain pull runs it.
func TestHardenedPullSkipsConfiguredHooks(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	v := strings.TrimPrefix(gitIn(t, rw.clone, "version"), "git version ")
	if !gitVersionAtLeast(v, 2, 54) {
		t.Skipf("git %s has no hooks defined in configuration (2.54 and later)", v)
	}
	m := newMarkerScripts(t, rw.root)
	for name, event := range map[string]string{
		"onmerge": "post-merge", "ontx": "reference-transaction", "onindex": "post-index-change",
		"oncheckout": "post-checkout", "ongc": "pre-auto-gc",
	} {
		gitIn(t, rw.clone, "config", "hook."+name+".event", event)
		// "|| true": before the script has arrived a failing
		// reference-transaction hook would stop the control's fetch
		gitIn(t, rw.clone, "config", "hook."+name+".command", "sh tools/hook.sh "+event+" || true")
	}
	// the script arrives with the pull (husky style, through configuration)
	write(t, filepath.Join(rw.seed, "tools", "hook.sh"), "#!/bin/sh\necho ran >> '"+filepath.ToSlash(m.markers)+"/'\"$1\"\n")
	start := rw.head(t)
	rw.push(t, ".zshrc", "# zsh v2")
	before := m.counts()
	_, err := rw.pull(t)
	if gitVersionAtLeast(v, 2, 55) {
		if err != nil {
			t.Fatalf("pull on git %s: %v", v, err)
		}
		if rw.head(t) == start {
			t.Fatal("the pull did not move HEAD")
		}
	} else if !errors.Is(err, ErrHookConfigured) || rw.head(t) != start {
		t.Fatalf("pull on git %s: %v, HEAD %s (was %s); want the refusal", v, err, rw.head(t), start)
	}
	m.same(before, "a hardened pull on git "+v)
	// the control: a plain pull runs the delivered script through the
	// configured hook
	rw.push(t, ".zshrc", "# zsh v3")
	gitIn(t, rw.clone, "pull", "-q", "--ff-only")
	m.ranAgain(before, "post-merge", "a plain git pull")
}

// A hardened pull runs no program that asks for a password: not GIT_ASKPASS
// or SSH_ASKPASS from the agent's environment, not core.askPass from the
// repository. The remote is an https server that answers 401, so git does
// ask; the controls show each program runs for a plain pull.
func TestHardenedPullAsksNoPassword(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	m := newMarkerScripts(t, rw.root)
	var asked atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("WWW-Authenticate", `Basic realm="envmgr-test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	gitIn(t, rw.clone, "config", "remote.origin.url", srv.URL+"/dots.git")
	gitIn(t, rw.clone, "config", "http.sslVerify", "false")
	gitIn(t, rw.clone, "config", "credential.helper", "")
	gitIn(t, rw.clone, "config", "core.askPass", filepath.ToSlash(m.script("core-askpass")))
	t.Setenv("GIT_ASKPASS", filepath.ToSlash(m.script("git-askpass")))
	t.Setenv("SSH_ASKPASS", filepath.ToSlash(m.script("ssh-askpass")))
	t.Setenv("GCM_INTERACTIVE", "never")

	before := m.counts()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var log bytes.Buffer
	_, err := rw.s.Pull(ctx, "", &log, GitOptions{NoPrompt: true, Hardened: true, Env: RemoteGitEnv(os.Environ())})
	if !errors.Is(err, ErrGitFailed) {
		t.Fatalf("pull from a server that wants a password: %v\n%s", err, log.String())
	}
	if asked.Load() == 0 {
		t.Fatalf("git never asked the server:\n%s", log.String())
	}
	m.same(before, "a hardened pull")

	// the controls: a plain pull runs each program (and fails, as each exits
	// 1 and no terminal prompt is allowed)
	plain := func(env ...string) {
		t.Helper()
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(c, "git", "-C", rw.clone, "pull", "-q", "--ff-only")
		cmd.Env = append(os.Environ(), append([]string{"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"}, env...)...)
		cmd.Run()
	}
	plain() // GIT_ASKPASS first
	m.ranAgain(before, "git-askpass", "a plain git pull")
	gitIn(t, rw.clone, "config", "--unset", "core.askPass")
	os.Unsetenv("GIT_ASKPASS")
	plain() // then SSH_ASKPASS
	m.ranAgain(before, "ssh-askpass", "a plain git pull")
	gitIn(t, rw.clone, "config", "core.askPass", filepath.ToSlash(m.script("core-askpass")))
	os.Unsetenv("SSH_ASKPASS")
	plain() // and core.askPass when no variable names one
	m.ranAgain(before, "core-askpass", "a plain git pull")
}

// A hardened pull never rebases, also when pull.rebase asks for it (before
// git 2.34 --ff-only alone rebased then): over a local commit with new
// commits upstream it fails and leaves the local commit where it was.
func TestHardenedPullNeverRebases(t *testing.T) {
	rw := newRemoteWorld(t, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	gitIn(t, rw.clone, "config", "pull.rebase", "true")
	gitIn(t, rw.clone, "config", "branch.main.rebase", "true")
	write(t, filepath.Join(rw.clone, "local.txt"), "mine")
	gitIn(t, rw.clone, "add", "local.txt")
	gitIn(t, rw.clone, "commit", "-qm", "local")
	local := rw.head(t)
	rw.push(t, ".zshrc", "# zsh v2")
	if _, err := rw.pull(t); !errors.Is(err, ErrGitFailed) {
		t.Fatalf("pull over a local commit: %v", err)
	}
	if got := rw.head(t); got != local {
		t.Fatalf("HEAD moved from the local commit %s to %s", local, got)
	}
	if exists(filepath.Join(rw.clone, ".git", "rebase-merge")) || exists(filepath.Join(rw.clone, ".git", "rebase-apply")) {
		t.Fatal("a rebase was left in progress")
	}
}
