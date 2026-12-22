package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// --- link: Run applies only what the preview showed ---------------------------

// prepareLink detects and prepares the link step under --yes with the mode this
// machine can link with.
func prepareLink(t *testing.T, f *fixture) (*setup.Env, setup.Operation) {
	t.Helper()
	y := yesEnv(f, map[string]string{AnswerLinkMode: f.linkModeHere()})
	st := f.detect(setup.IDLink, y)
	op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("prepare: %v %v", op, err)
	}
	return y, op
}

// The manifest's src changed after the preview: the entry is left alone.
func TestLinkRunRefusesChangedSource(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo")
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo)
	_, op := prepareLink(t, f)
	files := defaultFiles()
	files["evil"] = "EVIL\n"
	writeRepo(t, repo, files, link{Src: "evil", Dest: "~/.gitconfig"}, link{Src: "vimrc", Dest: "~/.vimrc"})
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err == nil {
		t.Errorf("~/.gitconfig was written from a source never previewed:\n%s", out)
	}
	if !strings.Contains(out, ".gitconfig") {
		t.Errorf("the changed entry is not named:\n%s", out)
	}
}

// Another repository was registered after the preview: nothing is written.
func TestLinkRunRefusesOtherRepository(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	_, op := prepareLink(t, f)
	f.register(f.localRepo("other"), "")
	before := snapshot(t, f.home)
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed || res.Err == nil || !strings.Contains(res.Err.Error(), "repository") {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if after := snapshot(t, f.home); after != before {
		t.Errorf("written after the registration changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// The source is a link inside the repository that now leads elsewhere: left
// alone.
func TestLinkRunRefusesResolvedSourceChange(t *testing.T) {
	f := newFixture(t)
	if !canSymlink(t) {
		t.Skip("needs symlinks")
	}
	repo := f.localRepo("repo")
	files := map[string]string{"a": "A\n", "b": "B\n"}
	writeRepo(t, repo, files, link{Src: "gitconfig", Dest: "~/.gitconfig"})
	src := filepath.Join(repo, "gitconfig")
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "a"), src); err != nil {
		t.Fatal(err)
	}
	f.register(repo, "")
	// ~/.gitconfig is sensitive: --yes links it only when approved
	f.approveLinks(repo, link{Src: "gitconfig", Dest: "~/.gitconfig"})
	_, op := prepareLink(t, f)
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "b"), src); err != nil {
		t.Fatal(err)
	}
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err == nil {
		t.Error("linked although the source now resolves to another file")
	}
}

