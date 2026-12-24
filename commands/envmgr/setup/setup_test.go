package setup

import (
	"bytes"
	gocontext "context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/secrets"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// notInstalledGopass is a gopass that is not installed: no real gopass runs.
type notInstalledGopass struct {
	mu    sync.Mutex
	calls int
}

func (g *notInstalledGopass) Probe(gocontext.Context, secrets.Options) (secrets.StoreInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	return secrets.StoreInfo{}, secrets.ErrNotInstalled
}

func (g *notInstalledGopass) Verify(gocontext.Context, []secrets.NamedRef, secrets.Options) ([]secrets.VerifyResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	return nil, secrets.ErrNotInstalled
}

// fixture: a temp root with a home, an ENVMGR_HOME, an isolated git
// configuration and an injected hook environment (no real profile file, no
// real Documents folder, no real gopass).
type fixture struct {
	t        *testing.T
	root     string
	home     string
	em       string
	environ  []string
	machine  platform.Machine
	terminal bool
	signals  chan os.Signal
	// userHome is the user's home the command sees; nil: f.home.
	homeFn func() (string, error)
	// The fake credential store: no key is found, saved keys are recorded.
	saved []string
	// pm plays the package managers of the Packages step (no process ever
	// starts); managers are what manager detection reports.
	pm       *fakePM
	managers []platform.ManagerInfo
}

func (f *fixture) findKey(gocontext.Context, string, string, string) (string, string, error) {
	return "", "", configsrc.ErrNoKey
}

func (f *fixture) userHome() (string, error) {
	if f.homeFn != nil {
		return f.homeFn()
	}
	return f.home, nil
}

func fakeExe() string {
	if runtime.GOOS == "windows" {
		return `C:\envmgr-test-bin\envmgr.exe`
	}
	return "/opt/envmgr-test-bin/envmgr"
}

// isolatedEnviron is this process's environment without what leads to the
// real home, git configuration, envmgr state or gopass.
func isolatedEnviron(home, gitcfg string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if u == "HOME" || u == "USERPROFILE" || u == "ZDOTDIR" || u == "HOMEDRIVE" || u == "HOMEPATH" ||
			strings.HasPrefix(u, "GIT_") || strings.HasPrefix(u, "XDG_") || strings.HasPrefix(u, "ENVMGR_") ||
			strings.HasPrefix(u, "GOPASS") || u == "PASSWORD_STORE_DIR" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "HOME="+home, "USERPROFILE="+home,
		"GIT_CONFIG_GLOBAL="+gitcfg, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{t: t, root: root, home: filepath.Join(root, "home"), em: filepath.Join(root, "envmgr-home")}
	if err := os.MkdirAll(f.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// The execution policy probe (powershell.exe) creates
		// %USERPROFILE%\AppData\Roaming when it is missing; a real home has it.
		if err := os.MkdirAll(filepath.Join(f.home, "AppData", "Roaming"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitcfg := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(gitcfg, []byte("[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.environ = isolatedEnviron(f.home, gitcfg)
	f.machine = platform.Machine{OS: runtime.GOOS, Arch: runtime.GOARCH, Shells: []platform.Shell{{Kind: shell.Bash, Path: "/bin/bash"}}}
	f.signals = make(chan os.Signal, 1)
	f.pm = newFakePM(t)
	return f
}

func (f *fixture) deps(stdin *os.File, gp *notInstalledGopass) *deps {
	return &deps{
		stdin:    stdin,
		terminal: func(*os.File, io.Writer) bool { return f.terminal },
		machine:  func(gocontext.Context) platform.Machine { return f.machine },
		storeDir: func() (string, error) { return f.em, nil },
		hookEnv:  func() (hook.Env, error) { return f.hookEnv(), nil },
		hookParams: func() (hook.Params, error) {
			return hook.Params{Exe: fakeExe(), DefaultSelection: filepath.Join(f.root, "cfg", "selected.json")}, nil
		},
		environ:  func() []string { return f.environ },
		userHome: func() (string, error) { return f.userHome() },
		gopass:   gp,
		findKey:  f.findKey,
		saveKey: func(server, app, env, key string) error {
			f.saved = append(f.saved, key)
			return nil
		},
		realHome: f.home,
		now:      func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) },
		signals:  f.signals,
		exit:     func(int) {},
		packages: f.packagesStep(),
	}
}

func (f *fixture) hookEnv() hook.Env {
	return hook.Env{GOOS: runtime.GOOS, Home: f.home, Documents: filepath.Join(f.home, "Documents"), Getenv: func(string) string { return "" }}
}

type result struct {
	code           int
	err            error
	stdout, stderr string
	gopassCalls    int
}

// run executes `envmgr setup <args>` through cobra. stdin nil: no stdin.
func (f *fixture) run(stdin *os.File, args ...string) result {
	f.t.Helper()
	gp := &notInstalledGopass{}
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	c := commandDefinition{parentCommand: root, deps: f.deps(stdin, gp)}
	c.createCommandDefinition()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"setup"}, args...))
	err := root.Execute()
	gp.mu.Lock()
	calls := gp.calls
	gp.mu.Unlock()
	return result{code: exitcode.Code(err), err: err, stdout: out.String(), stderr: errb.String(), gopassCalls: calls}
}

// pipe returns a read end holding input, its write end closed.
func (f *fixture) pipe(input string) *os.File {
	f.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(input); err != nil {
		f.t.Fatal(err)
	}
	w.Close()
	return r
}

func (r result) want(t *testing.T, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit %d (%v), want %d\nstdout:\n%s\nstderr:\n%s", r.code, r.err, code, r.stdout, r.stderr)
	}
}

