package steps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

func bashBlock(t *testing.T, exe string) string {
	t.Helper()
	b, err := hook.Block(shell.Bash, exe, "linux")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func hookYes(f *fixture, shells string) *setup.Env {
	return yesEnv(f, map[string]string{AnswerHookShells: shells})
}

// runHook detects, prepares under --yes and runs; it returns the result.
func runHook(t *testing.T, f *fixture, env *setup.Env) (setup.Status, setup.Operation, error) {
	t.Helper()
	st := f.detect(setup.IDHook, env)
	op, err := prepare(t, f.step(setup.IDHook), env, st, flagAsker(env))
	return st, op, err
}

// Section 5, hook table, by file state.
func TestHookAbsentIsCreated(t *testing.T) {
	f := newFixture(t)
	y := hookYes(f, "bash")
	st, op, err := runHook(t, f, y)
	wantState(t, st, setup.StateTodo)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if !op.Confirmation().Unattended {
		t.Error("--hook bash cannot be answered by --yes")
	}
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Done || len(res.Restarts) != 1 || res.Restarts[0].Kind != setup.RestartShell {
		t.Fatalf("%+v", res)
	}
	st, op, err = runHook(t, f, y)
	wantState(t, st, setup.StateDone)
	if op != nil || err != nil {
		t.Errorf("done: %v %v", op, err)
	}
	if baks, _ := hook.Backups(filepath.Join(f.home, ".bashrc")); len(baks) != 0 {
		t.Errorf("a new file got a backup: %v", baks)
	}
}

func TestHookNoBlockIsAppendedWithBackup(t *testing.T) {
	f := newFixture(t)
	p := f.write(".bashrc", "alias ll='ls -l'\n")
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if b := op.Preview()[0].Backups; len(b) != 1 {
		t.Errorf("backup not previewed: %v", b)
	}
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	got := readFile(t, p)
	if !strings.HasPrefix(got, "alias ll='ls -l'\n") || !strings.Contains(got, hook.BeginMarker) {
		t.Errorf("content %q", got)
	}
	baks, _ := hook.Backups(p)
	if len(baks) != 1 || readFile(t, baks[0]) != "alias ll='ls -l'\n" {
		t.Errorf("backups %v", baks)
	}
}

func TestHookStaleIsReplaced(t *testing.T) {
	f := newFixture(t)
	p := f.write(".bashrc", "x=1\n\n"+bashBlock(t, "/old/place/envmgr"))
	st, op, err := runHook(t, f, hookYes(f, "bash"))
	wantState(t, st, setup.StatePartial)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if s := op.Preview()[0].Summary; !strings.Contains(s, "replace the old block") {
		t.Errorf("summary %q", s)
	}
	if res, _ := runOp(t, op, true); res.Outcome != setup.Done {
		t.Fatalf("%v", res.Err)
	}
	got := readFile(t, p)
	if strings.Contains(got, "/old/place") || strings.Count(got, hook.BeginMarker) != 1 || !strings.HasPrefix(got, "x=1\n") {
		t.Errorf("content %q", got)
	}
}

func TestHookManualLineIsLeftAlone(t *testing.T) {
	f := newFixture(t)
	p := f.write(".bashrc", "eval \"$(envmgr hook bash)\"\n")
	y := hookYes(f, "bash")
	st, op, err := runHook(t, f, y)
	wantState(t, st, setup.StateDone)
	if op != nil || err != nil {
		t.Errorf("%v %v", op, err)
	}
	if readFile(t, p) != "eval \"$(envmgr hook bash)\"\n" {
		t.Error("changed")
	}
}

func TestHookDamagedAndOtherEncodingAreLeftAlone(t *testing.T) {
	for name, content := range map[string]string{
		"damaged":  "x=1\n" + hook.BeginMarker + "\nmine=1\n",
		"utf16":    "\xff\xfea\x00=\x001\x00\n\x00",
		"readonly": "x=1\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := f.write(".bashrc", content)
			if name == "readonly" {
				if err := os.Chmod(p, 0o444); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(p, 0o644) })
			}
			before := snapshot(t, f.home)
			st, op, err := runHook(t, f, hookYes(f, "bash"))
			wantState(t, st, setup.StatePartial)
			if op != nil || !isPersonNeeded(err) {
				t.Fatalf("%v %v", op, err)
			}
			var pn *setup.PersonNeeded
			errors.As(err, &pn)
			if len(pn.Leftovers) == 0 {
				t.Error("no leftover")
			}
			if snapshot(t, f.home) != before {
				t.Error("the file was touched")
			}
		})
	}
}

// --yes without --hook writes nothing.
func TestHookYesWithoutFlagSkips(t *testing.T) {
	f := newFixture(t)
	y := yesEnv(f, nil)
	_, _, err := runHook(t, f, y)
	if !errors.Is(err, setup.ErrSkip) {
		t.Errorf("%v", err)
	}
}