// --yes --link with an entry that needs a fix in the repository: the first and
// the second run give the same exit code (3) and list the entry.
func TestLinkYesRefusedEntriesSameExitCode(t *testing.T) {
	f := newFixture(t)
	repo := f.localRepo("repo", link{Src: "gitconfig", Dest: "~/.gitconfig"}, link{Src: "nope", Dest: "~/.nope"})
	f.register(repo, "")
	// ~/.gitconfig is a sensitive destination: --yes links it only when approved
	f.approveLinks(repo, link{Src: "gitconfig", Dest: "~/.gitconfig"})
	ans := map[string]string{AnswerLinkMode: f.linkModeHere()}
	r1 := f.run(yesRun, ans, "")
	r2 := f.run(yesRun, ans, "")
	if r1.code != 3 || r2.code != 3 {
		t.Errorf("exit codes %d then %d, want 3 both\nfirst:\n%s\nsecond:\n%s", r1.code, r2.code, r1.stderr, r2.stderr)
	}
	r1.outcome(t, setup.IDLink, setup.NeedsPerson)
	if !strings.Contains(r1.stderr, ".nope") {
		t.Errorf("the refused entry is not listed:\n%s", r1.stderr)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err != nil {
		t.Errorf("the missing entry was not linked: %v", err)
	}
}

// --- skip reasons ------------------------------------------------------------

func TestSkipReasonNotDoubled(t *testing.T) {
	f := newFixture(t)
	r := f.run(yesRun, nil, "")
	if strings.Contains(r.stderr+r.stdout, "skipped: skipped") {
		t.Errorf("doubled word:\n%s", r.stderr)
	}
	err := skipf("nothing %s", "here")
	if !errors.Is(err, setup.ErrSkip) || err.Error() != "nothing here" {
		t.Errorf("%v", err)
	}
}

// --- execution policy probe ----------------------------------------------------

const fakeSystem32 = `C:\Windows\System32`

func fakePowerShell() string {
	return filepath.Join(fakeSystem32, "WindowsPowerShell", "v1.0", "powershell.exe")
}

// Elevated, programs not allowed: powershell.exe does not run either, in the
// check and the hook step, and both declare it so that the question names it.
func TestElevatedRunsNoPowerShell(t *testing.T) {
	f := newFixture(t)
	f.d.sys.systemDir = func() string { return fakeSystem32 }
	env := f.newEnv(map[string]string{AnswerHookShells: "powershell"})
	env.Machine = platform.Machine{OS: "windows", Privilege: platform.Privilege{Elevated: true},
		Shells: []platform.Shell{{Kind: shell.PowerShell, Variant: "windows-powershell"}}}
	env.HookEnv.GOOS = "windows"
	env.ProgramsNotAllowed = true
	st := f.detect(setup.IDCheck, env)
	if p := finding(t, st, "policy"); p.State != setup.StateUnknown || !strings.Contains(p.Detail, "not checked as administrator") {
		t.Errorf("policy %+v", p)
	}
	f.detect(setup.IDHook, env)
	if f.queryCount() != 0 {
		t.Errorf("ran %v", f.queries)
	}
	for _, id := range []setup.ID{setup.IDCheck, setup.IDHook} {
		pu, ok := f.step(id).(setup.ProgramUser)
		if !ok {
			t.Errorf("%s does not declare its programs", id)
			continue
		}
		if !strings.Contains(strings.Join(pu.Programs(), "|"), fakePowerShell()) {
			t.Errorf("%s Programs %v does not name %s", id, pu.Programs(), fakePowerShell())
		}
	}
}

// When powershell.exe runs, it gets no profile, no prompt, a module path of
// System32 only, no profiler or runtime hooks, and the cmdlet comes from the
// system module with auto-loading off.
func TestPowerShellProbeEnvironment(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var argv, environ []string
	f.d.sys.systemDir = func() string { return fakeSystem32 }
	f.d.sys.output = func(ctx context.Context, a []string, e []string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		argv, environ = a, e
		return "RemoteSigned\r\n", nil
	}
	env := f.newEnv(nil)
	env.Machine = platform.Machine{OS: "windows", Shells: []platform.Shell{{Kind: shell.PowerShell, Variant: "windows-powershell"}}}
	hostile := []string{
		"PSModulePath=C:\\Users\\x\\Documents\\WindowsPowerShell\\Modules", "PSExecutionPolicyPreference=Bypass",
		"PSModuleAnalysisCachePath=C:\\x", "COR_ENABLE_PROFILING=1", "COR_PROFILER={1}", "COR_PROFILER_PATH=C:\\x.dll",
		"COR_PROFILER_PATH_64=C:\\x.dll", "CORECLR_ENABLE_PROFILING=1", "CORECLR_PROFILER_PATH=C:\\x.dll",
		"COMPLUS_Version=v1", "DOTNET_STARTUP_HOOKS=C:\\x.dll", "cor_profiler_path_32=C:\\x.dll",
		// an AppDomain manager loaded into every AppDomain, and DEVPATH
		"APPDOMAIN_MANAGER_ASM=evil, Version=1.0.0.0", "APPDOMAIN_MANAGER_TYPE=Evil.Manager", "AppDomain_Manager_Asm=x", "DEVPATH=C:\\x",
	}
	env.Environ = append(env.Environ, hostile...)
	st := f.detect(setup.IDCheck, env)
	if p := finding(t, st, "policy"); !strings.Contains(p.Detail, "RemoteSigned") {
		t.Errorf("policy %+v", p)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(argv) == 0 || argv[0] != fakePowerShell() {
		t.Fatalf("argv %v", argv)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"-NoProfile", "-NonInteractive", "$PSModuleAutoLoadingPreference = 'None'", "Microsoft.PowerShell.Security\\Get-ExecutionPolicy",
		filepath.Join(fakeSystem32, "WindowsPowerShell", "v1.0", "Modules", "Microsoft.PowerShell.Security")} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv lacks %q: %v", want, argv)
		}
	}
	modPath := ""
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if u == "PSMODULEPATH" {
			modPath = v
			continue
		}
		for _, bad := range []string{"PSEXECUTIONPOLICYPREFERENCE", "PSMODULEANALYSISCACHEPATH", "COR_", "CORECLR_", "COMPLUS_", "DOTNET_", "APPDOMAIN", "DEVPATH"} {
			if u == bad || strings.HasPrefix(u, bad) {
				t.Errorf("passed %s", kv)
			}
		}
	}
	if want := filepath.Join(fakeSystem32, "WindowsPowerShell", "v1.0", "Modules"); modPath != want {
		t.Errorf("PSModulePath %q, want %q", modPath, want)
	}
}