// --- git and repositories ---------------------------------------------

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func (f *fixture) git(dir string, args ...string) {
	f.t.Helper()
	all := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", all...)
	cmd.Dir = dir
	cmd.Env = f.environ
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

const manifest = `{"links":[{"src":"gitconfig","dest":"~/.gitconfig"},{"src":"vimrc","dest":"~/.vimrc"}]}`

func writeRepo(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{"gitconfig": "[user]\n\tname = t\n", "vimrc": "set nocompatible\n", ".dotfiles.config.json": manifest}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// bareRepo makes a local bare dotfiles repository and returns its file:// URL.
func (f *fixture) bareRepo() string {
	f.t.Helper()
	needGit(f.t)
	work := filepath.Join(f.root, "src-work")
	writeRepo(f.t, work)
	f.git(work, "init", "-q")
	f.git(work, "add", "-A")
	f.git(work, "commit", "-q", "-m", "init")
	bare := filepath.Join(f.root, "remote", "dotfiles.git")
	f.git(f.root, "clone", "-q", "--bare", work, bare)
	return fileURL(bare)
}

func fileURL(p string) string {
	u := filepath.ToSlash(p)
	if !strings.HasPrefix(u, "/") {
		u = "/" + u
	}
	return "file://" + u
}

func canSymlink(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return os.Symlink(filepath.Join(dir, "t"), filepath.Join(dir, "l")) == nil
}

// linkFlag is the link flag this machine can use.
func linkFlag(t *testing.T) string {
	if canSymlink(t) {
		return "--link"
	}
	return "--copy"
}

// snapshot lists every path under dirs with mode, size, modification time,
// link target and content hash.
func snapshot(t *testing.T, dirs ...string) string {
	t.Helper()
	var lines []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) && p == dir {
					lines = append(lines, p+" absent")
					return nil
				}
				return err
			}
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			line := fmt.Sprintf("%s %v %d %d", p, info.Mode(), info.Size(), info.ModTime().UnixNano())
			switch {
			case info.Mode()&os.ModeSymlink != 0:
				target, _ := os.Readlink(p)
				line += " -> " + target
			case info.Mode().IsRegular():
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				line += fmt.Sprintf(" %x", sha256.Sum256(b))
			}
			lines = append(lines, line)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// --- refusals (exit code 2) -------------------------------------------

// No terminal and no --yes/--plan: exit 2 at once, stdin is never read
// (the pipe is never closed, so a read would hang), nothing is written.
func TestNoTerminalRefusesAtOnce(t *testing.T) {
	f := newFixture(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	before := snapshot(t, f.home, f.em)
	done := make(chan result, 1)
	go func() { done <- f.run(r) }()
	var res result
	select {
	case res = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("setup without a terminal did not return: it waits for input")
	}
	res.want(t, exitcode.Refused)
	if !strings.Contains(res.err.Error(), "needs a terminal") || !strings.Contains(res.err.Error(), "--plan") || !strings.Contains(res.err.Error(), "--yes") {
		t.Errorf("message %q", res.err)
	}
	if res.stdout != "" {
		t.Errorf("stdout %q", res.stdout)
	}
	if snapshot(t, f.home, f.em) != before {
		t.Error("a refused run wrote files")
	}
}

// The production terminal test: pipes and buffers are not terminals.
func TestTerminalNeedsStdinAndStderr(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if terminal(r, w) {
		t.Error("pipes taken for a terminal")
	}
	if terminal(nil, &bytes.Buffer{}) {
		t.Error("a buffer taken for a terminal")
	}
}

func TestSudoRefused(t *testing.T) {
	f := newFixture(t)
	f.machine.Privilege = platform.Privilege{Root: true, SudoUser: "ana"}
	res := f.run(nil, "--yes")
	res.want(t, exitcode.Refused)
	if !strings.Contains(res.err.Error(), "sudo") {
		t.Errorf("message %q", res.err)
	}
}

func TestSecondSetupRefusedByTheLock(t *testing.T) {
	f := newFixture(t)
	unlock, err := isetup.Lock(f.em)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	res := f.run(nil, "--yes")
	res.want(t, exitcode.Refused)
	if !strings.Contains(res.err.Error(), "another envmgr setup is running") {
		t.Errorf("message %q", res.err)
	}
	// --plan takes no lock and still runs.
	f.run(nil, "--plan").want(t, exitcode.OK)
}

// Refusals from cobra and from the flag checks, through the real command.
func TestCommandRefusals(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{
		{"extra"},
		{"--groups", "base"},
		{"--from", "x.json"},
		{"--accept-agreements"},
		{"--plan=maybe"},
		{"--groups", "Bad Name", "--plan"},
		{"--groups=", "--plan"},
		{"--from", "x.json", "--plan"},
		{"--from=", "--plan"},
		{"--from", "hub:ana/work", "--plan"},
		{"--from", "https://example.invalid/p.yaml", "--plan"},
		{"--step", "nope", "--plan"},
		{"--step", "hook", "--skip", "link", "--plan"},
		{"--link", "--copy", "--plan"},
		{"--hook", "cmd", "--plan"},
		{"--hook", "bash,ksh", "--plan"},
		{"--dotfiles=", "--plan"},
	} {
		res := f.run(nil, args...)
		if res.code != exitcode.Refused {
			t.Errorf("%v: exit %d (%v), want 2", args, res.code, res.err)
			continue
		}
		if res.err == nil || res.err.Error() == "" {
			t.Errorf("%v: refused without a message", args)
		}
		if res.stdout != "" {
			t.Errorf("%v: stdout %q", args, res.stdout)
		}
	}
	if _, err := os.Stat(f.em); err == nil {
		t.Error("a refused run created ENVMGR_HOME")
	}
}

// The help lists every flag, the Packages step's included; setup has no
// --catalog flag (a catalog given by file always needs a person).
func TestHelpListsTheFlags(t *testing.T) {
	f := newFixture(t)
	res := f.run(nil, "--help")
	res.want(t, exitcode.OK)
	for _, flag := range []string{"--plan", "--step", "--skip", "--yes", "--dotfiles", "--dotfiles-dir", "--link", "--copy", "--hook", "--home", "--allow-elevated",
		"--groups", "--from", "--accept-agreements", "--accept-repo-keys", "packages"} {
		if !strings.Contains(res.stdout, flag) {
			t.Errorf("help lacks %s", flag)
		}
	}
	for _, flag := range []string{"--catalog", "--expect-plan"} {
		if strings.Contains(res.stdout, flag) {
			t.Errorf("help names %s", flag)
		}
	}
}

// --- runs ---------------------------------------------------------------

// --plan (alone and with --yes) writes nothing in the home or ENVMGR_HOME,
// exits 0, and its report is on stdout.
func TestPlanWritesNothing(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	if err := os.WriteFile(filepath.Join(f.home, ".bashrc"), []byte("alias ll='ls -l'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, f.home, f.em)
	for _, extra := range [][]string{nil, {"--yes"}} {
		args := append([]string{"--plan", "--dotfiles", src, linkFlag(t), "--hook", "bash", "--home", f.home}, extra...)
		res := f.run(nil, args...)
		res.want(t, exitcode.OK)
		if !strings.Contains(res.stdout, "Plan (nothing was changed)") || !strings.Contains(res.stdout, "envmgr dotfiles clone") {
			t.Errorf("%v: plan report:\n%s", args, res.stdout)
		}
		if res.gopassCalls == 0 {
			t.Errorf("%v: the secrets step did not use the injected gopass", args)
		}
	}
	if after := snapshot(t, f.home, f.em); after != before {
		t.Errorf("--plan changed files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// --yes with every flag: dotfiles cloned, linked, hook added, exit 0, nothing
// on stdout. A second identical run changes nothing and exits 0.
func TestYesHappyPathThenRerunChangesNothing(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	approved := []dotfiles.ApprovedLink{{Dest: "~/.gitconfig", Src: "gitconfig"}, {Dest: "~/.vimrc", Src: "vimrc"}}
	if err := (dotfiles.Store{Dir: f.em}).SaveApproval(dotfiles.Approval{Repo: filepath.Join(f.home, "dotfiles"), Links: approved}); err != nil {
		t.Fatal(err)
	}
	args := []string{"--yes", "--dotfiles", src, linkFlag(t), "--hook", "bash", "--home", f.home}
	res := f.run(nil, args...)
	res.want(t, exitcode.OK)
	if res.stdout != "" {
		t.Errorf("a real run wrote to stdout:\n%s", res.stdout)
	}
	if got := readFile(t, filepath.Join(f.home, ".gitconfig")); !strings.Contains(got, "name = t") {
		t.Errorf(".gitconfig = %q", got)
	}
	if got := readFile(t, filepath.Join(f.home, ".bashrc")); !strings.Contains(got, hook.BeginMarker) || !strings.Contains(got, filepath.ToSlash(fakeExe())) && !strings.Contains(got, fakeExe()) {
		t.Errorf(".bashrc has no hook block for this binary:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(f.em, "dotfiles.json")); err != nil {
		t.Errorf("not registered: %v", err)
	}

	before := snapshot(t, f.home, f.em)
	res2 := f.run(nil, args...)
	res2.want(t, exitcode.OK)
	if after := snapshot(t, f.home, f.em); after != before {
		t.Errorf("the second run changed files:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if strings.Contains(res2.stderr, "new shell needed") {
		t.Errorf("a run that changed nothing asks for a new shell:\n%s", res2.stderr)
	}
}

// An attended run takes the flags as answers: --step hook --hook bash asks
// only the confirmation (one "y" on stdin).
func TestAttendedFlagsAreAnswers(t *testing.T) {
	f := newFixture(t)
	f.terminal = true
	res := f.run(f.pipe("y\n"), "--step", "hook", "--hook", "bash")
	res.want(t, exitcode.OK)
	if res.stdout != "" {
		t.Errorf("stdout %q", res.stdout)
	}
	if got := readFile(t, filepath.Join(f.home, ".bashrc")); !strings.Contains(got, hook.BeginMarker) {
		t.Errorf("no hook block:\n%s", got)
	}
	if strings.Contains(res.stderr, "Which shells") {
		t.Errorf("asked for the shells although --hook named them:\n%s", res.stderr)
	}
}

// An attended "no" is a choice: exit 0, nothing written.
func TestAttendedNoIsSkipped(t *testing.T) {
	f := newFixture(t)
	f.terminal = true
	res := f.run(f.pipe("n\n"), "--step", "hook", "--hook", "bash")
	res.want(t, exitcode.OK)
	if _, err := os.Stat(filepath.Join(f.home, ".bashrc")); err == nil {
		t.Error("wrote .bashrc after a no")
	}
}

// Exit 1: a step failed (the clone source does not exist); the others ran.
func TestExitFailed(t *testing.T) {
	f := newFixture(t)
	needGit(t)
	missing := fileURL(filepath.Join(f.root, "no-such-repo.git"))
	res := f.run(nil, "--yes", "--dotfiles", missing, "--hook", "bash", "--home", f.home)
	res.want(t, exitcode.Failed)
	if got := readFile(t, filepath.Join(f.home, ".bashrc")); !strings.Contains(got, hook.BeginMarker) {
		t.Errorf("a failed dotfiles step stopped the hook step:\n%s", res.stderr)
	}
}

// Exit 3: --link asked for under --yes, but there is no repository.
func TestExitNeedsPerson(t *testing.T) {
	f := newFixture(t)
	res := f.run(nil, "--yes", linkFlag(t), "--home", f.home)
	res.want(t, exitcode.NeedsPerson)
}

// Exit 130: a signal at the start; nothing is started.
func TestExitInterrupted(t *testing.T) {
	f := newFixture(t)
	f.signals <- os.Interrupt
	res := f.run(nil, "--yes", "--hook", "bash", "--home", f.home)
	res.want(t, exitcode.Interrupted)
	if _, err := os.Stat(filepath.Join(f.home, ".bashrc")); err == nil {
		t.Error("wrote after an interrupt")
	}
}

// --yes without any flag changes nothing in the home and exits 0.
func TestYesWithoutFlags(t *testing.T) {
	f := newFixture(t)
	before := snapshot(t, f.home)
	f.run(nil, "--yes", "--home", f.home).want(t, exitcode.OK)
	if snapshot(t, f.home) != before {
		t.Error("--yes without flags changed the home")
	}
}

// Elevated Windows process, --yes without --allow-elevated: exit 3, nothing
// written (the runner's rule, reached through the command's flags).
func TestElevatedYesNeedsAllowElevated(t *testing.T) {
	f := newFixture(t)
	f.machine.OS = "windows"
	f.machine.Privilege = platform.Privilege{Elevated: true}
	before := snapshot(t, f.home, f.em)
	res := f.run(nil, "--yes", "--hook", "bash", "--home", f.home)
	res.want(t, exitcode.NeedsPerson)
	if snapshot(t, f.home, f.em) != before {
		t.Error("an elevated --yes without --allow-elevated wrote files")
	}
}

// --- what ~ means -------------------------------------------------------

// Without --home, ~ in --dotfiles-dir and --dotfiles is the user's home (not
// a folder named "~" in the current directory), and no printed command
// carries --home.
func TestTildeMeansTheHomeWithoutHomeFlag(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	t.Chdir(f.root)
	res := f.run(nil, "--plan", "--dotfiles", src, "--dotfiles-dir", "~/x")
	res.want(t, exitcode.OK)
	if want := filepath.Join(f.home, "x"); !strings.Contains(res.stdout, want) {
		t.Errorf("clone destination is not %s:\n%s", want, res.stdout)
	}
	if strings.Contains(res.stdout, "--home") {
		t.Errorf("a printed command has --home although none was given:\n%s", res.stdout)
	}

	repo := filepath.Join(f.home, "repo")
	writeRepo(t, repo)
	res = f.run(nil, "--plan", "--dotfiles", "~/repo")
	res.want(t, exitcode.OK)
	if !strings.Contains(res.stdout, "register") || !strings.Contains(res.stdout, repo) {
		t.Errorf("~/repo was not taken as %s:\n%s", repo, res.stdout)
	}
	if _, err := os.Stat(filepath.Join(f.root, "~")); err == nil {
		t.Error(`a folder named "~" was created in the current directory`)
	}
}

// A relative --home is made absolute (from the current directory); printed
// commands carry it because it is not the real home.
func TestRelativeHomeIsMadeAbsolute(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	other := filepath.Join(f.root, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(f.root)
	res := f.run(nil, "--plan", "--dotfiles", src, "--home", "other")
	res.want(t, exitcode.OK)
	if want := filepath.Join(other, "dotfiles"); !strings.Contains(res.stdout, want) {
		t.Errorf("clone destination is not %s:\n%s", want, res.stdout)
	}
	if !strings.Contains(res.stdout, "--home") || !strings.Contains(res.stdout, other) {
		t.Errorf("the printed command lacks --home %s:\n%s", other, res.stdout)
	}
	if strings.Contains(res.stdout, "--home other") || strings.Contains(res.stdout, "--home 'other'") {
		t.Errorf("a printed command has the relative --home:\n%s", res.stdout)
	}
	// --home naming the real home prints no --home.
	res = f.run(nil, "--plan", "--dotfiles", src, "--home", "home")
	res.want(t, exitcode.OK)
	if strings.Contains(res.stdout, "--home") {
		t.Errorf("--home equal to the real home is printed:\n%s", res.stdout)
	}
}

// No home to be found and no --home: exit 1 with a clear message.
func TestNoHomeFails(t *testing.T) {
	f := newFixture(t)
	f.homeFn = func() (string, error) { return "", errors.New("$HOME is not defined") }
	res := f.run(nil, "--plan")
	res.want(t, exitcode.Failed)
	if !strings.Contains(res.err.Error(), "home folder") || !strings.Contains(res.err.Error(), "--home") {
		t.Errorf("message %q", res.err)
	}
	f.run(nil, "--plan", "--home", f.home).want(t, exitcode.OK)
}