// The running binary is a temporary build: blocked.
func TestHookTemporaryBinaryIsBlocked(t *testing.T) {
	f := newFixture(t)
	f.d.o.Hook.Exe = filepath.Join(f.d.sys.tempDir(), "go-build1", "b001", "exe", "envmgr")
	wantState(t, f.detect(setup.IDHook, hookYes(f, "bash")), setup.StateBlocked)
	f.d.o.Hook.Exe = ""
	wantState(t, f.detect(setup.IDHook, hookYes(f, "bash")), setup.StateBlocked)
}

// A profile file inside the dotfiles repository: --yes leaves it to a person;
// attended asks, and "skip" writes nothing.
func TestHookProfileInsideRepository(t *testing.T) {
	f := newFixture(t)
	if !canSymlink(t) {
		t.Skip("needs symlinks")
	}
	repo := f.localRepo("repo")
	inRepo := filepath.Join(repo, "bashrc")
	if err := os.WriteFile(inRepo, []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.register(repo, "")
	if err := os.Symlink(inRepo, filepath.Join(f.home, ".bashrc")); err != nil {
		t.Fatal(err)
	}
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if op != nil || !isPersonNeeded(err) {
		t.Errorf("--yes: %v %v", op, err)
	}
	env := f.newEnv(nil)
	st := f.detect(setup.IDHook, env)
	ask := &scripted{t: t, many: map[string][]string{AnswerHookShells: {"1"}}, choose: map[string]string{qHookInRepo: "s"}}
	if _, err := prepare(t, f.step(setup.IDHook), env, st, ask); !isPersonNeeded(err) {
		t.Errorf("attended skip: %v", err)
	}
	if readFile(t, inRepo) != "x=1\n" {
		t.Error("the repository file changed")
	}
	ask.choose[qHookInRepo] = "w"
	op, err = prepare(t, f.step(setup.IDHook), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("write anyway: %v %v", op, err)
	}
}

// PowerShell on Windows has two profile files: one of two is partial.
// With Windows PowerShell's policy blocking scripts, the 5.1 file is left out
// by default (and does not keep the step from being done).
func TestHookPowerShellTwoFiles(t *testing.T) {
	f := newFixture(t)
	f.env.HookEnv.GOOS = "windows"
	f.env.Machine = platform.Machine{OS: "windows", Arch: "amd64", Shells: []platform.Shell{
		{Kind: shell.PowerShell, Variant: "windows-powershell"}, {Kind: shell.PowerShell, Variant: "pwsh"}}}
	f.d.o.Hook.Exe = `C:\envmgr-test-bin\envmgr.exe`
	paths, err := hook.ProfilePaths(shell.PowerShell, f.env.HookEnv)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := hook.Block(shell.PowerShell, f.d.o.Hook.Exe, "windows")
	if err := os.MkdirAll(filepath.Dir(paths[1]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[1], []byte(block), 0o644); err != nil {
		t.Fatal(err)
	}
	y := hookYes(f, "powershell")
	wantState(t, f.detect(setup.IDHook, y), setup.StatePartial)

	// Policy Restricted: the 5.1 file is not required, so this is done.
	f.d.sys.systemDir = func() string { return `C:\Windows\System32` }
	f.d.sys.output = func(ctx context.Context, argv []string, environ []string) (string, error) {
		return "Restricted\r\n", nil
	}
	f.d.sys.policyOnce = sync.Once{}
	wantState(t, f.detect(setup.IDHook, y), setup.StateDone)
	if _, err := os.Stat(paths[0]); err == nil {
		t.Error("5.1 profile written")
	}
}

// Shells: an unknown name is an error; cmd has no hook.
func TestHookSelectionParsing(t *testing.T) {
	f := newFixture(t)
	for _, bad := range []string{"tcsh", "cmd", ","} {
		env := hookYes(f, bad)
		if _, err := f.step(setup.IDHook).Detect(context.Background(), env); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	ks, _, err := hookSelection(hookYes(f, "zsh, bash,bash"))
	if err != nil || len(ks) != 2 || ks[0] != shell.Bash || ks[1] != shell.Zsh {
		t.Errorf("%v %v", ks, err)
	}
}

// After the hook step, the file was re-read before writing: a file changed
// between preview and run is left alone.
func TestHookChangedAfterPreview(t *testing.T) {
	f := newFixture(t)
	p := f.write(".bashrc", "x=1\n")
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if err := os.WriteFile(p, []byte("x=2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, _ := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v", res.Outcome)
	}
	if readFile(t, p) != "x=2\n" {
		t.Error("overwritten")
	}
}