// A system folder holding a typographic quote (PowerShell ends a
// single-quoted string at U+2018-U+201B too) never ends the module literal:
// the script is ASCII and the path is one parenthesized expression.
func TestPowerShellProbeQuotesSystemDir(t *testing.T) {
	for _, q := range []rune{'\u2018', '\u2019', '\u201a', '\u201b', '\''} {
		f := newFixture(t)
		var mu sync.Mutex
		var argv []string
		dir := "C:\\Win" + string(q) + ";Write-Output INJECTED;#\\System32"
		f.d.sys.systemDir = func() string { return dir }
		f.d.sys.output = func(ctx context.Context, a []string, e []string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			argv = a
			return "RemoteSigned\r\n", nil
		}
		env := f.newEnv(nil)
		env.Machine = platform.Machine{OS: "windows", Shells: []platform.Shell{{Kind: shell.PowerShell, Variant: "windows-powershell"}}}
		f.detect(setup.IDCheck, env)
		mu.Lock()
		if len(argv) < 2 {
			mu.Unlock()
			t.Fatalf("%U: powershell did not run: %v", q, argv)
		}
		script := argv[len(argv)-1]
		mu.Unlock()
		for _, r := range script {
			if r > 0x7e {
				t.Fatalf("%U: script is not ASCII: %q", q, script)
			}
		}
		mod := filepath.Join(dir, "WindowsPowerShell", "v1.0", "Modules", "Microsoft.PowerShell.Security")
		if want := "Import-Module -Name " + shell.PowerShellArg(mod) + " -ErrorAction Stop; "; !strings.Contains(script, want) {
			t.Errorf("%U: script %q lacks %q", q, script, want)
		}
		if q != '\'' && !strings.Contains(script, fmt.Sprintf("[char]0x%04X", q)) {
			t.Errorf("%U: quote not escaped: %q", q, script)
		}
	}
}

// --- hook: the file really written --------------------------------------------

func needSymlinks(t *testing.T) {
	t.Helper()
	if !canSymlink(t) {
		t.Skip("needs symlinks (Developer Mode on Windows; runs in WSL)")
	}
}

// ~/.bashrc links to a file outside home: --yes leaves it to a person; the
// attended preview names the real file.
func TestHookSymlinkOutsideHome(t *testing.T) {
	f := newFixture(t)
	needSymlinks(t)
	outside := filepath.Join(f.root, "outside", "bashrc")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.home, ".bashrc")); err != nil {
		t.Fatal(err)
	}
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if op != nil {
		res, out := runOp(t, op, true)
		t.Errorf("--yes prepared a write outside home: %v\n%s", res.Outcome, out)
	} else if !isPersonNeeded(err) {
		t.Errorf("--yes: %v", err)
	} else {
		var pn *setup.PersonNeeded
		errors.As(err, &pn)
		if !strings.Contains(leftoverText(pn.Leftovers), outside) {
			t.Errorf("the real file is not named: %+v", pn.Leftovers)
		}
	}
	if readFile(t, outside) != "x=1\n" {
		t.Fatal("the file outside home was written")
	}
	env := f.newEnv(nil)
	st := f.detect(setup.IDHook, env)
	ask := &scripted{t: t, many: map[string][]string{AnswerHookShells: {"1"}}}
	op, err = prepare(t, f.step(setup.IDHook), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("attended: %v %v", op, err)
	}
	if p := previewText(op); !strings.Contains(p, outside) {
		t.Errorf("the preview does not name the real file %s:\n%s", outside, p)
	}
}

func leftoverText(ls []setup.Leftover) string {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l.Text + " " + l.Command + "\n")
	}
	return b.String()
}

// The link was pointed at another file (same content) after the preview: the
// new target is left alone.
func TestHookRunLeavesSwappedLinkAlone(t *testing.T) {
	f := newFixture(t)
	needSymlinks(t)
	a := f.write("a-bashrc", "x=1\n")
	b := f.write("b-bashrc", "x=1\n")
	lnk := filepath.Join(f.home, ".bashrc")
	if err := os.Symlink(a, lnk); err != nil {
		t.Fatal(err)
	}
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if err := os.Remove(lnk); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, lnk); err != nil {
		t.Fatal(err)
	}
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v\n%s", res.Outcome, out)
	}
	if readFile(t, a) != "x=1\n" || readFile(t, b) != "x=1\n" {
		t.Errorf("written through a swapped link:\n%s", out)
	}
}

// The file became part of the registered dotfiles repository after the
// preview: Run leaves it alone.
func TestHookRunRechecksRepository(t *testing.T) {
	f := newFixture(t)
	needSymlinks(t)
	dots := filepath.Join(f.home, "dots")
	writeRepo(t, dots, map[string]string{"bashrc": "x=1\n"}, link{Src: "bashrc", Dest: "~/.bashrc"})
	if err := os.Symlink(filepath.Join(dots, "bashrc"), filepath.Join(f.home, ".bashrc")); err != nil {
		t.Fatal(err)
	}
	_, op, err := runHook(t, f, hookYes(f, "bash"))
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	f.register(dots, "")
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v\n%s", res.Outcome, out)
	}
	if readFile(t, filepath.Join(dots, "bashrc")) != "x=1\n" {
		t.Error("wrote into the repository")
	}
}

// --- dotfiles: a done step named with --step -----------------------------------

func explicitEnv(f *fixture, id setup.ID) *setup.Env {
	env := f.newEnv(nil)
	env.Explicit = map[setup.ID]bool{id: true}
	return env
}

// Attended --step dotfiles on a registered repository offers pull; pull is
// previewed with what runs and needs a person's yes.
func TestDotfilesExplicitStepPull(t *testing.T) {
	f := newFixture(t)
	src := f.bareRepo()
	dest := filepath.Join(f.home, "dotfiles")
	f.git(f.root, "clone", "-q", src, dest)
	f.register(dest, src)
	work := filepath.Join(f.root, "src-work")
	if err := os.WriteFile(filepath.Join(work, "newfile"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git(work, "add", "-A")
	f.git(work, "commit", "-q", "-m", "second")
	f.git(work, "push", "-q", filepath.Join(f.root, "remote", "dotfiles.git"), "HEAD:main")

	env := explicitEnv(f, setup.IDDotfiles)
	st := f.detect(setup.IDDotfiles, env)
	wantState(t, st, setup.StateDone)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesDone: "label:pull"}}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if op.Confirmation().Unattended {
		t.Error("a pull can be answered by --yes")
	}
	a := op.Preview()[0]
	if !strings.Contains(strings.Join(a.Runs, " "), "pull --ff-only") || !strings.Contains(strings.Join(a.Command, " "), "dotfiles pull") {
		t.Errorf("preview %+v", a)
	}
	res, out := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	// CRLF: git runs with the system configuration (core.autocrlf on Windows)
	if strings.ReplaceAll(readFile(t, filepath.Join(dest, "newfile")), "\r\n", "\n") != "new\n" {
		t.Error("not pulled")
	}
	// "keep it": already done, nothing asked again.
	ask = &scripted{t: t, choose: map[string]string{qDotfilesDone: "s"}}
	if op, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); op != nil || err != nil {
		t.Errorf("keep: %v %v", op, err)
	}
}

// --step dotfiles never offers anything under --yes or --plan, and not without
// --step.
func TestDotfilesExplicitStepNotUnattended(t *testing.T) {
	f := newFixture(t)
	f.register(f.localRepo("repo"), "")
	for name, env := range map[string]*setup.Env{
		"yes":  yesEnv(f, nil),
		"plan": f.newEnv(nil),
	} {
		env.Explicit = map[setup.ID]bool{setup.IDDotfiles: true}
		if name == "plan" {
			env.PlanOnly = true
		}
		st := f.detect(setup.IDDotfiles, env)
		if op, err := prepare(t, f.step(setup.IDDotfiles), env, st, &scripted{t: t}); op != nil || err != nil {
			t.Errorf("%s: %v %v", name, op, err)
		}
	}
	r := f.run(yesRun, nil, "")
	r.outcome(t, setup.IDDotfiles, setup.AlreadyDone)
}

// --step dotfiles: register another folder instead; the registration changes
// only after the yes, and not when it changed meanwhile.
func TestDotfilesExplicitStepChange(t *testing.T) {
	f := newFixture(t)
	old := f.localRepo("repo")
	f.register(old, "")
	other := f.localRepo("other")
	env := explicitEnv(f, setup.IDDotfiles)
	st := f.detect(setup.IDDotfiles, env)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesDone: "label:register another"}, input: map[string]string{AnswerDotfilesSource: other}}
	op, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if !strings.Contains(previewText(op), other) {
		t.Errorf("preview:\n%s", previewText(op))
	}
	if cfg := registered(t, f); !samePath(cfg, old) {
		t.Fatalf("changed before Run: %s", cfg)
	}
	res, _ := runOp(t, op, false)
	if res.Outcome != setup.Done {
		t.Fatalf("%v %v", res.Outcome, res.Err)
	}
	if cfg := registered(t, f); !samePath(cfg, other) {
		t.Errorf("registered %s", cfg)
	}
	// Prepared against "other", but a third folder got registered meanwhile.
	op, err = prepare(t, f.step(setup.IDDotfiles), env, f.detect(setup.IDDotfiles, env),
		&scripted{t: t, choose: map[string]string{qDotfilesDone: "label:register another"}, input: map[string]string{AnswerDotfilesSource: old}})
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	third := f.localRepo("third")
	f.register(third, "")
	if res, _ := runOp(t, op, false); res.Outcome != setup.Failed {
		t.Errorf("outcome %v", res.Outcome)
	}
	if cfg := registered(t, f); !samePath(cfg, third) {
		t.Errorf("registered %s", cfg)
	}
}

func registered(t *testing.T, f *fixture) string {
	t.Helper()
	var c struct {
		Dir string `json:"dir"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(f.em, "dotfiles.json"))), &c); err != nil {
		t.Fatal(err)
	}
	return c.Dir
}

// A .git file larger than the cap is not read at all.
func TestReadSmallRefusesHugeFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, make([]byte, maxGitFile+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSmall(p); err == nil {
		t.Error("a file over the cap was read")
	}
	if err := os.WriteFile(p, []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := readSmall(p); err != nil || string(b) != "[core]\n" {
		t.Errorf("%q %v", b, err)
	}
}

// The dotfiles menu is numbered from 1 whatever it offers.
func TestDotfilesMenuNumberedFromOne(t *testing.T) {
	f := newFixture(t)
	env := f.newEnv(nil)
	st := f.detect(setup.IDDotfiles, env)
	ask := &scripted{t: t, choose: map[string]string{qDotfilesAction: "s"}}
	if _, err := prepare(t, f.step(setup.IDDotfiles), env, st, ask); !errors.Is(err, setup.ErrSkip) {
		t.Fatalf("%v", err)
	}
	menu := ask.menus[qDotfilesAction]
	if len(menu) == 0 || menu[0].Key != "1" {
		t.Errorf("menu %+v", menu)
	}
	for i, c := range menu[:len(menu)-1] {
		if want := string(rune('1' + i)); c.Key != want {
			t.Errorf("entry %d has key %q, want %q: %+v", i, c.Key, want, menu)
		}
	}
}
